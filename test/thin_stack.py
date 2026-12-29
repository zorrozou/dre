"""IT03a. Recover a selected thin snapshot over a degraded parity array."""
import argparse
import json
import os
from copy import deepcopy
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import cli
from classic_scope import NAMES, linked
from fsranges import fingerprint
from lvm import PE, START, change, group, pv, stripe, volume
from lvmbranch import pool
from lvmthin import META, PAGE, make_lvs, metadata, node, u64
from md import START as MD_START
from mdten import compare
from parity import encode
from restart import Job, compare as same_report, snapshot
from stack_support import check_piece, inputs, placement, verify_files
from thin_scope import observed, read_counts, subtract
from trace_reads import IncompleteTrace, complete_copy, trace, trace_command
from xfsdevices import require_lab


DATA = START + META
OPTIONS = ("--directory", "docs", "--allow-partial")


def locations(meta, table):
    # Use the independent metadata writer's output, not the DRE report,
    # to identify the exact 8-byte value for every logical block.
    roots = {k: u64(meta, off) for k, off in node(meta, u64(meta, 320))}
    assert roots.keys() == table.keys()
    positions = {}
    for device, first in roots.items():
        stack = [first]
        seen = set()
        records = {}
        while stack:
            current = stack.pop()
            assert 0 < current < META//PAGE and current not in seen
            seen.add(current)
            pos = current*PAGE
            flag = int.from_bytes(meta[pos+4:pos+8], "little")
            assert flag in (1, 2)
            for logical, off in node(meta, current):
                value = u64(meta, off)
                if flag == 1:
                    stack.append(value)
                else:
                    assert logical not in records
                    assert value >> 24 == table[device][logical]
                    records[logical] = off
        assert records.keys() == table[device].keys()
        positions[device] = records
    return roots, positions


def make_volume(root, sparse):
    views, _ = linked(root)
    images = [views[name][0] for name in NAMES]
    return views, *write_pool(root, images, sparse)


def write_pool(root, images, sparse):
    omit = {}
    if sparse:
        zero = bytes(PE)
        # Only omit all-zero blocks. The dense variant explicitly maps
        # these same bytes and uses a multi-level device tree.
        for i, image in enumerate(images, 1):
            omit[i] = {j for j in range(len(image)//PE) if image[j*PE:(j+1)*PE] == zero}
            assert omit[i]
    tables, raw = pool(images, omit)
    meta = metadata(root, tables, len(raw)//PE)
    roots, positions = locations(meta, tables)
    vols = [(name, i, len(images[0]), '    origin = "base"' if i > 1 else "")
            for i, name in enumerate(NAMES, 1)]
    lvs = make_lvs(vols, len(raw))
    lvs[1] = volume("pdata", [stripe(0, len(raw)//PE, [("pv0", META//PE)])], False)
    size = (DATA+len(raw)+3*PE-1)//(2*PE)*(2*PE)
    path = pv(root, "volume", 0, group(count=1, lvs=lvs, dev=size), dev=size)
    change(path, START, meta)
    change(path, DATA, raw)
    return tables, roots, positions, path.read_bytes()


def address(table, logical):
    index, inner = divmod(logical, PE)
    return DATA+table[index]*PE+inner


def shape(mode, device, first, tables, level, layout, chunk, page):
    pos = first + (2*PE if mode == "shared" else PE//2) + 17
    values = {t[pos//PE] for t in tables.values()}
    assert len(values) == (1 if mode == "shared" else 3)
    physical = address(tables[2 if mode == "other" else device], pos)
    if mode == "meta":
        physical = START+17
    if mode == "leaf":
        physical = START+page+17
    _, slot, p, q, off, data = placement(level, layout, chunk, physical)
    absent = () if mode == "full" else (slot,)
    if level == 6 and absent:
        # A missing data pair plus one damaged P byte would also lose
        # one byte of an unrelated metadata page in this row.
        absent = (slot, p) if mode in ("q", "leaf", "meta") else tuple(data)
    faults = {}
    if mode in ("private", "shared", "other", "meta", "leaf"):
        parity = q if level == 6 and mode in ("leaf", "meta") else p
        faults[f"leaf{parity}"] = [(off, 1 if mode in ("meta", "leaf") else 73)]
    return absent, faults


def accounting(length, table, level, layout, chunk, absent, faults):
    assert PE % (2*chunk) == 0 and DATA % PE == 0
    losses = []
    rebuilt = 0
    for index, block in sorted(table.items()):
        for delta in range(0, PE, chunk):
            at = DATA + block*PE + delta
            _, slot, p, _, offset, _ = placement(level, layout, chunk, at)
            if slot not in absent:
                continue
            rebuilt += chunk
            for start, size in faults.get(f"leaf{p}", []):
                if offset <= start < offset+chunk:
                    assert start+size <= offset+chunk
                    begin = index*PE+delta+start-offset
                    losses.append((begin, begin+size))
                    rebuilt -= size
    return losses, rebuilt, length-len(table)*PE


def coverage(start, length, table, level, layout, chunk, absent, faults):
    # Count just the read window, not the padding in the first/last PE.
    assert PE % (2*chunk) == 0
    losses = []
    rebuilt = zero = 0
    pos = start
    while pos < start+length:
        block, inner = divmod(pos, PE)
        n = min(start+length-pos, chunk-pos%chunk)
        if block not in table:
            zero += n
        else:
            physical = DATA + table[block]*PE + inner
            _, slot, _, _, at, _ = placement(level, layout, chunk, physical)
            if slot in absent:
                rebuilt += n
                for ranges in faults.values():
                    for off, size in ranges:
                        lo, hi = max(at, off), min(at+n, off+size)
                        if lo < hi:
                            a = pos-start+lo-at
                            losses.append((a, a+hi-lo))
                            rebuilt -= hi-lo
        pos += n
    return losses, rebuilt, zero


def restrict(spec, limits, tables, selected):
    # Every complete PE maps to an integral number of MD rows. No
    # member in a row private to an unselected device is needed.
    all_blocks = {b for t in tables.values() for b in t.values()}
    dropped = all_blocks-set(selected.values())
    assert dropped
    for m in spec["members"]:
        path = Path(m["path"])
        start = m["read"]["offset"]+MD_START
        for b in sorted(dropped):
            lo = start+(DATA+b*PE)//2
            limits[path] = subtract(limits[path], lo, lo+PE//2)
    return len(dropped)


def check_part(x, base, spec, table, positions, level, layout, chunk, absent, faults):
    def address_for(m, moved, at):
        index, delta = divmod(at, PE)
        assert m["kind"] == "thin-data" and m["parent"] == "pdata" and m["table"] == "pmeta"
        assert m["record"] == positions[index]
        assert m["address"]+moved == table[index]*PE+delta
        return address(table, at), PE-delta

    return check_piece(x, base, spec, level, layout, chunk, absent, faults, address_for)


def resume(exe, root, spec, control, parts):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    stages = ("created", "index-loaded", "validated", "published", "receipt", "done")
    for stage in stages:
        job = Job(exe, worker, root/stage, spec)
        source = job.plan("--list-only", "--save-index", "--allow-partial")
        index = job.call("run", source)["index_id"]
        plan = job.plan("--from-index", index, *OPTIONS)
        job.stop(plan, stage)
        for _ in range(2):
            result = job.call("resume", plan)
            assert result["reused_index"] == index
            current = job.report(plan)
            same_report(current, control)
            assert job.files(plan, current) == parts
    print("IT03a exits", len(stages), len(parts), sum(map(len, parts)), flush=True)


def isolate(exe, root, spec, name, limits, control, parts, previous):
    job = Job(exe, None, root/"index", spec)
    source = job.plan("--list-only", "--save-index", "--allow-partial")
    index = job.call("run", source)["index_id"]
    selected = job.plan("--from-index", index, *OPTIONS)
    before = job.preserve(source)
    other = deepcopy(spec)
    other["views"][0]["lvm"]["lv"] = "later" if name == "prior" else "prior"
    path = job.root/"other.json"
    path.write_text(json.dumps(other))
    alt = cli(exe, "plan", "--storage", path, "--output", job.out, "--work", job.work,
              *job.args, "--from-index", index, *OPTIONS)
    assert alt["id"] != selected["id"]
    (job.root/(alt["id"]+".json")).write_text(json.dumps(alt))
    for label, approval in (("approval", selected["id"]), ("index", alt["id"])):
        folder = job.root/label
        folder.mkdir()
        result = trace(exe, folder, job.root/(alt["id"]+".json"), approval, list(limits))
        assert result.returncode == 1, result.stderr[:200]
        if label == "approval":
            assert not result.stdout and b"grant does not match plan" in result.stderr
        else:
            denied = json.loads(result.stdout)
            assert denied["stop_code"] == "identity_mismatch" and denied["stop_phase"] == "index_scope"
            assert not denied.get("delivered") and not denied.get("written") and not denied.get("reused_index")
        total, calls, detached = observed(folder, limits)
        assert not snapshot(job.out) and job.preserve(source) == before
        if detached:
            raise IncompleteTrace
        assert total == calls == 0
        if label == "index":
            blocked = job.report(alt)
            assert blocked["summary"] == denied and denied["status"] == "blocked"
            assert not blocked.get("assemblies") and not blocked.get("lvm_assemblies")
            assert not blocked.get("receipts") and not blocked.get("candidates")
            assert denied["unscanned"] == spec["views"][0]["length"]
            saved = job.preserve(alt)
            for attempt in range(2):
                resume_dir = job.root/f"retry{attempt}"
                resume_dir.mkdir()
                again = trace_command(resume_dir, list(limits),
                                      [exe, "resume", "--plan", job.root/(alt["id"]+".json"), "--approve", alt["id"]])
                assert again.returncode == 1 and json.loads(again.stdout) == denied
                size, count, partial = observed(resume_dir, limits)
                if partial:
                    raise IncompleteTrace
                assert size == count == 0 and job.preserve(alt) == saved
            print("IO02a blocked", name, denied["unscanned"], 2, total, calls, flush=True)
        print("IT03a rejected", name, label, total, calls, flush=True)
    if previous:
        # Build the other binary's own index over exactly the same members.
        old = Job(previous, None, root/"old-index", spec)
        saved = old.plan("--list-only", "--save-index", "--allow-partial")
        old_index = old.call("run", saved)["index_id"]
        preserved = old.preserve(saved)
        old.spec.write_text(json.dumps(other))
        wrong = old.plan("--from-index", old_index, *OPTIONS)
        wrong_path = old.root/(wrong["id"]+".json")
        failed = trace(previous, old.root, wrong_path, wrong["id"], list(limits))
        amount, reads, partial = observed(old.root, limits)
        if partial:
            raise IncompleteTrace
        assert failed.returncode == 1 and not snapshot(old.out) and old.preserve(saved) == preserved
        reason = json.loads(failed.stdout)
        assert reason["stop_code"] == "identity_mismatch" and not reason.get("reused_index")
        assert reason["read_bytes"] == amount and not reason.get("delivered")
        if reason["stop_phase"] == "index_scope":
            assert amount == reads == 0
        else:
            assert reason["stop_phase"] == "filesystem" and amount > 0 and reads > 0
        print("IO02a compared", name, amount, reads, total, calls, flush=True)
    assert job.call("run", selected)["reused_index"] == index
    current = job.report(selected)
    same_report(current, control)
    assert job.files(selected, current) == parts and job.preserve(source) == before
    print("IT03a reused", name, len(parts), sum(map(len, parts)), flush=True)


def leaf_issue(positions, image, body):
    # Drop just one byte of the final mapping leaf. All logical blocks
    # there must become unknown even when their contents happen to be zero.
    page = positions[max(positions)]//PAGE*PAGE
    keys = [k for k, off in positions.items() if off//PAGE*PAGE == page]
    first = min(keys)
    assert first*PE > image.rindex(body)+len(body)
    assert set(keys) == set(range(first, len(image)//PE))
    return page, first


def no_allocation(root, exe, name, fixture, blocks, level, layout, chunk, paired):
    # This pool has one allocation bitmap. Losing it makes *every*
    # otherwise visible data mapping unverified. A second unavailable
    # data column in the same MD row can also hide a mapping leaf.
    views, tables, _, positions, disk = fixture
    device = NAMES.index(name)+1
    image, body, _ = views[name]
    table = tables[device]
    assert len(image) == len(table)*PE and layout == 2
    meta = disk[START:DATA]
    key, = node(meta, u64(meta, 80))
    assert key[0] == 0
    bitmap = u64(meta, key[1])*PAGE
    page, last = leaf_issue(positions[device], image, body)
    physical = START+bitmap+17
    _, target, p, q, off, data = placement(level, layout, chunk, physical)
    stop = len(table)
    if paired:
        # Only run this extra control when the independent thin writer
        # actually put these two pages in the same row, at the same offset.
        if (physical ^ chunk) != START+page+17:
            print("IT03a separate", level, layout, name, flush=True)
            return
        assert level == 6
        absent, parity, stop = tuple(data), p, last
    elif level == 6:
        absent, parity = (target, p), q
    else:
        absent, parity = (target,), p
    spec, limits = inputs(root, blocks, len(disk), name, len(image), level, layout, chunk,
                          absent, {f"leaf{parity}": [(off, 1)]})
    before = fingerprint(spec)
    excluded = restrict(spec, limits, tables, {})
    # The raw scan observes the entire volume, including a missing superblock.
    job = Job(exe, None, root/"bitmap", spec, ("--driver", "lucene"))
    plan = job.plan("--allow-partial")
    result = trace(exe, root, job.root/(plan["id"]+".json"), plan["id"], list(limits))
    total, calls, detached = observed(root, limits)
    assert result.returncode == 0, result.stderr[:200]
    report = job.report(plan)
    summary = report["summary"]
    assert summary == json.loads(result.stdout) and summary["read_bytes"] == total
    assert summary["status"] == "partial" and not report.get("candidates") and not job.files(plan, report)
    proof, = report["lvm_assemblies"]
    info = proof["thin"]
    assert proof["lv"] == name and info["device_id"] == device
    assert info["unverified_allocations"] == info["observed_mappings"] == stop
    assert info["unknown_logical_blocks"] == len(table)-stop
    compare(job.root, report, image, [(0, len(image))])
    at = 0
    assert not report["coverage"].get("truncated")
    for e in report["coverage"]["evidence"]:
        assert e["offset"] == at and e["state"] == "missing" and not e.get("source_id")
        m = e["mapping"]
        if at < stop*PE:
            assert m["kind"] == "thin-unverified" and e["length"] == PE
            assert m["record"] == positions[device][at//PE]
        else:
            assert m["kind"] == "thin-unknown" and m["record"] == page
        at += e["length"]
    assert at == len(image) and fingerprint(spec) == before
    if detached:
        raise IncompleteTrace
    print("IT03a bitmap", level, layout, name, stop, len(table)-stop, total, calls, excluded, flush=True)


def exercise(root, exe, name, mode, fixture, blocks, level, layout, chunk, previous):
    views, tables, roots, positions, disk = fixture
    device = NAMES.index(name)+1
    image, body, first = views[name]
    table = tables[device]
    page, stop = leaf_issue(positions[device], image, body) if mode == "leaf" else (None, len(image)//PE)
    absent, faults = shape(mode, device, first, tables, level, layout, chunk, page)
    spec, limits = inputs(root, blocks, len(disk), name, len(image), level, layout, chunk, absent, faults)
    before = fingerprint(spec)
    job = Job(exe, None, root/"job", spec)
    plan = job.plan(*OPTIONS)
    known = {k: v for k, v in table.items() if k < stop}
    losses, rebuilt, zero = accounting(stop*PE, known, level, layout, chunk, absent, faults)
    unknown = [(stop*PE, len(image))] if page is not None else []
    alternate = deepcopy(limits)
    dropped = restrict(spec, limits, tables, {} if mode == "meta" else known)
    monitor = mode in ("private", "shared", "other", "meta", "leaf")
    if monitor:
        result = trace(exe, root, job.root/(plan["id"]+".json"), plan["id"], list(limits))
        total, calls, detached = observed(root, limits)
        if mode == "meta":
            assert result.returncode == 1 and b"missing thin page 0" in result.stderr, result.stderr[:200]
            assert not result.stdout and not list(job.out.iterdir()) and fingerprint(spec) == before
            if detached:
                raise IncompleteTrace
            print("IT03a meta", level, layout, name, total, calls, dropped, flush=True)
            return
        assert result.returncode == 0, result.stderr[:200]
        summary = json.loads(result.stdout)
        assert total == summary["read_bytes"] and calls > 0
    else:
        summary = job.call("run", plan)
    report = job.report(plan)
    assert summary == report["summary"] and fingerprint(spec) == before
    assert summary["status"] == ("partial" if losses or unknown else "completed")
    proof, = report["lvm_assemblies"]
    info = proof["thin"]
    assert proof["lv"] == name and info["origin"] == "base" and info["device_id"] == device
    assert info["device_root"] == roots[device] and info["chunk"] == PE
    assert info["declared_mappings"] == len(table) and info["observed_mappings"] == len(known)
    assert info["unknown_logical_blocks"] == len(image)//PE-stop
    assert info["unverified_allocations"] == 0
    if unknown:
        cov = report["coverage"]
        assert not cov.get("truncated") and not zero
        missing = []
        for e in cov["evidence"]:
            if e["state"] == "rebuilt":
                assert e["mapping"]["kind"] == "thin-data" and e["derivation"]["view"] == "array"
                continue
            assert e["state"] == "missing" and e["mapping"]["kind"] == "thin-unknown"
            assert e["mapping"]["record"] == page and not e.get("source_id")
            missing.append((e["offset"], e["offset"]+e["length"]))
        assert missing == unknown
        print("IT03a unknown", level, layout, name, stop, len(image)//PE-stop, page, flush=True)
    assert len(report["assemblies"]) == 1
    compare(job.root, report, image, losses+unknown, rebuilt=rebuilt, zero=zero)
    context = spec, table, positions[device], level, layout, chunk, absent, faults
    methods, count, size = verify_files(job, plan, report, image, body, first, losses, context, check_part)
    assert (not absent and rebuilt == 0) or (absent and rebuilt > 0)
    if mode in ("private", "shared"):
        assert len(losses) == level-4 and all(b-a == 73 for a, b in losses)
        assert "parity-unavailable" in methods
    else:
        assert not losses and "parity-unavailable" not in methods
    if mode == "q":
        assert "raid-q" in methods
    if previous:
        old_job = Job(previous, None, root/"earlier", spec)
        old = old_job.plan(*OPTIONS)
        if monitor:
            comparison = trace(previous, old_job.root, old_job.root/(old["id"]+".json"), old["id"], list(limits))
            assert comparison.returncode == 0, comparison.stderr[:200]
            amount, reads, partial = observed(old_job.root, limits)
            if partial or detached:
                raise IncompleteTrace
            assert amount == total and calls <= reads
            assert read_counts(old_job.root, limits) == read_counts(root, limits)
            print("SN02e array", level, layout, name, mode, total, reads, calls, flush=True)
        else:
            old_job.call("run", old)
        reference = old_job.report(old)
        same_report(reference, report)
        assert old_job.files(old, reference) == job.files(plan, report)
        assert reference["summary"]["read_bytes"] == summary["read_bytes"]
        print("IT03a compared", level, layout, name, mode, count, size, flush=True)
    if level == 6 and layout == 2 and mode == "shared":
        parts = job.files(plan, report)
        sibling = "prior" if name == "later" else "later"
        restrict(spec, alternate, tables, tables[NAMES.index(sibling)+1])
        isolate(exe, root, spec, name, alternate, report, parts, previous)
        if name == "later":
            resume(exe, root, spec, report, parts)
    assert fingerprint(spec) == before
    if monitor:
        if detached:
            raise IncompleteTrace
        print("IT03a observed", level, layout, name, mode, total, calls, dropped, flush=True)
    print("IT03a complete", level, layout, name, mode, chunk, len(absent), rebuilt,
          zero, sum(b-a for a, b in losses), count, size, ",".join(sorted(methods)), flush=True)


def main(exe, previous):
    for level in (5, 6):
        for layout, chunk in ((5, 4096), (2, 16384)):
            with TemporaryDirectory() as td:
                root = Path(td)
                fixture = make_volume(root, layout == 5)
                blocks = encode(fixture[-1], level, layout, level-2, chunk)
                for name in NAMES[1:]:
                    modes = ["full", "degraded", "private", "shared", "meta"]
                    if layout == 2:
                        modes.extend(("leaf", "bitmap"))
                        if level == 6:
                            modes.append("paired")
                    if name == "later":
                        modes.append("other")
                    if level == 6:
                        modes.append("q")
                    for mode in modes:
                        def run():
                            with TemporaryDirectory(dir=root) as folder:
                                if mode in ("bitmap", "paired"):
                                    return no_allocation(Path(folder), exe, name, fixture, blocks,
                                                         level, layout, chunk, mode == "paired")
                                exercise(Path(folder), exe, name, mode, fixture, blocks, level, layout, chunk, previous)
                        complete_copy(run)


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    args = parser.parse_args()
    main(args.exe.resolve(strict=True), args.previous)

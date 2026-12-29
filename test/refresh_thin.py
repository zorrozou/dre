"""JB02c. Refresh across physical reassembly and logical thin transitions."""
from collections import defaultdict
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from batch_index import TRACK, check_table, oracle
from carve_thin import DRIVERS, LENGTH, NAMES, OPTIONS, fixture
from fsranges import fingerprint
from lvm import M, PE
from mdten import compare as verify_source
from mixed_index import traced
from parity import encode
from refresh_index import REFRESH, check_result
from restart import Job, compare, snapshot
from stack_support import inputs, placement
from thin_stack import address, check_part, coverage, restrict, write_pool
from trace_reads import complete_copy
from xfsdevices import require_lab

SIGNATURES = DRIVERS[2:]
OUTPUT = OPTIONS[1:]


def check_evidence(report, pieces, expected, losses, context):
    delivered = defaultdict(list)
    for receipt, data in zip(report["receipts"], pieces, strict=True):
        delivered[receipt["candidate_id"]].append((receipt["logical"]["offset"], data))
    assembly, = report["lvm_assemblies"]
    entries = {item["region"]["offset"]: item for item in report["candidates"]}
    assert len(entries) == len(report["candidates"]) == len(expected) == 3
    methods = set()
    for start, (fmt, original, _) in expected.items():
        item = entries[start]
        assert item["storage_version"] == assembly["storage_version"]
        assert item["driver"] == fmt and item["region"]["length"] == len(original)
        assert "carve_space" not in item
        cursor, found = 0, []
        for piece in item["content"]:
            assert piece["offset"] == cursor and piece["length"] > 0
            methods.update(check_part(piece, start, *context))
            end = cursor+piece["length"]
            if piece["state"] == "missing":
                if found and found[-1][1] == cursor:
                    found[-1] = (found[-1][0], end)
                else:
                    found.append((cursor, end))
            cursor = end
        holes = [(a-start, b-start) for a, b in losses if start <= a < b <= start+len(original)]
        assert cursor == len(original) and found == holes
        assert item["readable"] == len(original)-sum(b-a for a, b in holes)
        if holes:
            (a, b), = holes
            assert b-a == 73 and item["grade"] == "partial" and item["disposition"] == "fragments"
            want = [(0, original[:a]), (b, original[b:])]
        else:
            assert item["grade"] == "verified" and item["disposition"] == "complete"
            want = [(0, original)]
        assert delivered[item["id"]] == want
    assert ("parity-unavailable" in methods) == bool(losses)
    assert "direct" in methods and methods.intersection(("raid-p", "raid-q", "raid-pq"))
    return methods


def chain(exe, root, pool, views, originals, blocks, level, layout, chunk, *, stream=False):
    tables, roots, positions, disk = pool
    pos = 27*M+PE+101
    runs = [("prior", "intact"), ("later", "intact"), ("later", "gap"),
            ("later", "repair"), ("base", "intact")]
    key = previous = j = None
    preserved = []
    for i, (name, mode) in enumerate(runs):
        device = NAMES.index(name)+1
        table = tables[device]
        _, slot, p, q, off, _ = placement(level, layout, chunk, address(table, pos))
        absent, last = ((slot,), p) if level == 5 else ((slot, p), q)
        faults = {f"leaf{last}": [(off, 73)]} if mode == "gap" else {}
        losses, rebuilt, zero = coverage(0, LENGTH, table, level, layout, chunk, absent, faults)
        assert rebuilt and zero and losses == ([(pos, pos+73)] if faults else [])
        folder = root/f"members-{i}"
        folder.mkdir()
        spec, limits = inputs(folder, blocks, len(disk), name, LENGTH, level, layout, chunk, absent, faults)
        assert restrict(spec, limits, tables, table)
        before = fingerprint(spec)
        if j is None:
            j = Job(exe, None, root/"job", spec, SIGNATURES)
        else:
            j.spec.write_text(json.dumps(spec))
        ctx = spec, table, positions[device], level, layout, chunk, absent, faults
        raw = views[name]
        table_hash = oracle(raw, gaps=losses)
        direct = j.plan(*OUTPUT)
        full, files = traced(j, direct, limits)
        methods = check_evidence(full, files, originals[name], losses, ctx)
        mode_args = ("--scan-with-hash",) if stream else ("--scan-shards", 4)
        args = (*TRACK, "--scan-with-hash") if key is None else (REFRESH, key, *mode_args)
        plan = j.plan(*OUTPUT, *args)
        result, parts = traced(j, plan, limits)
        assert parts == files
        compare(result, full)
        assert check_evidence(result, parts, originals[name], losses, ctx) == methods
        for report in (full, result):
            proof, = report["lvm_assemblies"]
            assert proof["lv"] == name and proof["thin"]["device_root"] == roots[device]
            verify_source(j.root, report, raw, losses, rebuilt=rebuilt, zero=zero)
        if key is None:
            reused = []
            assert "index_refresh" not in result["summary"]
        else:
            reused = check_result(j, plan, result, key, raw, previous, losses)
            assert 0 < len(reused) < LENGTH//(4*M)
            if mode in ("gap", "repair"):
                assert reused == [0, 1, 2, 3, 4, 5, 7]
            if stream:
                fused, same = traced(j, j.plan(*OUTPUT, "--scan-with-hash"), limits)
                compare(fused, result)
                assert same == parts and fused["summary"]["read_bytes"] == result["summary"]["read_bytes"]
            stale = j.plan(*OUTPUT, "--from-index", key)
            j.call("run", stale, fail=True)
            blocked = j.report(stale)
            assert blocked["summary"]["unscanned"] == LENGTH
            assert not blocked.get("receipts") and not snapshot(j.output(stale))
            assert result["summary"]["read_bytes"] < full["summary"]["read_bytes"]
        previous, key = table_hash, check_table(j, plan, table_hash)
        for prior, saved in preserved:
            assert j.preserve(prior) == saved
        preserved.append((plan, j.preserve(plan)))
        assert fingerprint(spec) == before
        print("JB02d chain" if stream else "JB02c chain", level, name, mode, len(reused), len(parts), sum(map(len, parts)),
              full["summary"]["read_bytes"], result["summary"]["read_bytes"], flush=True)
    # The newly sealed child stands on its own for exact delivery.
    # Resuming that refresh job itself still requires its named donor.
    donor = preserved[-2][0]
    old = j.work/("job-"+donor["id"])
    old.rename(root/"offline")
    snapshot0 = snapshot(j.work)
    j.call("resume", plan, fail=True)
    assert snapshot(j.work) == snapshot0
    reused, outputs = traced(j, j.plan(*OUTPUT, "--from-index", key), limits)
    compare(full, reused)
    assert outputs == files and reused["summary"]["reused_discovery_bytes"] == LENGTH
    print("JB02d detached" if stream else "JB02c detached", level, len(outputs), sum(map(len, outputs)), flush=True)



def relocate(exe, root, pool, views, originals, *, stream=False):
    # Same logical bytes, different chunk, layout, reconstruction members
    # and physical offsets. Validation cannot carry the old derivation.
    tables, roots, positions, disk = pool
    name = "later"
    device = NAMES.index(name)+1
    table = tables[device]
    raw = views[name]
    saved = []
    key = previous = j = None
    for level, layout, chunk in ((5, 1, 8192), (6, 2, 32768)):
        blocks = encode(disk, level, layout, level-2, chunk)
        _, slot, p, _, _, _ = placement(level, layout, chunk, address(table, 27*M+PE+101))
        absent = (slot,) if level == 5 else (slot, p)
        losses, rebuilt, zero = coverage(0, LENGTH, table, level, layout, chunk, absent, {})
        assert not losses and rebuilt and zero
        folder = root/f"raid-{level}"
        folder.mkdir()
        spec, limits = inputs(folder, blocks, len(disk), name, LENGTH, level, layout, chunk, absent, {})
        assert restrict(spec, limits, tables, table)
        saved.append((spec, fingerprint(spec)))
        context = spec, table, positions[device], level, layout, chunk, absent, {}
        if j is None:
            j = Job(exe, None, root/"job", spec, SIGNATURES)
            donor = j.plan(*OUTPUT, *TRACK)
            previous, bodies = traced(j, donor, limits)
            key = check_table(j, donor, oracle(raw))
            first = j.preserve(donor)
            check_evidence(previous, bodies, originals[name], losses, context)
            continue
        j.spec.write_text(json.dumps(spec))
        fresh, files = traced(j, j.plan(*OUTPUT), limits)
        plan = j.plan(*OUTPUT, REFRESH, key, *(("--scan-with-hash",) if stream else ()))
        later, parts = traced(j, plan, limits)
        once, again = traced(j, j.plan(*OUTPUT, "--scan-with-hash"), limits)
        compare(later, fresh)
        compare(later, once)
        assert files == bodies == parts == again
        assert later["assemblies"] != previous["assemblies"]
        assert [c["content"] for c in later["candidates"]] != [c["content"] for c in previous["candidates"]]
        assert check_result(j, plan, later, key, raw, oracle(raw)) == list(range(8))
        verify_source(j.root, later, raw, losses, rebuilt=rebuilt, zero=zero)
        proof, = later["lvm_assemblies"]
        assert proof["lv"] == name and proof["thin"]["device_root"] == roots[device]
        check_evidence(later, parts, originals[name], losses, context)
        assert later["summary"]["read_bytes"] == once["summary"]["read_bytes"] < fresh["summary"]["read_bytes"]
        assert first == j.preserve(donor)
        print("JB02d relocate" if stream else "JB02c relocate", len(files), sum(map(len, files)), fresh["summary"]["read_bytes"],
              later["summary"]["read_bytes"], once["summary"]["read_bytes"], flush=True)
    assert all(fingerprint(s) == stamp for s, stamp in saved)


def cases(exe, *, stream=False):
    with TemporaryDirectory() as td:
        root = Path(td)
        views, expected, _, _ = fixture(root)
        pool = write_pool(root, [views[n] for n in NAMES], True)
        for level, layout, chunk in ((5, 2, 16384), (6, 3, 8192)):
            blocks = encode(pool[-1], level, layout, level-2, chunk)

            def attempt():
                with TemporaryDirectory(dir=root) as td:
                    chain(exe, Path(td), pool, views, expected, blocks, level, layout, chunk, stream=stream)

            complete_copy(attempt)

        def migration():
            with TemporaryDirectory(dir=root) as folder:
                relocate(exe, Path(folder), pool, views, expected, stream=stream)

        complete_copy(migration)


if __name__ == "__main__":
    require_lab()
    cases(Path(sys.argv[1]).resolve(strict=True))

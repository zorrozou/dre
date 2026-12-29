"""MP02b. Degraded MD -> LVM2 -> classic snapshot -> directory recovery."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import argparse

from classic_scope import NAMES, linked
from fsranges import fingerprint
from lvm import PE, START, change, group, pv, segment, stripe, volume
from lvmsnapshot import exceptions
from md import START as MD_START
from mdten import compare
from parity import encode
from restart import Job, compare as same_report
from stack_support import check_piece, inputs, placement, verify_files
from xfsdevices import require_lab
from thin_scope import observed, subtract
from trace_reads import complete_copy, IncompleteTrace, trace


def make_volume(root, unit):
    views, _ = linked(root)
    current = views["base"][0]
    offset = len(current) + 2*PE
    lvs = [volume("base", [stripe(0, len(current)//PE, [("pv0", 0)])])]
    stores = {}
    for i, name in enumerate(NAMES[1:]):
        data, table = exceptions(current, views[name][0], unit)
        fields = f'    origin = "base" cow_store = "{name}" chunk_size = {unit//512}'
        relation = segment(0, len(current)//PE, "snapshot", fields)
        lvs.append(volume(name, [stripe(0, len(data)//PE, [("pv0", offset//PE)])], False))
        lvs.append(volume("snapshot"+str(i), [relation], False))
        stores[name] = (START+offset, data, table)
        offset += len(data) + 2*PE
    size = (START+offset+2*PE-1)//(2*PE)*(2*PE)
    assert size % (2*PE) == 0
    meta = group(count=1, lvs=lvs, dev=size)
    path = pv(root, "volume", 0, meta, dev=size)
    change(path, START, current)
    for start, data, _ in stores.values():
        change(path, start, data)
    return views, stores, path.read_bytes()


def source(name, stores, unit, logical):
    block, inner = divmod(logical, unit)
    if name != "base":
        start, _, table = stores[name]
        if block in table:
            dest, record = table[block]
            return start, dest*unit+inner, record
    return START, logical, None


def shape(name, mode, first, stores, unit, level, layout, chunk):
    pos = first+17 + (2*PE if mode == "shared" else PE//2)
    if mode == "table":
        start = stores[name][0]
        address = unit+15
    else:
        start, address, record = source(name, stores, unit, pos)
        assert (record is not None) == (name != "base" and mode != "shared")
    row, slot, p, q, offset, data = placement(level, layout, chunk, start+address)
    absent = () if mode == "full" else (slot,)
    if level == 6 and absent:
        absent = (slot, p) if mode == "q" else tuple(data)
    faults = {}
    if mode in ("cow", "shared", "table"):
        faults["leaf"+str(p)] = [(offset, 1 if mode == "table" else 73)]
    return absent, faults


def oracle(image, name, stores, unit, level, layout, chunk, absent, faults):
    # Walk the independently recorded snapshot, then the independent MD
    # encoder. A single missing parity interval may affect both data columns.
    losses = []
    rebuilt = 0
    used = set()
    for at in range(0, len(image), min(unit, chunk)):
        count = min(unit, chunk)
        start, address, _ = source(name, stores, unit, at)
        absolute = start+address
        assert absolute % count == 0
        row, slot, p, _, offset, _ = placement(level, layout, chunk, absolute)
        used.add(row)
        if slot not in absent:
            continue
        rebuilt += count
        for pos, n in faults.get(f"leaf{p}", []):
            first, end = max(offset, pos), min(offset+count, pos+n)
            if end > first:
                losses.append((at+first-offset, at+end-offset))
                rebuilt -= end-first
    return losses, rebuilt, used


def restrict(spec, limits, chunk, length, used, name, stores):
    # Parity may require a sibling data column. Exclude only complete rows
    # for which no selected byte or selected metadata can be a dependency.
    width = 2*chunk
    drop = set(range(START//width, (START+length)//width))-used
    for other, (pos, space, _) in stores.items():
        if other != name:
            drop.update(range((pos+width-1)//width, (pos+len(space))//width))
    assert drop and not drop.intersection(used)
    for item in spec["members"]:
        path = Path(item["path"])
        base = item["read"]["offset"]+MD_START
        for row in sorted(drop):
            limits[path] = subtract(limits[path], base+row*chunk, base+(row+1)*chunk)
    return len(drop)


def check_part(x, base, spec, name, stores, unit, level, layout, chunk, absent, faults):
    def address_for(m, moved, at):
        start, address, record = source(name, stores, unit, at)
        assert m["address"]+moved == address
        if record is None:
            assert m["kind"] == "snapshot-origin" and m["parent"] == "base"
            assert not m.get("table") and not m.get("record")
        else:
            assert m["kind"] == "snapshot-cow" and m["parent"] == m["table"] == name
            assert m["record"] == record
        absolute = start+address
        return absolute, unit-at%unit

    return check_piece(x, base, spec, level, layout, chunk, absent, faults, address_for)


def exercise(root, exe, name, mode, fixture, blocks, level, layout, unit, chunk, previous):
    views, stores, disk = fixture
    image, body, first = views[name]
    selected = "prior" if mode == "other" else name
    behavior = "cow" if mode == "other" else mode
    absent, faults = shape(selected, behavior, first, stores, unit, level, layout, chunk)
    spec, limits = inputs(root, blocks, len(disk), name, len(image), level, layout, chunk, absent, faults)
    before = fingerprint(spec)
    job = Job(exe, None, root/"job", spec)
    plan = job.plan("--directory", "docs", "--allow-partial")
    losses, rebuilt, used = oracle(image, name, stores, unit, level, layout, chunk, absent, faults)
    dropped = restrict(spec, limits, chunk, len(image), used, name, stores)
    monitor = mode in ("cow", "shared", "other", "table")
    if monitor:
        result = trace(exe, root, job.root/(plan["id"]+".json"), plan["id"], list(limits))
        total, calls, detached = observed(root, limits)
        if mode == "table":
            assert result.returncode == 1 and b"snapshot " in result.stderr, result.stderr[:195]
            assert not result.stdout and not list(job.out.iterdir()) and fingerprint(spec) == before
            if detached:
                raise IncompleteTrace
            print("MP02b table", level, layout, name, unit, chunk, total, calls, dropped, flush=True)
            return
        assert result.returncode == 0, result.stderr[:200]
        summary = json.loads(result.stdout)
        assert total == summary["read_bytes"] and calls > 0
    else:
        summary = job.call("run", plan)
    report = job.report(plan)
    assert summary == report["summary"] and fingerprint(spec) == before
    assert summary["status"] == ("partial" if losses else "completed")
    proof, = report["lvm_assemblies"]
    assert proof["lv"] == name and proof["snapshot"]["origin"] == "base"
    assert proof["snapshot"]["store"] == name
    assert proof["snapshot"]["exceptions"] == len(stores[name][2])
    assert len(report["assemblies"]) == 1
    compare(job.root, report, image, losses, rebuilt=rebuilt)
    context = spec, name, stores, unit, level, layout, chunk, absent, faults
    methods, count, size = verify_files(job, plan, report, image, body, first, losses, context, check_part)
    assert (not absent and rebuilt == 0) or (absent and rebuilt > 0)
    if mode in ("cow", "shared"):
        assert len(losses) == level-4 and all(b-a == 73 for a, b in losses)
        assert "parity-unavailable" in methods
    else:
        assert not losses and "parity-unavailable" not in methods
    if mode == "q":
        assert "raid-q" in methods
    if previous and mode in ("degraded", "cow", "shared", "q"):
        earlier = Job(previous, None, root/"earlier", spec)
        old = earlier.plan("--directory", "docs", "--allow-partial")
        earlier.call("run", old)
        reference = earlier.report(old)
        same_report(reference, report)
        assert earlier.files(old, reference) == job.files(plan, report)
        assert reference["summary"]["read_bytes"] == summary["read_bytes"]
        assert fingerprint(spec) == before
        print("MP02b compared", level, layout, name, mode, count, size, flush=True)
    if monitor:
        if detached:
            raise IncompleteTrace
        print("MP02b observed", level, layout, name, mode, total, calls, dropped, flush=True)
    print("MP02b complete", level, layout, name, mode, unit, chunk, len(absent), rebuilt,
          sum(b-a for a, b in losses), count, size, ",".join(sorted(methods)), flush=True)


def main(exe, previous):
    for level in (5, 6):
        for layout, unit, chunk in ((5, 4096, 4096), (2, PE, 16384)):
            with TemporaryDirectory() as td:
                root = Path(td)
                fixture = make_volume(root, unit)
                blocks = encode(fixture[2], level, layout, level-2, chunk)
                for name in NAMES[1:]:
                    modes = ["full", "degraded", "cow", "shared", "table"]
                    if name == "later":
                        modes.append("other")
                    if level == 6:
                        modes.append("q")
                    for mode in modes:
                        def run():
                            with TemporaryDirectory(dir=root) as folder:
                                exercise(Path(folder), exe, name, mode, fixture, blocks,
                                         level, layout, unit, chunk, previous)
                        complete_copy(run)


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    args = parser.parse_args()
    main(args.exe.resolve(strict=True), args.previous)

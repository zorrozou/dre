"""MP02b. Degraded MD -> LVM2 -> classic snapshot -> directory recovery."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import argparse

from classic_scope import NAMES, LINKS, linked
from fsranges import fingerprint
from lvm import M, PE, START, change, group, pv, segment, stripe, volume
from lvmsnapshot import exceptions
from md import START as MD_START
from mdread import graph as mdgraph
from mdten import compare
from parity import encode, positions
from restart import Job, compare as same_report
from stack import combine
from trace_files import containers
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


def placement(level, layout, chunk, physical):
    row, offset = divmod(physical, 2*chunk)
    column, inner = divmod(offset, chunk)
    data, p, q = positions(level, layout, level-2, row)
    return row, data[column], p, q, MD_START+row*chunk+inner, data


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


def inputs(root, blocks, size, name, length, level, layout, chunk, absent, faults):
    raw = mdgraph(root, blocks, size, level=level, layout=layout, unit=chunk,
                  absent=absent, span=len(blocks[0])+2*M)
    return containers(root, combine(raw, name, length), faults)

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
    # Check delivery evidence independently of the capped volume summary.
    begin = base + x["offset"]
    end = begin + x["length"]
    prefix = {item["id"]: item["read"]["offset"] for item in spec["members"]}
    m = x["mapping"]
    assert m["view"] == "selected" and m["logical"] == begin
    used = set()
    at = begin
    while at < end:
        start, address, record = source(name, stores, unit, at)
        moved = at-begin
        assert m["address"]+moved == address
        if record is None:
            assert m["kind"] == "snapshot-origin" and m["parent"] == "base"
            assert not m.get("table") and not m.get("record")
        else:
            assert m["kind"] == "snapshot-cow" and m["parent"] == m["table"] == name
            assert m["record"] == record
        absolute = start+address
        row, target, p, q, physical, data = placement(level, layout, chunk, absolute)
        step = min(end-at, unit-at%unit, chunk-absolute%chunk)
        at += step
        if target not in absent:
            key = f"leaf{target}"
            assert x["state"] == "data" and x["source_id"] == key and not x.get("derivation")
            assert x["physical"]+moved == prefix[key]+physical
            used.add("direct")
            continue

        # A derivation names one row. The first byte must be its own origin.
        proof = x["derivation"]
        assert proof["view"] == "array" and not x.get("source_id")
        assert proof["stripe"] == dict(number=row, logical=absolute-moved,
                                       data_columns=2, chunk=chunk)
        members = proof["inputs"]
        assert [v["slot"] for v in members] == list(range(level-2))
        unavailable = set(absent)
        for idx, ref in enumerate(members):
            role = "target" if idx == target else "p" if idx == p else "q" if idx == q else "data"
            assert ref["role"] == role
            if idx in absent:
                assert ref["state"] == "missing" and not ref.get("source_id")
                continue
            key = f"leaf{idx}"
            assert ref["source_id"] == key and ref["physical"]+moved == prefix[key]+physical
            for a, n in faults.get(key, []):
                if physical < a+n and a < physical+step:
                    assert a <= physical and physical+step <= a+n
                    unavailable.add(idx)
            state = "missing" if idx in unavailable else "data"
            assert ref["state"] == state
        if len(unavailable) > level-4:
            method = "parity-unavailable"
            assert x["state"] == "missing"
        else:
            assert x["state"] == "rebuilt"
            if len(set(data) & unavailable) == 2:
                method = "raid-pq"
            else:
                method = "raid-q" if p in unavailable else "raid-p"
        assert proof["method"] == method
        used.add(method)
    return used


def verify_files(job, plan, report, image, body, first, losses, context):
    aliases = {alias["path"]: x for x in report["candidates"]
               for alias in x["file"]["links"] if alias["proven"]}
    assert len(report["candidates"]) == 3 and set(aliases) == LINKS | {"docs/twin", "docs2/report"}
    active, twin, excluded = aliases["docs/report"], aliases["docs/twin"], aliases["docs2/report"]
    assert all(aliases[path] is active for path in LINKS)
    assert len({x["file"]["key"]["object"] for x in (active, twin, excluded)}) == 3
    assert excluded["disposition"] == "withheld"
    returned = {active["id"]: [], twin["id"]: []}
    files = job.files(plan, report)
    for rec, part in zip(report["receipts"], files, strict=True):
        returned[rec["candidate_id"]].append((rec["logical"]["offset"], part))
    methods = set()
    for item, pos in ((active, first), (twin, image.rindex(body))):
        assert item["storage_version"] == report["lvm_assemblies"][0]["storage_version"]
        gaps = [(a-pos, b-pos) for a, b in losses if pos <= a < pos+len(body)]
        total = sum(b-a for a, b in gaps)
        assert item["readable"] == len(body)-total
        found = []
        cursor = 0
        for piece in item["content"]:
            assert piece["offset"] == cursor and piece["length"] > 0
            methods.update(check_part(piece, pos, *context))
            if piece["state"] == "missing":
                found.append((cursor, cursor+piece["length"]))
            cursor += piece["length"]
        assert cursor == len(body) and found == gaps
        parts = sorted(returned[item["id"]])
        if not total:
            assert parts == [(0, body)] and item["grade"] == "mapped"
        else:
            assert item["grade"] == "partial" and item["disposition"] == "fragments"
            cursor = 0
            unavailable = dict(gaps)
            for offset, data in parts:
                cursor = unavailable.get(cursor, cursor)
                assert cursor == offset and data and body[offset:offset+len(data)] == data
                assert not any(a < offset+len(data) and offset < b for a, b in gaps)
                cursor += len(data)
            assert unavailable.get(cursor, cursor) == len(body)
    assert all(a >= first and b <= first+len(body) for a, b in losses)
    assert returned[twin["id"]] == [(0, body)]
    return methods, len(files), sum(map(len, files))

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
    methods, count, size = verify_files(job, plan, report, image, body, first, losses, context)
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

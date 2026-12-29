"""Independent MD and receipt checks shared by the two LVM snapshot suites."""
from classic_scope import LINKS
from lvm import M
from md import START as MD_START
from mdread import graph as mdgraph
from parity import positions
from stack import combine
from trace_files import containers


def placement(level, layout, chunk, physical):
    row, offset = divmod(physical, 2*chunk)
    column, inner = divmod(offset, chunk)
    data, p, q = positions(level, layout, level-2, row)
    return row, data[column], p, q, MD_START+row*chunk+inner, data


def inputs(root, blocks, size, name, length, level, layout, chunk, absent, faults):
    raw = mdgraph(root, blocks, size, level=level, layout=layout, unit=chunk,
                  absent=absent, span=len(blocks[0])+2*M)
    return containers(root, combine(raw, name, length), faults)


def check_piece(x, base, spec, level, layout, chunk, absent, faults, address_for):
    # Check delivery evidence independently of the capped volume summary.
    begin = base + x["offset"]
    end = begin + x["length"]
    prefix = {item["id"]: item["read"]["offset"] for item in spec["members"]}
    m = x["mapping"]
    assert m["view"] == "selected" and m["logical"] == begin
    used = set()
    at = begin
    while at < end:
        moved = at-begin
        absolute, available = address_for(m, moved, at)
        row, target, p, q, physical, data = placement(level, layout, chunk, absolute)
        step = min(end-at, available, chunk-absolute%chunk)
        assert step > 0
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


def verify_files(job, plan, report, image, body, first, losses, context, check_part):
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

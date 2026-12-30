"""XF06g. Deleted files in XFS data-section chunks which have been freed."""
import argparse
from hashlib import shake_256, sha256
from pathlib import Path
import re
import subprocess

from baseline import run_one
from restart import Job
from xfscases import FROZEN
from xfsdevices import CURRENT_XFS
from xfsdevices import retained_case, create, require_lab, spec, trial
from xfsreleased import MODE, PART, numbers, historical, faults, restart


def xfs_info(image, *commands):
    args = ["xfs_db", "-r"]
    for command in commands:
        args.extend(["-c", command])
    return subprocess.check_output([*args, image], text=True, timeout=60)


def originals(root, interleaved=False):
    # Independent sources: pre-unlink FIEMAP, the unmounted image,
    # the current free space and inode btree from xfsprogs.
    image = root / "image"
    header = xfs_info(image, "agi 0", "addr root", "print recs")
    rows = re.findall(r"^\s*\d+:\[(\d+),0,64,(\d+),(0x[0-9a-f]+)\]", header, re.M)
    assert len(rows) == 1, header[:240]
    start, count, mask = rows[0]
    assert int(start) == 128 and int(count) == int(mask, 16).bit_count() == 59
    surviving = {128+i for i in range(64) if int(mask, 16) & (1 << i)}
    free = xfs_info(image, "freesp -d")
    ag = [(int(begin)*4096, (int(begin)+int(size))*4096)
          for begin, size in re.findall(r"^\s*0\s+(\d+)\s+(\d+)\s*$", free, re.M)]
    assert ag
    out, blocks, seen = {}, set(), set()
    with image.open("rb") as f:
        for line in (root/"positions").read_text().splitlines():
            tag, *row = line.split()
            index, number, length, *fields = map(int, row)
            assert tag == "DRE_RANGE" and index not in seen and number not in out
            seen.add(index)
            layout = (18,)
            if interleaved:
                for first, parts in ((60, (8,10)), (130, (5,7,6)), (200, (1,3,8,6))):
                    if first <= index < first+8:
                        layout = parts
            assert length == len(layout) and len(fields) == 4*length
            body = shake_256(f"data-{index}".encode("ascii")).digest(71047)
            spans = []
            cursor = 0
            for i, count in enumerate(layout):
                logical, pos, size, flags = fields[4*i:4*i+4]
                assert logical == cursor and size == count*4096 and flags == int(i == length-1)
                assert pos % 4096 == 0 and any(a <= pos and pos+size <= b for a, b in ag)
                footprint = set(range(pos, pos+size, 4096))
                assert not blocks & footprint
                blocks.update(footprint)
                data = body[logical:logical+size]
                assert data
                f.seek(pos)
                assert f.read(len(data)) == data
                spans.append((logical, pos, len(data)))
                cursor += size
            assert cursor == 18*4096
            out[number] = (spans, body)
    assert seen == set(range(240)) and surviving < set(out)
    if not interleaved:
        assert set(out) == set(range(133, 373))
    return out, surviving


def check_content(r, bodies, expected, truth):
    observed = numbers(r)
    # Print counts and synthetic object numbers only. Keep the failing
    # distribution available when a disposable volume has been removed.
    unique = len(set(bodies))
    if len(bodies) != unique or unique != len(expected) or observed != expected:
        raise AssertionError(("XFS delivery counts", len(bodies), unique, len(expected),
                              "missing", sorted(expected-observed)[:32],
                              "extra", sorted(observed-expected)[:32]))
    by_id = {c["id"]: c for c in r["candidates"]}
    for receipt, body in zip(r["receipts"], bodies, strict=True):
        candidate = by_id.pop(receipt["candidate_id"])
        obj = candidate["file"]
        n = int(obj["key"]["object"])
        spans, original = truth[n]
        assert len(obj["runs"]) == len(spans)
        for run, (logical, offset, size) in zip(obj["runs"], spans, strict=True):
            assert run["physical"] == offset and run["offset"] == logical
            assert run["state"] == "data" and run["length"] == size
        assert body == original
        assert receipt["verified"] and receipt["sha256"] == sha256(original).hexdigest()
    assert not by_id


def legacy(root, path, truth, released, tag="XF06g"):
    results = {}
    if not path:
        return results
    for name, arguments in (("xfsrecover", ("-q", "-o", "$OUT")),
                            ("xfsrecover-go", ("-out", "$OUT"))):
        binary = path/name
        assert sha256(binary.read_bytes()).hexdigest() == FROZEN[name]
        source = root / "image"
        targets = {str(no): item[1] for no, item in truth.items()}
        result = run_one(source, name, [binary, *arguments, "$INPUT"], targets,
                         lambda rel: rel.startswith(("files/", "partial/", "raw/")))
        matched = {int(x) for x in result["confirmed"]}
        results[name] = (result["exit"], matched)
        print(tag, "legacy", name, len(matched), len(matched & released), flush=True)
        if matched != set(truth):
            print(tag, "missing", name, sorted(set(truth)-matched), flush=True)
    for status, matched in results.values():
        assert status == 0 and matched <= set(truth)
        if tag == "XF06g":
            assert matched == set(truth)
    return {name: matched for name, (_, matched) in results.items()}


def upgrade(exe, previous, root, doc, truth, surviving, old="12", tag="XF06g"):
    current = CURRENT_XFS
    j = Job(exe, None, root / "upgrade", doc, ("--driver", "xfs", "--method", "standard", *PART))
    plans, indices = {}, {}
    versions = ((previous, old, surviving), (exe, current, set(truth)))
    for binary, version, expected in versions:
        j.exe = binary
        plan = j.plan("--list-only", "--save-index")
        j.call("run", plan)
        report = j.report(plan)
        assert report["filesystems"][0]["driver"] == dict(name="xfs", version=version)
        assert numbers(report) == expected and not list(j.out.iterdir())
        plans[version] = plan
        indices[version] = report["summary"]["index_id"]
    assert indices[old] != indices[current] and plans[old]["id"] != plans[current]["id"]
    for binary, foreign in ((previous, current), (exe, old)):
        j.exe = binary
        j.call("resume", plans[foreign], fail=True)
        j.call("run", j.plan("--from-index", indices[foreign]), fail=True)
        assert not list(j.out.iterdir())
    for binary, own, expected in versions:
        j.exe = binary
        plan = j.plan("--from-index", indices[own], "--join-fragments")
        j.call("run", plan)
        report = j.report(plan)
        assert report["summary"]["reused_index"] == indices[own]
        check_content(report, j.files(plan, report), expected, truth)
    print(tag, "upgrade", old, current, len(surviving), len(truth), flush=True)


def gaps(exe, root, truth, released):
    target = min(released)
    spans, body = truth[target]
    pos = spans[0][1]
    for start, end in ((0, 1), (4063, 4127), (len(body)-1, len(body)), (0, len(body))):
        doc = spec(root, None)
        doc["members"][0]["gaps"] = [dict(offset=pos+start, length=end-start)]
        report, got = trial(exe, root, doc, *PART, "--object", str(target))
        pieces = [(off, part) for off, part in ((0, body[:start]), (end, body[end:])) if part]
        assert got == [part for _, part in pieces]
        receipts = report.get("receipts") or []
        assert len(receipts) == len(pieces)
        for (off, part), rec in zip(pieces, receipts, strict=True):
            assert rec["verified"] and rec["sha256"] == sha256(part).hexdigest()
            assert rec["file"].endswith(".part")
            assert rec["logical"] == dict(offset=off, length=len(part))
        if pieces:
            cand, = report["candidates"]
            assert cand["grade"] == "partial" and cand["readable"] == len(body)-(end-start)
            assert cand["file"]["require_partial"] and not cand["file"].get("links")
        else:
            assert not report["summary"]["written"]
        adjacent = target+1
        other, data = trial(exe, root, doc, *PART, "--object", str(adjacent))
        check_content(other, data, {adjacent}, truth)
    print("XF06g gaps 4 neighbours 4", flush=True)


def check(exe, root, previous, tools):
    create(root, "ordinary")
    doc = spec(root, None)
    truth, surviving = originals(root)
    released = set(truth)-surviving
    legacy(root, tools, truth, released)
    ordinary, base = trial(exe, root, doc)
    check_content(ordinary, base, surviving, truth)
    split = {int(c["file"]["key"]["object"]) for c in ordinary["candidates"]
             if any(e["check"] == "XFS split unlink" for e in c["evidence"])}
    if split:
        print("XF06g split", sorted(split), flush=True)
    if previous:
        r, b = trial(previous, root, doc)
        check_content(r, b, surviving - split, truth)
        r, b = trial(previous, root, doc, *PART)
        assert not b and r["summary"]["status"] == "partial"
        print("XF06g previous", len(surviving - split), 0, flush=True)
        upgrade(exe, previous, root, doc, truth, surviving - split)
    r, b = trial(exe, root, doc, *PART)
    print("XF06g data", len(base), sum(map(len, base)), len(b), sum(map(len, b)), flush=True)
    check_content(r, b, released, truth)
    by_id = historical(r, b, "main")
    for c in r["candidates"]:
        assert any(e["check"] == "XFS data allocation history" and e["result"] == "corroborated" for e in c["evidence"])
        assert not any(e["check"] == "XFS realtime" for e in c["evidence"])
    together, got = trial(exe, root, doc, "--method", "standard", *PART)
    check_content(together, got, set(truth), truth)
    assert {c["id"] for c in together["candidates"]} == set(by_id) | {c["id"] for c in ordinary["candidates"]}
    assert not set(b).intersection(base)
    print("XF06g combined", len(got), sum(map(len, got)), flush=True)
    candidate = r["candidates"][-1]
    value = by_id[candidate["id"]]
    target = candidate["file"]["key"]["object"]
    for opts in (MODE, (*PART, "--directory", "d"), (*PART, "--match-sha256", sha256(value).hexdigest())):
        result, data = trial(exe, root, doc, *opts)
        assert not data and result["summary"]["written"] == 0
    single, data = trial(exe, root, doc, *PART, "--object", target)
    assert single["candidates"] == [candidate] and data == [value]
    print("XF06g grant", 3, 1, flush=True)
    restart(exe, root, doc, r, by_id, "main")
    gaps(exe, root, truth, released)
    faults(exe, root, doc, released, ordinary=True)


if __name__ == "__main__":
    require_lab()
    args = argparse.ArgumentParser()
    args.add_argument("exe", type=Path)
    args.add_argument("--previous", type=Path)
    args.add_argument("--tools", type=Path)
    options = args.parse_args()
    with retained_case("ordinary") as work:
        check(options.exe.resolve(strict=True), Path(work),
              options.previous.resolve(strict=True) if options.previous else None,
              options.tools.resolve(strict=True) if options.tools else None)

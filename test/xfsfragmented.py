"""XF06h. Independently mapped XFS files with 2, 3 or 4 interleaved extents."""
import argparse
from collections import Counter
from hashlib import sha256
from pathlib import Path
import re
from tempfile import TemporaryDirectory

from xfsdatareleased import originals, check_content, legacy, upgrade
from xfsdevices import create, require_lab, spec, trial
from xfsreleased import PART, historical, numbers

JOIN = (*PART, "--join-fragments")


def compare(root, tools, truth, multi, complete):
    # Legacy tools sometimes omit different multi-extent files. Demand
    # every independent original, plus each exact result of either tool.
    assert len(complete) == 240 and complete == set(truth)
    if not tools:
        return
    matched = legacy(root, tools, truth, multi, "XF06h")
    assert set(matched) == {"xfsrecover", "xfsrecover-go"}
    for old in matched.values():
        assert set(truth)-multi <= old
        assert {len(truth[n][0]) for n in old & multi} == {2,3,4}
        assert old <= complete
    union = set.union(*matched.values())
    assert not union-complete
    print("XF06h comparison", len(union), len(complete-union), len(union-complete), flush=True)


def pieces(exe, root, doc, truth, extra, *, args=PART, tag="XF06h"):
    report, got = trial(exe, root, doc, *args)
    assert numbers(report) == extra and len(got) == 229
    keyed = {c["id"]: int(c["file"]["key"]["object"]) for c in report["candidates"]}
    todo = {(obj, pos): truth[obj][1][pos:pos+size]
            for obj in extra for pos, _, size in truth[obj][0]}
    for rec, data in zip(report["receipts"], got, strict=True):
        obj = keyed[rec["candidate_id"]]
        assert todo.pop((obj, rec["logical"]["offset"])) == data
        assert len(data) == rec["logical"]["length"] and rec["file"].endswith(".part")
        assert rec["verified"] and rec["sha256"] == sha256(data).hexdigest()
    assert not todo
    print(tag, "segments", len(got), sum(map(len, got)), flush=True)


def gaps(exe, root, truth, multi, *, args=JOIN, tag="XF06h"):
    # One affected file per layout. Remove bytes at both sides of
    # physical jumps, a middle extent and all but two edge bytes.
    count = 0
    for parts in (2, 3, 4):
        target, other = sorted(n for n in multi if len(truth[n][0]) == parts)[:2]
        spans, body = truth[target]
        cuts = [(spans[1][0]-11, spans[1][0]+17),
                (spans[-1][0], len(body)),
                (1, len(body)-1)]
        if parts > 2:
            cuts.append((spans[1][0], spans[2][0]))
        for start, stop in cuts:
            doc = spec(root, None)
            gaps = []
            for logical, physical, length in spans:
                a, b = max(logical, start), min(logical+length, stop)
                if a < b:
                    gaps.append(dict(offset=physical+a-logical, length=b-a))
            assert sum(row["length"] for row in gaps) == stop-start
            doc["members"][0]["gaps"] = sorted(gaps, key=lambda x: x["offset"])
            report, got = trial(exe, root, doc, *args, "--object", str(target))
            expected = [(off, p) for off, p in ((0, body[:start]), (stop, body[stop:])) if p]
            assert got == [p for off, p in expected]
            candidate, = report["candidates"]
            assert candidate["grade"] == "partial" and candidate["readable"] == len(body)-stop+start
            assert candidate["file"]["require_partial"] and not candidate["file"].get("links")
            for rec, (off, p) in zip(report["receipts"], expected, strict=True):
                assert rec["logical"] == dict(offset=off, length=len(p))
                assert rec["verified"] and rec["sha256"] == sha256(p).hexdigest()
                assert rec["file"].endswith(".part")
            report, other_content = trial(exe, root, doc, *args, "--object", str(other))
            check_content(report, other_content, {other}, truth)
            count += 1
    print(tag, "gaps", count, "neighbours", count, flush=True)


def check(exe, root, previous, tools):
    create(root, "interleaved")
    doc = spec(root, None)
    truth, surviving = originals(root, True)
    extra = set(truth) - surviving
    multi = {n for n, (runs, _) in truth.items() if len(runs) > 1}
    assert multi < extra
    assert Counter(len(truth[n][0]) for n in multi) == {2: 8, 3: 8, 4: 8}
    assert len(extra) == 181
    if previous:
        upgrade(exe, previous, root, doc, truth, set(truth)-multi, "13", "XF06h")
    base, data = trial(exe, root, doc)
    check_content(base, data, surviving, truth)
    report, got = trial(exe, root, doc, *JOIN)
    print("XF06h released", len(got), sum(map(len, got)), flush=True)
    check_content(report, got, extra, truth)
    by_id = historical(report, got, "main")
    for candidate in report["candidates"]:
        issue, = [x for x in candidate["evidence"] if x["check"] == "XFS data allocation history"]
        stamps = re.findall(r"\b[0-9a-f]{16}\b", issue["reason"])
        assert stamps == sorted(stamps, reverse=True) and len(stamps) == len(candidate["file"]["runs"])
    combined, got = trial(exe, root, doc, "--method", "standard", *JOIN)
    check_content(combined, got, set(truth), truth)
    assert {c["id"] for c in combined["candidates"]} == set(by_id) | {c["id"] for c in base["candidates"]}
    print("XF06h total", len(got), sum(map(len, got)), "added", len(multi),
          sum(len(truth[n][1]) for n in multi), flush=True)
    compare(root, tools, truth, multi, numbers(combined))
    pieces(exe, root, doc, truth, extra)
    gaps(exe, root, truth, multi)


if __name__ == "__main__":
    require_lab()
    args = argparse.ArgumentParser()
    args.add_argument("exe", type=Path)
    args.add_argument("--previous", type=Path)
    args.add_argument("--tools", type=Path)
    options = args.parse_args()
    with TemporaryDirectory() as work:
        check(options.exe.resolve(strict=True), Path(work),
              options.previous.resolve(strict=True) if options.previous else None,
              options.tools.resolve(strict=True) if options.tools else None)

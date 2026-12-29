"""XF06j. Commit every allocation before converting the released XFS data."""
import argparse
from collections import Counter
from pathlib import Path
import re
from tempfile import TemporaryDirectory

from xfsdatareleased import check_content, legacy, originals
from xfsdevices import create, require_lab, spec, trial
from xfsfragmented import gaps, JOIN, pieces
from xfsreleased import historical, MODE, numbers

BOTH = ("--method", "standard", *JOIN)


def check(exe, root, tools, previous):
    create(root, "xreserve")
    doc = spec(root, None)
    truth, indexed = originals(root, True)
    absent = set(truth)-indexed
    multi = {n for n, (runs, _) in truth.items() if len(runs)>1}
    assert len(indexed) == 59 and len(absent) == 181 and multi < absent
    assert Counter(len(truth[n][0]) for n in multi) == {2:8, 3:8, 4:8}
    if previous:
        report, bodies = trial(previous, root, doc, *BOTH)
        prior = numbers(report)
        check_content(report, bodies, prior, truth)
        assert prior == set(truth)-multi
        print("XF06j prior", len(prior), len(multi-prior), flush=True)

    base, normal = trial(exe, root, doc)
    check_content(base, normal, indexed, truth)
    report, got = trial(exe, root, doc, *JOIN)
    check_content(report, got, absent, truth)
    by_id = historical(report, got, "main")
    verified = set()
    repeated = 0
    for c in report["candidates"]:
        row = c["file"]
        n = int(row["key"]["object"])
        proof = {e["check"]:e for e in c["evidence"]}
        note = proof.get("XFS reservation history")
        if n not in multi:
            assert not note
            continue
        verified.add(n)
        assert note["result"] == "corroborated"
        events = re.findall(r"\b([0-9a-f]{16}) at ([0-9]+) extents?\b", note["reason"])
        times = [x for x, _ in events]
        counts = [int(k) for _, k in events]
        assert times and times == sorted(set(times))
        assert counts == sorted(counts)
        assert sorted(set(counts)) == list(range(1, len(row["runs"])+1))
        repeated += len(times)-len(set(counts))
        staged = proof["XFS staged allocation"]
        assert staged["result"] == "corroborated"
        seq = re.findall(r"\b[0-9a-f]{16}\b", staged["reason"])
        assert seq[-2] == times[0] and seq[-1] > times[-1]
        ends = re.findall(r"\b[0-9a-f]{16}\b", proof["XFS data allocation history"]["reason"])
        assert len(ends) == len(row["runs"]) and min(ends) > seq[-1]
    assert verified == multi
    print("XF06j history", len(multi), sum(len(truth[n][0]) for n in verified), repeated, flush=True)

    combined, got = trial(exe, root, doc, *BOTH)
    check_content(combined, got, set(truth), truth)
    assert {c["id"] for c in combined["candidates"]} == set(by_id) | {c["id"] for c in base["candidates"]}
    print("XF06j total", len(normal), len(by_id), len(got), sum(map(len, got)), flush=True)
    if tools:
        recovered = legacy(root, tools, truth, multi, "XF06j")
        assert set(recovered) == {"xfsrecover", "xfsrecover-go"}
        union = set.union(*recovered.values())
        assert union <= numbers(combined)
        print("XF06j comparison", len(union), len(union & multi), len(union-numbers(combined)), flush=True)

    for grant in (MODE, (*JOIN, "--directory", "d")):
        result, none = trial(exe, root, doc, *grant)
        assert not none and not result["summary"]["written"]
    print("XF06j grants", 2, flush=True)
    pieces(exe, root, doc, truth, absent, tag="XF06j")
    gaps(exe, root, truth, multi, tag="XF06j")


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    parser.add_argument("--tools", type=Path)
    args = parser.parse_args()
    with TemporaryDirectory() as tmp:
        check(args.exe.resolve(strict=True), Path(tmp), args.tools, args.previous)

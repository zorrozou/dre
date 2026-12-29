"""XF06i. A forced commit between XFS inode and payload allocation."""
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


def check(exe, root, tools, previous, mode):
    create(root, mode)
    doc = spec(root, None)
    truth, indexed = originals(root, True)
    absent = set(truth)-indexed
    multi = {n for n, (runs, _) in truth.items() if len(runs)>1}
    assert len(indexed) == 59 and len(absent) == 181 and multi < absent
    assert Counter(len(truth[n][0]) for n in multi) == {2:8, 3:8, 4:8}
    first = set(range(192, 256))
    assert first < absent
    # The first group of eight files is opened before fsync and their
    # first allocation. Their numbers come from FIEMAP's sidecar.
    opened = {int(row.split()[2]) for row in (root/"positions").read_text().splitlines()
              if 60 <= int(row.split()[1]) < 68}
    assert len(opened) == 8 and opened < first and opened == first & multi

    if previous:
        report, original = trial(previous, root, doc, *BOTH)
        prior = numbers(report)
        check_content(report, original, prior, truth)
        assert prior and prior.isdisjoint(first)
        print("XF06i prior", mode, len(prior), len(first-prior), flush=True)

    base, data = trial(exe, root, doc)
    check_content(base, data, indexed, truth)
    report, got = trial(exe, root, doc, *JOIN)
    check_content(report, got, absent, truth)
    by_id = historical(report, got, "main")
    staged, seeded, converted = set(), set(), set()
    for c in report["candidates"]:
        row = c["file"]
        proof = {x["check"]:x for x in c["evidence"]}
        issued = proof.get("XFS staged allocation")
        number = int(row["key"]["object"])
        if not issued:
            continue
        assert issued["result"] == "corroborated"
        staged.add(number)
        values = re.findall(r"\b[0-9a-f]{16}\b", issued["reason"])
        assert values == sorted(values)
        if "same-generation empty" in issued["reason"]:
            seeded.add(number)
        if "reserved unwritten" in issued["reason"]:
            converted.add(number)
        assert len(values) == 2 + (number in seeded) + (number in converted)
        created, linked = values[0], values[-1]
        assert created < linked and row["key"]["snapshot"] == "released-"+created
        assert "linked fork "+linked in proof["XFS released chunks"]["reason"]
        released = re.findall(r"\b[0-9a-f]{16}\b", proof["XFS data allocation history"]["reason"])
        assert len(released) == len(row["runs"]) and all(at > linked for at in released)
    assert first <= staged and opened <= seeded
    if mode in ("xstagedall","xstageedges"):
        prior_groups = {n for n in multi if len(truth[n][0]) in (2,3)}
        assert prior_groups <= converted
        if mode == "xstagedall":
            assert staged == absent
        assert len(prior_groups) == 16
    print("XF06i staged", mode, len(first & staged), len(opened & seeded),
          len(staged), len(seeded), len(converted), flush=True)

    combined, got = trial(exe, root, doc, *BOTH)
    check_content(combined, got, set(truth), truth)
    assert {c["id"] for c in combined["candidates"]} == set(by_id) | {c["id"] for c in base["candidates"]}
    print("XF06i total", mode, len(data), len(by_id), len(got), sum(map(len,got)), flush=True)
    if tools:
        recovered = legacy(root, tools, truth, first, "XF06i")
        assert set(recovered) == {"xfsrecover", "xfsrecover-go"}
        union = set.union(*recovered.values())
        assert union <= numbers(combined)
        print("XF06i comparison", mode, len(union), len(truth)-len(union), len(union-numbers(combined)), flush=True)

    for grant in (MODE, (*JOIN, "--directory", "d")):
        result, none = trial(exe, root, doc, *grant)
        assert not none and not result["summary"]["written"]
    print("XF06i grants", 2, flush=True)
    if mode != "xstagedall":
        return
    pieces(exe, root, doc, truth, absent, tag="XF06i")
    gaps(exe, root, truth, multi, tag="XF06i")


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    parser.add_argument("--tools", type=Path)
    args = parser.parse_args()
    for mode in ("xstaged", "xstageedges", "xstagedall"):
        with TemporaryDirectory() as tmp:
            check(args.exe.resolve(strict=True), Path(tmp), args.tools, args.previous, mode)

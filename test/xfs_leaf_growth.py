"""XF07k. Match a compact directory and a later leaf1 before release."""
import argparse
import re
from pathlib import Path

from xfsaliases import CURRENT, FORMER, PAYLOADS, check_report, path_hint, references, saved, scope
from xfsblockaliases import record
from xfsdevices import create, retained_case, require_lab, seal_xlog, spec, trial, write_at
from xfsfinalnames import upgrade

MODES = ("xaliasgrowheld", "xaliasgrowlast", "xaliasblockgrowheld", "xaliasblockgrowlast")
STAMPS = {"old": "d/memo", "replace": "d/target", "raw": "d/raw-ff"}


def compare(old, root, doc, ids, got, last, label):
    report, data = trial(old, root, doc, "--include-live")
    seen = {int(c["file"]["key"]["object"]): c for c in report["candidates"]}
    expected = {key for key, number in ids.items() if number in seen}
    assert len(report["candidates"]) == len(seen) == len(expected)
    # Replaying a retained volume is exact. On independent kernel builds
    # the earlier scanner sometimes also misses the replaced target.
    if last:
        assert expected == set(CURRENT), (label, expected)
    else:
        assert expected in (set(PAYLOADS)-{"raw"}, set(PAYLOADS)-{"raw", "replace"}), (label, expected)
    assert sorted(data) == sorted(PAYLOADS[k] for k in expected), (label, expected)
    for key in expected:
        earlier = seen[ids[key]]
        item = got[key]
        for attr in ("id", "grade", "content"):
            assert earlier[attr] == item[attr]
        assert earlier["file"]["runs"] == item["file"]["runs"]
        if key in CURRENT:
            assert earlier["file"]["links"] == item["file"]["links"]
    print("prior growth", label, len(data), sum(map(len, data)), len(got), 38929, flush=True)


def check(exe, root, prior, label):
    doc, ids = spec(root, None), references(root)
    report, data = trial(exe, root, doc, "--include-live")
    got = check_report(report, data, ids, PAYLOADS, leaf=True)
    assert len(got) == len(data) == 5 and sum(map(len, data)) == 38929
    assert sum(len(got[k]["file"]["links"]) for k in FORMER) == 8
    last = "last" in label
    marks = set()
    for key, name in STAMPS.items():
        for link in got[key]["file"]["links"]:
            found = re.search(r"before directory growth at ([0-9a-f]{16})", link["reason"])
            assert bool(found) == (path_hint(link) == name)
            if found:
                start = int(found[1], 16)
                observed = int(re.search(r"log record ([0-9a-f]{16}),", link["reason"])[1], 16)
                assert 0 < start < observed
                marks.add(start)
        if last or key == "raw":
            kind = {"old": "leaf1 two hard links", "replace": "leaf1 pair at",
                    "raw": "leaf1 directory observations"}[key]
            evidence, = [e for e in got[key]["file"]["evidence"] if e["check"] == "XFS linked versions"]
            assert evidence["result"] == "corroborated" and kind in evidence["reason"]
    stamp, = marks
    if prior:
        compare(prior, root, doc, ids, got, last, label)
    return got, doc, ids, stamp


def conflicts(exe, root, doc, ids, got, stamp):
    # The compact directory is in the same log record as file creation.
    # Preserve the index, the later names, and every file mapping. Only
    # one early name in the compact directory is made inconsistent.
    image = root/"image"
    at, original, clear, word = record(image, stamp)
    seal = seal_xlog(original)
    for text in (b"memo", b"target", b"raw-\xff", b"new", b"current"):
        assert clear[512:].count(text) == 1, text
        pos = clear.index(text, 512)
        altered = bytearray(original)
        altered[word(pos)] ^= 1
        seal(altered)
        try:
            write_at(image, at, altered)
            report, data = trial(exe, root, doc, "--include-live")
            assert sorted(data) == sorted(PAYLOADS[k] for k in CURRENT), (text, len(data))
            assert {c["id"] for c in report["candidates"]} == {got[k]["id"] for k in CURRENT}
        finally:
            write_at(image, at, original)
    report, data = trial(exe, root, doc, "--include-live")
    assert check_report(report, data, ids, PAYLOADS, leaf=True) == got
    print("XF07k conflicts", 5, 10, 5, flush=True)


def main():
    require_lab()
    p = argparse.ArgumentParser()
    p.add_argument("exe", type=Path)
    p.add_argument("--previous", type=Path)
    args = p.parse_args()
    exe = args.exe.resolve(strict=True)
    for suffix in ("", "1k", "4k"):
        for mode in MODES:
            label = mode+suffix
            with retained_case(label) as root:
                create(root, label)
                got, doc, ids, stamp = check(exe, root, args.previous, label)
                print("XF07k complete", label, 5, 38929, 8, 3, flush=True)
                if label == "xaliasgrowlast":
                    conflicts(exe, root, doc, ids, got, stamp)
                    scope(exe, root, doc, ids, leaf=True, tag="grown")
                    saved(exe, root, doc, ids, leaf=True, tag="grown")
                    if args.previous:
                        upgrade(exe, args.previous, root, doc, ids, old="39", tag="grown",
                                leaf=True, previous_keys=CURRENT)


if __name__ == "__main__":
    main()

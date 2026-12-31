"""XF07ab. Recheck staged replacement against independent on-disk observations."""
import argparse
from pathlib import Path
import re

from xfsaliases import PAYLOADS, check_report, references
from xfsblockaliases import record
from xfsdevices import create, require_lab, retained_case, seal_xlog, spec, trial, write_at
from xfsfinalnames import upgrade
from xfsrefcount import read_at, reseal


def conflicts(exe, root, doc, ids, full):
    image = root/"image"
    prior = full["replace"]
    link, = prior["file"]["links"]
    event = link["name_change"]
    assert event["kind"] == "reassigned" and link["path"] == "d/target"
    note, = [e["reason"] for e in prior["evidence"] if e["check"] == "XFS linked versions"]
    match = re.search(r"empty inode ([0-9a-f]{16}) then full allocation ([0-9a-f]{16})", note)
    assert match and "both names present from empty target creation" in note
    created, allocated = (int(value, 16) for value in match.groups())
    before, after = int(event["observed"]), int(event["changed"])
    assert created < allocated < before < after
    expected = set(PAYLOADS) - {"replace"}
    checks = 0

    def check(where, was, change, how):
        nonlocal checks
        assert change != was and len(change) == len(was)
        try:
            write_at(image, where, change)
            report, bodies = trial(exe, root, doc, "--include-live")
            assert sorted(bodies) == sorted(PAYLOADS[k] for k in expected), (
                how, sorted(k for k, v in PAYLOADS.items() if v in bodies))
            seen = check_report(report, bodies, ids, expected)
            assert len(report["candidates"]) == len(expected)
            for k in expected:
                for field in ("size", "runs", "links", "status"):
                    assert seen[k]["file"][field] == full[k]["file"][field], (how, k, field)
            checks += 1
            print("evidence check", checks, how, flush=True)
        finally:
            write_at(image, where, was)
            assert read_at(image, where, len(was)) == was

    # Validate the short-form entry and its inode in each independently
    # committed parent. Retain the original record framing and checksum.
    for order in (created, allocated, before, after):
        at, body, page, word = record(image, order)
        targets = ((b"target", "new"),) if order == after else (
            (b"target", "replace"), (b"new", "new"))
        for name, key in targets:
            pattern = name + b"\x01" + ids[key].to_bytes(4, "big")
            assert page.count(pattern, 512) == 1
            pos = page.index(pattern, 512) + len(name) + 1
            raw = bytearray(body)
            for i, v in enumerate(ids["active"].to_bytes(4, "big")):
                raw[word(pos+i)] = v
            seal_xlog(body)(raw)
            check(at, body, raw, (order, name))

    # The generated files all occupy the first allocation group.
    for key, offsets in (("replace", (95, 119, 176, 193)), ("new", (95, 151, 511))):
        at = ids[key]*512
        slot = read_at(image, at, 512)
        assert slot[:2] == b"IN" and int.from_bytes(slot[152:160], "big") == ids[key]
        for i in offsets:
            change = bytearray(slot)
            change[i] ^= 1
            reseal(change, 100)
            check(at, slot, change, (key, i))

    report, bodies = trial(exe, root, doc, "--include-live")
    assert checks == 14 and check_report(report, bodies, ids, PAYLOADS) == full
    print("XF07ab restored", checks, len(bodies), sum(map(len, bodies)), flush=True)


def run(root, exe, previous):
    create(root, "xaliasstaggered")
    doc, ids = spec(root, None), references(root)
    report, bodies = trial(exe, root, doc, "--include-live")
    full = check_report(report, bodies, ids, PAYLOADS)
    if previous:
        upgrade(exe, previous, root, doc, ids, old="72", tag="XF07ab",
                previous_keys=set(PAYLOADS) - {"replace"})
    conflicts(exe, root, doc, ids, full)


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    args = parser.parse_args()
    with retained_case("xaliasstaggered") as tmp:
        run(Path(tmp), args.exe.resolve(strict=True), args.previous)

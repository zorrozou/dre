"""XF07e. A renamed XFS file is unlinked, cleared, then closed."""
import argparse
from pathlib import Path

from xfsaliases import PAYLOADS, check_report, compare, references, saved, scope
from xfsblockaliases import dependencies, record
from xfsdevices import retained_case, create, require_lab, seal_xlog, spec, trial, write_at
from xfsrefcount import read_at, reseal


def conflicts(exe, root, doc, ids, full, block):
    image = root/"image"
    # Establish dependencies before the first mutation. A split
    # retirement with a blank fork can borrow the very same directory
    # image for the independently verified same-name replacement.
    needs = dependencies(image, ids, full)
    assert "raw" in needs
    target, = full["replace"]["file"]["links"]
    swap = target["name_change"]
    assert swap["kind"] == "reassigned" and target["path"] == "d/target"
    assert all(h["parent"] == target["parent"] for h in full["raw"]["file"]["links"])

    def change(where, old, new, missing):
        expected = set(PAYLOADS) - missing
        try:
            write_at(image, where, new)
            r, got = trial(exe, root, doc, "--include-live")
            seen = check_report(r, got, ids, expected, padded=True)
            assert len(r["candidates"]) == len(seen) == len(expected)
            for k in expected:
                for field in ("id", "content", "grade", "disposition", "readable"):
                    assert seen[k][field] == full[k][field], (k, field)
                for field in ("key", "status", "runs", "size", "links"):
                    assert seen[k]["file"][field] == full[k]["file"][field], (k, field)
        finally:
            write_at(image, where, old)

    # This fixture puts the five regular files in the first AG.
    where = ids["raw"]*512
    slot = read_at(image, where, 512)
    assert slot[:2] == b"IN" and int.from_bytes(slot[152:160], "big") == ids["raw"]
    for offset in (5, 63, 71, 95, 119, 151, 176, 193):
        row = bytearray(slot)
        row[offset] ^= 1
        reseal(row, 100)
        change(where, slot, row, {"raw"})

    # Change each directory observation independently, retaining a valid
    # transaction checksum. Derive both record positions from the history.
    links = full["raw"]["file"]["links"]
    assert len(links) == 2
    shared = 0
    for link in links:
        mark = link["name_change"]
        name = b"plain" if mark["kind"] == "last_unlink" else b"raw-\xff"
        at, body, page, word = record(image, int(mark["observed"]), block=block)
        start = page.index(b"XDB3", 512)
        pos = page.index(name, start)
        assert page[pos-1] == 5 and int.from_bytes(page[pos-9:pos-1], "big") == ids["raw"]
        raw = bytearray(body)
        for i, value in enumerate(ids["active"].to_bytes(8, "big")):
            raw[word(pos-9+i)] = value
        seal_xlog(body)(raw)
        missing = {"raw"}
        # Only the earlier observation can also be the post-rename image
        # of d/target. A separately recorded later change to d/plain
        # cannot retroactively break that earlier comparison.
        if "replace" in needs and mark["observed"] == swap["changed"]:
            assert mark["kind"] == "removed_while_linked"
            missing.add("replace")
            shared += 1
        change(at, body, raw, missing)
    r, got = trial(exe, root, doc, "--include-live")
    assert check_report(r, got, ids, PAYLOADS, padded=True) == full
    print("XF07e conflicts", ids["raw"], 8, 2, len(got), flush=True)
    return shared


def run(exe, root, mode, previous, tools):
    create(root, mode)
    doc = spec(root, None)
    ids = references(root)
    padded = "block" in mode
    if previous:
        r, got = trial(previous, root, doc, "--include-live")
        keys = set(PAYLOADS)-{"raw"}
        if mode in ("xaliasheld4k","xaliasblockheld4k") and len(got)==5:
            keys.add("raw")
        check_report(r, got, ids, keys, padded=padded)
        print("XF07e prior", mode, len(got), sum(map(len,got)), flush=True)
    r, got = trial(exe, root, doc, "--include-live")
    full = check_report(r, got, ids, PAYLOADS, padded=padded)
    notes = [v for v in full["raw"]["evidence"] if v["check"]=="XFS linked versions"]
    note, = notes
    assert note["result"]=="corroborated" and "cleared at" in note["reason"]
    assert "separate directory entries" in note["reason"]
    if "again" in mode:
        assert "empty unlinked fork again" in note["reason"] and "empty inode" in note["reason"]
        print("XF07e repeated", mode, len(got), flush=True)
    if "empty" in mode or mode=="xaliasallocated":
        reason = note["reason"]
        assert "empty inode" in reason
        changed = "then full allocation" in reason
        assert changed or "allocation time unknown" in reason
        if mode=="xaliasallocated":
            assert changed
        print("XF07e initial", mode, int(changed), flush=True)
    print("XF07e held", mode, len(got), sum(map(len,got)), len(notes), flush=True)
    if tools:
        compare(root, tools, mode, "XF07e")
    if mode == "xaliasblockheld":
        scope(exe, root, doc, ids, padded=True, tag="XF07e")
        saved(exe, root, doc, ids, padded=True, tag="XF07e")
    if mode in ("xaliasblockheld1k", "xaliasblockheld"):
        conflicts(exe, root, doc, ids, full, 1024 if mode.endswith("1k") else 4096)


if __name__=="__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    parser.add_argument("--tools", type=Path)
    args = parser.parse_args()
    for family in ("xaliasblockheld", "xaliasheld"):
        for sector in ("1k", "", "4k"):
            with retained_case(family+sector) as tmp:
                run(args.exe.resolve(strict=True), Path(tmp), family+sector, args.previous, args.tools)
    for mode in ("xaliasempty","xaliasblockempty1k","xaliasblockempty4k","xaliasallocated","xaliasagain","xaliasblockagain4k"):
        with retained_case(mode) as tmp:
            run(args.exe.resolve(strict=True), Path(tmp), mode, args.previous, args.tools)

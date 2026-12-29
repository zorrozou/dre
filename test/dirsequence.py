"""ET08k. Compare consecutive directory removals with independent names and page addresses."""
import os
from pathlib import Path
import sys

from directory import exercise, identity, legacy_names, make
from directoryhistory import HISTORY, fix_record, records
from extmeta import crc, inode, inode_seed, put16, put32, seed, u16, u32
from historical import fix_log_tag, physical_pages


def releases(report):
    return {bytes.fromhex(e["name_hex"]): e for e in report["entries"] if e.get("release")}


def check(exe, size, kind, expected, previous=None, legacy=None):
    raw, truth = make(size, kind)
    targets = {v for v in truth if v[2].startswith(b"entry")}
    assert len(targets) == 3
    wanted = {v for v in targets if int(v[2][-1:]) in expected}
    local, _ = exercise(exe, raw)
    assert not identity(local) & targets
    report, (stats, tree) = exercise(exe, raw, HISTORY, browse=True, retry=True, history_version=2)
    got = releases(report)
    assert len(got) == len(wanted) and identity(report) == identity(local) | wanted, (size, kind, got, report.get("issues"))
    assert report["status"] == ("completed" if len(wanted) == 3 else "partial")
    assert stats["generated"] == 3-len(wanted)
    if kind in ("window", "sequence-gap"):
        reason = "version limit" if kind == "window" else "nonconsecutive parent versions"
        assert any(reason in finding["reason"] for finding in report["issues"])
    paths = {v["display_path"] for v in tree}
    for _, _, name in targets:
        assert ("box/"+name.decode() in paths) == (name in got)
    assert not any("/start" in name for name in paths)
    closed, _ = exercise(exe, raw, HISTORY, live=False)
    assert all(v["target"] == "deleted" for v in closed["entries"])
    assert identity(closed) == wanted
    pages = report["pages"]
    offsets = physical_pages(raw)
    block_map, _ = records(raw, size)
    versions = set()
    ends = set()
    step = u16(raw, 1024+88)
    for name, item in got.items():
        source = pages[item["page"]]
        j = source["journal"]
        home = pages[j["home_page"]]
        number = int(item["object"])
        assert item["kind"] == "directory" and item["target"] == "deleted" and item["evidence"] == "journal"
        assert (str(number), home["owner"], name) in wanted
        live, dead = j["sequence"], j["release_sequence"]
        assert dead == (live+1) % (1 << 32)
        block = home["offset"]//size
        assert block_map[live, block][2] == offsets[j["log_block"]]*size == source["offset"]
        assert block_map[dead, block][2] == j["after_offset"]
        versions.add(source["offset"])
        ends.add(j["after_offset"])
        row = item["offset"]
        assert u32(raw, row) == number and raw[row+7] == 2
        assert raw[row+8:row+8+raw[row+6]] == name
        old = item["release"]["before_record"]
        new = item["release"]["after_record"]
        current = inode(raw, number)
        table, off = divmod(current, size)
        assert block_map[live, table][2]+off == old
        assert block_map[dead, table][2]+off == new
        assert raw[current:current+step] == raw[new:new+step]
        assert u16(raw, old+26) >= 2 and u16(raw, new+26) == 0
        assert u32(raw, old+20) == 0 and u32(raw, new+20) != 0
        child = pages[item["release"]["root_page"]]
        assert child["parent"] == home["owner"] and child["owner"] == str(number)
        assert u32(raw, old+60)*size == child["offset"] and child["state"] == "released"
    assert len(versions & ends) == (2 if kind == "tandem" else 0)
    if size == 4096 and kind == "tandem":
        striped, _ = exercise(exe, raw, HISTORY, members=True, retry=True)
        assert striped == report
    if previous:
        old, _ = exercise(previous, raw, HISTORY, history_version=1)
        baseline = targets & identity(old)
        assert baseline <= wanted and len(baseline) == int(kind in ("sequence", "tandem", "sequence-gap"))
        print("ET08k v1", size, kind, len(baseline), len(wanted)-len(baseline), flush=True)
    if legacy:
        found = legacy_names(legacy, raw)
        assert found and not found & targets and found <= identity(local), (kind, found)
        print("ET08k oracle", size, kind, len(found & targets), flush=True)
    print("ET08k case", size, kind, len(got), stats["generated"], len(versions & ends), flush=True)
    return raw, local, report


def faults(exe, raw, local, report):
    # Each intermediate version is kept inside a valid JBD2 transaction,
    # except for the two explicit missing / damaged log controls.
    mapping, commits = records(raw)
    size = 4096
    assert report["block_size"] == size
    items = releases(report)
    pages = report["pages"]
    first = items[b"entry0"]
    middle = items[b"entry1"]
    start = pages[first["page"]]["journal"]
    link = pages[middle["page"]]["journal"]
    root = pages[start["home_page"]]
    parent = int(root["owner"])
    block = root["offset"]//size
    child = int(first["object"])
    alive, release = link["sequence"], link["release_sequence"]
    assert start["release_sequence"] < alive
    observed = set()

    def expect(label, buf, ids, *args):
        r, _ = exercise(exe, buf, HISTORY, *args)
        added = {x for x in identity(report)-identity(local) if int(x[2][-1:]) in ids}
        assert identity(r) == identity(local) | added, (label, identity(r)-identity(local), r.get("issues"))
        assert r["status"] == "partial" and r.get("issues")
        assert len(releases(r)) == len(added)
        assert label not in observed
        observed.add(label)

    desc, tag, at = mapping[alive, block]
    expect("gap", raw, set(), "--gap", f"{at+8}:1")
    buf = bytearray(raw)
    buf[commits[alive]+16] ^= 1
    expect("commit", buf, set())
    for kind in ("checksum", "dotdot", "name", "row", "number", "reused-slot"):
        buf = bytearray(raw)
        entry = middle["offset"]
        if kind == "checksum":
            buf[at+size-1] ^= 1
        elif kind == "dotdot":
            put32(buf, at+12, child)
        elif kind == "name":
            buf[entry+8] = ord("/")
        elif kind == "row":
            buf[entry+4:entry+6] = bytes(2)
        elif kind == "number":
            put32(buf, at+24, int(middle["object"]))
        else:
            # The slot for the first deleted directory occurs again
            # before the last removal, though absent in the home page.
            put32(buf, at+24, child)
        if kind != "checksum":
            put32(buf, at+size-4, crc(buf[at:at+size-12], inode_seed(raw, parent)))
        fix_log_tag(buf, desc, tag, at)
        expect(kind, buf, {1, 2} if kind == "reused-slot" else {2})

    for name, number, change, ids in (
            ("parent-birth", parent, 144, {2}), ("parent-address", parent, 60, {2}),
            ("child-birth", child, 144, {1, 2}), ("child-tombstone", child, 20, {1, 2})):
        buf = bytearray(raw)
        table, offset = divmod(inode(raw, number), size)
        desc, tag, page = mapping[alive, table]
        buf[page+offset+change] ^= 1
        fix_record(buf, number, page+offset)
        fix_log_tag(buf, desc, tag, page)
        expect(name, buf, ids)

    # Evidence of intermediate reuse even when both endpoint slots
    # still match. Recompute both group checksums and both log tags.
    buf = bytearray(raw)
    per = u32(raw, 1024+40)
    assert child <= per and u16(raw, 1024+254) == 64
    imap = u32(raw, size+4)
    desc, tag, page = mapping[release, imap]
    off = page+(child-1)//8
    mask = 1 << ((child-1) % 8)
    assert not buf[off] & mask
    buf[off] |= mask
    value = crc(buf[page:page+per//8], seed(buf))
    fix_log_tag(buf, desc, tag, page)
    desc, tag, page = mapping[release, 1]
    put16(buf, page+26, value & 65535)
    put16(buf, page+58, value >> 16)
    put16(buf, page+30, 0)
    put16(buf, page+30, crc(buf[page:page+64], crc(bytes(4), seed(buf))) & 65535)
    fix_log_tag(buf, desc, tag, page)
    expect("transient-allocation", buf, {1, 2})
    print("ET08k faults", len(observed), flush=True)


if __name__ == "__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB") == "1" and os.getenv("DRE_PRIVATE_MOUNT") == "1" and os.getuid() != 0
    exe = Path(sys.argv[1]).resolve()
    previous = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    legacy = Path(sys.argv[3]).resolve() if len(sys.argv) > 3 else None
    for size in (1024, 2048, 4096):
        for kind, expected in (("tandem", {0, 1, 2}), ("later", {0, 1, 2}), ("rename-again", {1, 2}),
                               ("sequence-gap", {2}), ("sequence", {0, 1, 2})):
            image, base, result = check(exe, size, kind, expected, previous, legacy)
    faults(exe, image, base, result)
    check(exe, 4096, "window", {1, 2}, previous, legacy)

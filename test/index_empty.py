"""ET08r. Empty journal commits around a real indexed ext4 removal."""
from pathlib import Path
import struct
import sys

from directory import exercise, identity, make
from directoryhistory import HISTORY, records
from dirintervals import upgrade
from dirsequence import releases
from extmeta import crc
from historical import physical_pages
from journalring import be, put
from xfsdevices import require_lab

MAGIC = 0xc03b3998
MASK = (1 << 32)-1


def rebuild(raw, size, gaps, *, start=2, rotate=False, stub=False):
    # These small lab journals are still in their first pass. Keep the
    # actual data pages and revocations. Rebuild descriptor, tag, commit
    # and superblock checksums independently at each requested sequence.
    slots = physical_pages(raw)

    def read(i):
        return raw[slots[i]*size:(slots[i]+1)*size]

    sb = bytearray(read(0))
    seed = crc(sb[48:64])
    assert be(sb, 20) == 1 and be(sb, 28) == 0 and be(sb, 16) == len(slots)
    writes, commits = records(raw, size)
    active = sorted({tx for tx, _ in writes})
    assert len(active) == 3 and all(seq in commits for seq in active)
    blocks = []
    empties = []
    ids = []
    seq = start

    def seal(block, at):
        put(block, at, 0)
        put(block, at, crc(block, seed))
        return block

    for source, count in zip(active, gaps, strict=True):
        ids.append(seq)
        last = slots.index(commits[source]//size)
        # The descriptor can start more than one page before the commit.
        # Scan the original header locations, including any leading revoke.
        first = min(i for i in range(1, last) if be(read(i), 0) == MAGIC and be(read(i), 8) == source)
        for i in range(first, last+1):
            page = bytearray(read(i))
            if be(page, 0) != MAGIC:
                blocks.append(page)
                continue
            role = be(page, 4)
            assert be(page, 8) == source and role in (1, 2, 5)
            put(page, 8, seq)
            if role == 1:
                key = crc(page[8:12], seed)
                at, payload = 12, i+1
                while True:
                    flags = be(page, at+4)
                    assert not flags & 1 and payload < last
                    put(page, at+12, crc(read(payload), key))
                    payload += 1
                    if flags & 8:
                        break
                    at += 16 if flags & 2 else 32
            blocks.append(seal(page, 16 if role == 2 else size-4))
        seq = (seq+1) & MASK
        for _ in range(count):
            if stub:
                revoke = bytearray(size)
                struct.pack_into(">IIII", revoke, 0, MAGIC, 5, seq, 16)
                blocks.append(seal(revoke, size-4))
            empty = bytearray(size)
            struct.pack_into(">III", empty, 0, MAGIC, 2, seq)
            empties.append(len(blocks))
            blocks.append(seal(empty, 16))
            seq = (seq+1) & MASK

    assert len(blocks)+3 < len(slots)
    origin = len(slots)-empties[0]-1 if rotate else 1

    def location(i):
        return 1+(origin+i-1) % (len(slots)-1)

    put(sb, 24, (seq+1) & MASK)
    put(sb, 88, location(len(blocks)))
    put(sb, 252, 0)
    put(sb, 252, crc(sb[:1024]))
    edited = bytearray(raw)
    for i in range(1, be(read(0), 88)):
        a = slots[i]*size
        edited[a:a+size] = bytes(size)
    for i, page in enumerate(blocks):
        at = slots[location(i)]*size
        edited[at:at+size] = page
    at = slots[0]*size
    edited[at:at+size] = sb
    return bytes(edited), ids, [slots[location(i)]*size for i in empties]


def check(exe, previous, size):
    raw, truth = make(size, "parent-index")
    known = truth | {("11", "2", b"lost+found")}
    missing = {name for _, _, name in truth if name.startswith(b"removed-")}
    plain, _ = exercise(exe, raw)
    assert len(known) == 248 and len(missing) == 3 and len(identity(plain)) == 245
    refused = 0

    def deny(data, *extra):
        nonlocal refused
        report, _ = exercise(exe, data, HISTORY, *extra)
        assert report["status"] == "partial" and report.get("issues")
        assert not releases(report) and identity(report) == identity(plain)
        refused += 1

    passed = 0
    for gaps in ((1, 0, 0), (0, 1, 0), (0, 0, 1), (4, 8, 4), (16, 0, 0), (0, 16, 0), (0, 0, 16)):
        wrap = gaps == (4, 8, 4)
        data, ids, empties = rebuild(raw, size, gaps, start=MASK-2 if wrap else 2, rotate=wrap)
        report, _ = exercise(exe, data, HISTORY, history_version=6, retry=True)
        assert report["status"] == "completed", (size, gaps, report.get("issues"))
        assert identity(report) == known and releases(report).keys() == missing
        for item in releases(report).values():
            page = report["pages"][item["page"]]
            j = page["journal"]
            root = j["index"]
            assert [root["root_sequence"], j["sequence"], j["release_sequence"]] == ids
            assert (root.get("empty_before", 0), j.get("verified_between", 0), root.get("empty_tail", 0)) == gaps
        if gaps == (1, 0, 0) and previous:
            prior, _ = exercise(previous, data, HISTORY, history_version=4)
            assert prior["status"] == "partial" and identity(prior) == identity(plain)
        if wrap:
            striped, _ = exercise(exe, data, HISTORY, members=True, retry=True)
            assert striped == report
        if sum(gaps) == 1:
            pos, = empties
            deny(data, "--gap", f"{pos+16}:1")
            damaged = bytearray(data)
            damaged[pos+16] ^= 1
            deny(damaged)
            damaged[pos:pos+size] = bytes(size)
            deny(damaged)
            # A zero-entry revoke is still a non-empty transaction.
            marked, _, _ = rebuild(raw, size, gaps, stub=True)
            deny(marked)
        passed += 1
    for over in ((17, 0, 0), (0, 17, 0), (0, 0, 17), (6, 5, 6)):
        data, _, _ = rebuild(raw, size, over)
        deny(data)
    assert passed == 7 and refused == 16
    print("ET08r commits", size, passed, passed*len(missing), len(known), refused, flush=True)
    return raw


if __name__ == "__main__":
    require_lab()
    current = Path(sys.argv[1]).resolve()
    old = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    for block_size in (1024, 2048, 4096):
        image = check(current, old, block_size)
    if old:
        upgrade(old, current, image, prior_version=4)

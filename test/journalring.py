"""Controlled changes to a real clean journal. Only detached in-memory copies."""
from pathlib import Path
import os
import struct
import sys

from ext4 import check
from extmeta import crc
from historical import BLOCK, JOURNAL, make, original, physical_pages


def be(data, at):
    return struct.unpack_from(">I", data, at)[0]


def put(data, at, n):
    struct.pack_into(">I", data, at, n)


def main(exe):
    image, _, size = make("small")
    target = original("small")
    assert len(target) == size
    slots = physical_pages(image)
    pages = [image[n*BLOCK:(n+1)*BLOCK] for n in slots]
    first, sequence, head = (be(pages[0], p) for p in (20, 24, 88))
    assert first == 1 and head < len(slots)-10
    last = be(pages[head-1], 8)
    assert be(pages[head-1], 4) == 2 and last < sequence
    start = min(j for j, b in enumerate(pages[:head]) if be(b, 0) == 0xc03b3998 and be(b, 8) == last)
    assert start > 3 and be(pages[start-1], 4) == 2
    seed = crc(pages[0][48:64])

    def rebuilt(values, anchor, seq=sequence):
        page = bytearray(values[0])
        put(page, 88, anchor)
        put(page, 24, seq)
        put(page, 252, 0)
        put(page, 252, crc(page[:1024]))
        buf = bytearray(image)
        for n, b in zip(slots, [page, *values[1:]], strict=True):
            buf[n*BLOCK:(n+1)*BLOCK] = b
        return bytes(buf)

    def good(data, anchor):
        results = check(exe, data, [target], *JOURNAL)
        assert any(f"recorded head {anchor}" in e["reason"] for e in results[0]["evidence"])

    good(image, head)
    # Rotate the entire journal, including every original descriptor,
    # payload, revocation and commit. Split the newest transaction.
    split = start+1
    rotated = [pages[0], *pages[split:], *pages[1:split]]
    assert rotated[-1] == pages[start] and rotated[1] == pages[start+1]
    good(rebuilt(rotated, head-split+1), head-split+1)
    # Add an independent commit with no data. The preceding transaction,
    # the commit checksum, and the first unused slot must all agree.
    into = list(pages)
    empty = bytearray(BLOCK)
    struct.pack_into(">III", empty, 0, 0xc03b3998, 2, last+1)
    put(empty, 16, crc(empty, seed))
    into[head] = empty
    good(rebuilt(into, head+1, sequence+1), head+1)
    # Keep valid checksums, changing only relative placement.
    detached = list(pages)
    detached[start:head+1] = [bytes(BLOCK), *pages[start:head]]
    lost = list(pages)
    lost[start:head] = [bytes(BLOCK)]*(head-start)
    orphan = list(pages)
    orphan[start:head-1] = [bytes(BLOCK)]*(head-start-1)
    for data in [rebuilt(detached, head+1), rebuilt(lost, head), rebuilt(orphan, head),
                 rebuilt(pages, head+1), rebuilt(pages, 0, last+8)]:
        check(exe, data, [], *JOURNAL, partial=True)
    print("ET04 ring", size, "bytes, clean, rotated and bounded empty commit passed,",
          "five detached or unconfirmed chains withheld")


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("requires isolated kernel lab")
    main(Path(sys.argv[1]).resolve())

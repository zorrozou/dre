"""Independent physical allocation truth before and after reuse."""
from pathlib import Path
import os
import struct
import sys

from allocation import inspect
from ext4 import kernel_image
from reuse import blocks


def spans(item):
    off, n = item["offset"], item["length"]
    assert off % 4096 == n % 4096 == 0
    return set(range(off, off+n, 4096))


def check(exe, fs, raw, truth):
    older = set(blocks(truth["original"]).values())
    later = set(blocks(truth["successor"]).values())
    assert 0 < len(older & later) < len(older)
    start = min(older | later)
    length = max(older | later)+4096-start

    def ask(img, *args):
        return inspect(exe, img, fs, start, length, "--allocation-history", *args)

    a = ask(raw)
    assert a["history"] and a["status"] == "completed", a
    free = set()
    for row in a["segments"]:
        if row["allocation"] == "free":
            free.update(spans(row))
    assert (older | later) <= free
    # Derive the non-monotone release/claim/release sequence directly from
    # physical addresses. Ignore independent inode claims when checking maps.
    markers = ("JBD2 transaction", "XFS AG")
    events = sorted([item for item in a["evidence"] if item["kind"] in ("release", "claim")
                    and item["source"].startswith(markers)], key=lambda x: x["at"]["order"])
    assert events and len({e["at"]["timeline"] for e in events}) == 1
    steps = [(e["kind"], e["at"]["order"], spans(e)) for e in events]
    for pos in older:
        series = [(k, order) for k, order, addrs in steps if pos in addrs]
        assert series, pos
        tail = ["release", "claim", "release"] if pos in later else ["release"]
        assert [k for k, _ in series][-len(tail):] == tail, series
        assert all(i[1] < j[1] for i, j in zip(series, series[1:]))
    target = min(older & later)
    change = next(e for e in events if e["kind"] == "claim" and target in spans(e))
    if fs == "xfs":
        inode = [e for e in a["evidence"] if e.get("owner") and e["kind"] == "claim"
                 and e["at"] == change["at"]]
        assert inode and set().union(*map(spans, inode)) & older == older & later
    tiny = inspect(exe, raw, fs, target+19, 73, "--allocation-history")
    assert tiny["free_bytes"] == 73 and all(e["length"] == 73 for e in tiny["evidence"])
    assert any(e["kind"] == "claim" and e["at"] == change["at"] for e in tiny["evidence"])
    # Break only the intervening committed update, leaving the current map
    # unchanged. Neither an older release nor inferred claims may cross it.
    if fs == "ext4":
        sequence = int(change["source"].split()[2])
        needle = struct.pack(">III", 0xc03b3998, 2, sequence)
        assert raw.count(needle) == 1
        off = raw.index(needle) + 16
    else:
        sector = change["at"]["order"] & 0xffffffff
        address = int.from_bytes(raw[48:56], "big")
        ag_size = int.from_bytes(raw[84:88], "big")
        shift = raw[124]
        fsblock = (address >> shift)*ag_size + (address & ((1 << shift)-1))
        off = fsblock*4096 + sector*512
        assert raw[off:off+4] == bytes.fromhex("feedbabe")
        off += 32
    bad = bytearray(raw)
    bad[off] ^= 1
    broken = ask(bad)
    assert broken["status"] == "partial" and a["free_bytes"] == broken["free_bytes"], broken
    assert any(e["kind"] == "history_unknown" for e in broken["evidence"])
    assert not any(e["kind"] == "claim" and target in spans(e) for e in broken["evidence"])
    gap = ask(raw, "--gap", f"{off}:1")
    assert gap["free_bytes"] == a["free_bytes"] and gap["status"] == "partial"
    assert all(e["kind"] not in ("claim", "release", "write") for e in gap["evidence"])
    print("IX02", fs, len(older), "old blocks,", len(older & later),
          "reused then free, FIEMAP, slice, damaged transaction and gap passed", flush=True)


def main(exe):
    if not __debug__ or os.environ.get("DRE_REMOTE_LAB") != "1" or os.environ.get("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("Use isolated remote lab")
    for fs in ["ext4", "xfs"]:
        truth = {}
        raw = kernel_image(fs+"-reuse", truth)
        check(exe, fs, raw, truth)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())

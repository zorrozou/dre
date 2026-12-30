"""XF07s. A final AGI transition can corroborate a cleared regular file."""
from pathlib import Path
import re
import sys

from xfsaliases import PAYLOADS, references
from xfsblockaliases import operations, record
from xfsdevices import create, require_lab, retained_case, seal_xlog, spec, trial, write_at
from xfsdirnode import objects, unchanged
from xfsrefcount import read_at, reseal


def verified(exe, root, grow):
    ids, doc = references(root), spec(root, None)
    report, data = trial(exe, root, doc, "--include-live")
    got = objects(report, data, ids, PAYLOADS, grown=grow)
    notes = [n["reason"] for n in got["raw"]["file"]["evidence"]
             if n["check"] == "XFS linked versions" and n["result"] == "corroborated"]
    note, = notes
    match = re.search(r"AG (\d+) unlinked bucket (\d+) empty at ([0-9a-f]{16}), inode (\d+) at ([0-9a-f]{16}), empty again at ([0-9a-f]{16})", note)
    assert match and "directory names not used" in note, note
    ag, bucket, first, rel, at, end = match.groups()
    assert int(ag) == 0 and int(rel) == ids["raw"] and int(bucket) == ids["raw"]%64
    stamps = tuple(int(v, 16) for v in (first, at, end))
    assert stamps[0] < stamps[1] < stamps[2]
    assert len(got) == 5 and sum(map(len, data)) == 38929
    return got, stamps


def conflicts(exe, root, grow, got, times):
    image, ids, doc = root/"image", references(root), spec(root, None)
    sb = read_at(image, 0, 512)
    block = int.from_bytes(sb[4:8], "big")
    sector = int.from_bytes(sb[102:104], "big")
    bucket = 40 + 4*(ids["raw"]%64)
    # Use the undamaged record to determine whether another retirement
    # depends on the same AGI history. Do not derive this set from a run
    # after mutation. In these five-file fixtures only the old destination
    # can also require a corroborated AGI transition.
    dependent = {k for k,c in got.items() if any(n["check"]=="XFS linked versions" and
                 "unlinked bucket" in n["reason"] for n in c["file"]["evidence"])}
    assert dependent in ({"raw"}, {"raw","replace"})
    keep = {k:v for k,v in got.items() if k not in dependent}
    tested = 0

    def reject(where, old, new):
        nonlocal tested
        assert old != new
        try:
            write_at(image, where, new)
            r, b = trial(exe, root, doc, "--include-live")
            seen = objects(r, b, ids, keep, grown=grow)
            assert len(r["candidates"]) == len(keep)
            unchanged(keep, seen)
            tested += 1
        finally:
            write_at(image, where, old)

    # Address only declared buffer operations, never a signature in padding.
    for j, stamp in enumerate(times):
        off, raw, buf, word = record(image, stamp, block=block)
        seq = operations(buf)
        i, = [i for i, (a, b) in enumerate(seq)
              if buf[a:a+4] == b"XAGI" and b-a >= bucket+4 and int.from_bytes(buf[a+8:a+12], "big")==0]
        assert i > 0
        desc, stop = seq[i-1]
        pos, _ = seq[i]
        assert stop-desc >= 24 and buf[desc:desc+6] == bytes.fromhex("3c1202000038")
        assert int.from_bytes(buf[desc+8:desc+16], "little")*512 == 2*sector
        want = ids["raw"] if j == 1 else 0xffffffff
        assert int.from_bytes(buf[pos+bucket:pos+bucket+4], "big") == want
        seal = seal_xlog(raw)
        for changed in (desc+5, pos+3, pos+11, pos+31, pos+bucket+3):
            bad = bytearray(raw)
            bad[word(changed)] ^= 1
            seal(bad)
            reject(off, raw, bad)

    # Change only the live AGI stamp or list head. Retain a valid CRC.
    agi = read_at(image, 2*sector, sector)
    assert int.from_bytes(agi[320:328], "big") == times[-1]
    for pos in (327, bucket+3):
        bad = bytearray(agi)
        bad[pos] ^= 1
        reseal(bad, 312)
        reject(2*sector, agi, bad)
    assert tested == 17 and verified(exe, root, grow) == (got, times)
    print("bucket survivors", tested*len(keep), flush=True)
    print("XF07s conflicts", tested, flush=True)


def exercise(exe, root, mode):
    create(root, mode)
    grow = "grow" in mode
    got, times = verified(exe, root, grow)
    if mode == "xaliasnodeheld":
        conflicts(exe, root, grow, got, times)
        ids, doc = references(root), spec(root, None)
        r, b = trial(exe, root, doc, "--include-live", "--directory", "d", "--object", str(ids["raw"]))
        assert not b and not r.get("receipts")
        assert all(c["disposition"] == "withheld" for c in r.get("candidates") or [])
    print("XF07s confirmed", mode, len(got), sum(c["readable"] for c in got.values()), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    for family in ("xaliasnodeheld", "xaliasgrownodeheld"):
        for suffix in ("", "1k", "4k"):
            mode = family + suffix
            with retained_case(mode) as root:
                exercise(exe, root, mode)

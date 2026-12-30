"""NT05j. Compare the public allocation view to an independently read $Bitmap."""
from pathlib import Path
import os
import sys

from tempfile import TemporaryDirectory

from allocation import as_blocks, checked, inspect
from ntlist import raw_attrs
from nttable import physical
from storage import storage_job, striped
from ext4 import kernel_image
from ntboot import new, num
from ntvolume_bitmap import byte_at, corroborate, volume
from retained import events, missing
from xfsdevices import require_lab


def ask(exe, raw, start, length, gap=None, history=False):
    args = ("--allocation-history",) if history else ()
    if gap is not None:
        args += ("--gap", f"{gap}:1")
    return inspect(exe, raw, "ntfs", start, length, *args)


def mandatory(source, m, external):
    # The boot stream and declared mirror account for all critical
    # boundaries in these images. Include the remaining known members,
    # derived from their original allocation and the fixture's moves.
    c = m["c"]
    spans = [(lcn, n) for _, lcn, n in m["segments"]+m["vmap"]]
    for idx in (0, 1, 2, 7):
        want = 176 if idx == 0 else 128
        attr, = [a for _, a in raw_attrs(source, idx)[2] if num(a, 0, 4) == want]
        spans.append(physical(attr))
    if external:
        spans.append((m["vlist"]//c, 1))
    if "start" in m:
        spans.append((m["start"]//c, 1))
    return {k//8 for first, units in spans for k in range(first, first+units)}


def checked_map(exe, source, n, external, prior):
    raw, m = volume(source, n, external=external)
    corroborate(raw, m)
    c = m["c"]
    count = num(raw, 40)*num(raw, 11, 2)//c
    expected = ["used" if m["bits"][i//8] & (1 << (i%8)) else "free" for i in range(count)]
    required = mandatory(source, m, external)
    whole = ask(exe, raw, 0, count*c)
    assert as_blocks(whole, c) == expected
    assert whole["evidence"]
    assert all("linked volume bitmap" in e["source"] for e in whole["evidence"])
    if prior:
        old = ask(prior, raw, 0, count*c)
        assert old["unknown_bytes"] == count*c
        print("NT05j-before", count, old["unknown_bytes"], flush=True)
    # First, last and boundary bytes of each physical piece. An
    # unavailable bit describing system space can invalidate this volume.
    invalidated = 0
    localized = 0
    unknown = 0
    for start, lcn, length in m["vmap"]:
        for at in sorted({start*c, min((start+length)*c-1, (count-1)//8)}):
            pos = lcn*c+at-start*c
            assert byte_at(m, at*8) == pos
            a = ask(exe, raw, 0, count*c, pos)
            if at in required:
                assert a["unknown_bytes"] == count*c
                invalidated += 1
            else:
                lo, hi = 8*at, min(count, 8*at+8)
                assert a["unknown_bytes"] == (hi-lo)*c
                assert as_blocks(a, c) == expected[:lo]+["unknown"]*(hi-lo)+expected[hi:]
                localized += 1
                unknown += hi-lo
    crucial = (m["vol"], m["vparts"][-1], m["vlist"]+m["vlen"]-1,
               byte_at(m, m["vmap"][-1][1]))
    for off in crucial:
        a = ask(exe, raw, 17, count*c-30, off)
        assert a["unknown_bytes"] == count*c-30
        assert a["occupied_bytes"] == a["free_bytes"] == 0
    print("NT05j bits", num(raw, 11, 2), c, n, int(external), count,
          expected.count("used"), invalidated, localized, unknown, len(crucial), flush=True)


def historic(exe):
    body = b"DRE-kernel-data\n"*8192+b"EndOfRecord"
    source = kernel_image("ntfs")
    start = source.index(body)
    for n in (1, 2):
        for k in (-1, 0, 16, 32):
            where = None if k < 0 else start+k*4096
            raw, m = volume(source, n, external=True, reuse=where)
            a = ask(exe, raw, start, len(body), history=True)
            assert events(a) == [(start, len(body))]
            assert all(p["unordered"] for p in a["segments"])
            expected = [(0, len(body), "free")]
            if k >= 0:
                lo, hi = k*4096, min(len(body), (k+1)*4096)
                expected = [(at, stop-at, kind) for at, stop, kind in
                            ((0, lo, "free"), (lo, hi, "used"), (hi, len(body), "free")) if stop > at]
            assert [(p["offset"]-start, p["length"], p["allocation"])
                    for p in a["segments"]] == expected
            assert a["unknown_bytes"] == a["conflict_bytes"] == 0
            assert a["occupied_bytes"] == sum(span for _, span, kind in expected if kind == "used")
            # The same logical question should give the same answer on
            # a striped input. The assembly is a fresh, read-only graph.
            with TemporaryDirectory() as td:
                root = Path(td)
                spec = striped(root, raw, 4096, 2)
                report, outputs = storage_job(exe, root, spec, ["--driver", "ntfs",
                    "--inspect-allocation", f"{start}:{len(body)}", "--allocation-history",
                    "--max-read", 256 << 20])
                assert not outputs
                b = checked(report, "ntfs", start, len(body))
                assert b["segments"] == a["segments"] and b["evidence"] == a["evidence"]
            print("NT05j history", n, k, a["free_bytes"], a["occupied_bytes"], flush=True)
            absent = ask(exe, raw, start, len(body), m["vparts"][0], True)
            assert missing(absent) and not events(absent) and absent["unknown_bytes"] == len(body)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    for s, c in ((512, 512), (512, 1024), (512, 4096), (4096, 4096), (512, 8192),
                 (512, 32768), (512, 65536), (4096, 65536)):
        source, _ = new(s, c)
        for n in ((1, 2) if c <= 8192 else (1,)):
            for external in (False, True):
                checked_map(exe, source, n, external, prior)
    if os.getenv("DRE_PRIVATE_MOUNT") == "1":
        historic(exe)

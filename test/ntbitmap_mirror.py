"""NT05k. Require a confirmed large-cluster mirror before reading a lost bitmap record."""
from hashlib import sha256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from indexed import deny
from ntboot import erased, new, num, replay
from ntfs import layout
from ntlist import raw_attrs
from nttable import independent, physical, versions
from ntvolume_bitmap import corroborate, volume
from restart import snapshot
from selectfiles import Job
from xfsdevices import require_lab

MIRROR = ("--method", "bitmap-mirror")
TAIL = ("--method", "backup-boot")
LIVE = ("--include-live",)


def position(raw):
    boot = raw[:512]
    if boot[3:11] != b"NTFS    ":
        boot, = [raw[-n:] for n in (512, 4096) if raw[-n+3:-n+11] == b"NTFS    "]
    start, c, r = layout(boot)
    return start+6*r, num(boot, 56)*c+6*r, r


def evidence(result, raw, tail, unavailable):
    _, other, r = position(raw)
    expected = sha256(raw[other:other+r]).hexdigest()
    prefix = f"record 6 from NTFS mirror at {other}, {r} bytes, SHA256 {expected}, "
    text = f"unavailable primary bytes {unavailable}, all surviving bytes agree" if unavailable else "blank primary record"
    source, = result["filesystems"]
    assert result["summary"]["status"] == source["status"] == "partial"
    item, = [i for i in source["issues"] if i["check"] == "NTFS bitmap mirror"]
    assert item["result"] == "incomplete" and item["reason"] == prefix+text
    for obj in result["candidates"]:
        rows = obj["evidence"]
        proof, = [e for e in rows if e["check"] == "NTFS bitmap mirror"]
        assert proof["result"] == "corroborated"
        assert proof["reason"].startswith(prefix+text+", NTFS 3.1") and "4 current pairs" in proof["reason"]
        assert any(e["check"] == "NTFS backup boot" for e in rows) == tail


def complete(job, values, args, raw, tail, missing):
    report, files = job.run(*args, "--save-index")
    assert sorted(files) == sorted(values)
    assert len(report["receipts"]) == len(files) == len(report["candidates"])
    for rec, data in zip(report["receipts"], files, strict=True):
        assert rec["verified"] and rec["sha256"] == sha256(data).hexdigest()
    evidence(report, raw, tail, missing)
    key = report["summary"]["index_id"]
    replay, others = job.run(*args, "--from-index", key)
    assert others == files and replay["summary"]["reused_index"] == key
    assert report["candidates"] == replay["candidates"] and report["receipts"] == replay["receipts"]
    assert (job.root/"source").read_bytes() == raw
    return key


def exercise(exe, previous):
    for sector, cluster in ((512, 8192), (512, 32768), (512, 65536), (4096, 65536)):
        source, values = new(sector, cluster)
        for kind in ("direct", "listed", "packed"):
            if kind == "packed" and cluster != 8192:
                continue
            raw = source
            if kind != "direct":
                raw, info = volume(source, 1 if kind == "listed" else 2, external=True)
                corroborate(raw, info)
            independent(raw, values)
            off, other, r = position(raw)
            assert raw[off:off+r] == raw[other:other+r]
            gap = ("--gap", f"{off+89}:1")
            for tail in (False, True):
                image = erased(raw) if tail else raw
                opts = TAIL if tail else ()
                args = (*LIVE, *MIRROR, *opts, *gap)
                with TemporaryDirectory() as td:
                    job = Job(exe, Path(td), "ntfs", image)
                    deny(job, *LIVE, *opts, *gap)
                    deny(job, *LIVE, *MIRROR, *opts)
                    assert not snapshot(job.out)
                    token = complete(job, values, args, image, tail, 1)
                    if cluster == 8192:
                        t = ("--from-index", token)
                        deny(job, *LIVE, *opts, *gap, *t)
                        deny(job, *LIVE, *MIRROR, *opts, "--gap", f"{off}:1", *t)
                        _, names = job.run(*args, *t, "--match-sha256", sha256(values[1]).hexdigest())
                        assert names == [values[1]]
                        _, nothing = job.run(*args, *t, "--directory", "elsewhere")
                        assert not nothing
                    assert (job.root/"source").read_bytes() == image
                if previous:
                    with TemporaryDirectory() as td:
                        old = Job(previous, Path(td), "ntfs", image)
                        deny(old, *LIVE, *opts, *gap)
                        old.plan(*args, fail=True)
                        assert not snapshot(old.out)
                        print("mirror previous", sector, cluster, kind, int(tail), 0, len(values), flush=True)
                print("NT05k match", sector, cluster, kind, int(tail), len(values), sum(map(len, values)), flush=True)

def gaps(exe):
    source, wanted = new(512, 8192)
    passed = 0
    for image in (source, volume(source, 2, external=True)[0]):
        off, _, r = position(image)
        for tail in (False, True):
            raw = erased(image) if tail else image
            opts = (*LIVE, *MIRROR, "--method", "directory-index", *(TAIL if tail else ()))
            samples = [(raw, ("--gap", f"{off}:{r}"), r),
                       (raw, ("--gap", f"{off+1}:137", "--gap", f"{off+r-3}:3"), 140),
                       (raw[:off]+bytes(r)+raw[off+r:], (), 0)]
            for x, missing, n in samples:
                with TemporaryDirectory() as td:
                    job = Job(exe, Path(td), "ntfs", x)
                    complete(job, wanted, (*opts, *missing), x, tail, n)
                    no_body, none = job.run(*opts, *missing, "--list-only")
                    assert not none and len(no_body["candidates"]) == 3
                    evidence(no_body, x, tail, n)
                    passed += 1
    print("NT05k blank-or-gap", passed, flush=True)


def mandatory(exe):
    raw, _ = new(512, 8192)
    off, alt, r = position(raw)
    start, c, _ = layout(raw)
    assert raw[off:off+r] == raw[alt:alt+r]
    _, _, table = raw_attrs(raw, 0)
    rb = physical(next(a for _, a in table if num(a, 0, 4) == 176))[0]*c
    _, _, fields = raw_attrs(raw, 6)
    first, data = next((pos, a) for pos, a in fields if num(a, 0, 4) == 128)
    vb = physical(data)[0]*c
    opts = (*MIRROR, *LIVE, "--allow-partial", "--gap", f"{off+89}:1")
    sites = [alt, alt+r-1, rb, vb+(vb//c)//8, vb+(num(raw, 56)//8),
             *(start+i*r for i in (0, 1, 2, 3, 5, 7)), *(num(raw, 56)*c+i*r for i in range(4))]
    assert len(set(sites)) == len(sites)
    with TemporaryDirectory() as td:
        job = Job(exe, Path(td), "ntfs", raw)
        for at in sites:
            deny(job, *opts, "--gap", f"{at}:1")
        for names in (("standard", "bitmap-mirror"), ("bitmap-mirror", "bitmap-mirror")):
            job.plan("--method", names[0], "--method", names[1], fail=True)
        assert not snapshot(job.out) and (job.root/"source").read_bytes() == raw

    count = 0
    def altered():
        for pos in (off, off+16, off+88, off+90, off+510, off+r-1):
            sample = bytearray(raw)
            sample[pos] ^= 1
            yield sample, opts
        # A conflicting mirror must also fail with an entirely erased
        # primary when the independent system evidence no longer fits.
        for pos in (alt, alt+22, alt+32, alt+44, alt+r-1, alt+first+12, alt+first+16,
                    alt+first+34, alt+first+40, alt+first+56, alt+raw[alt:alt+r].index("$Bitmap".encode("utf-16-le"))):
            sample = bytearray(raw)
            sample[off:off+r] = bytes(r)
            sample[pos] ^= 1
            yield sample, (*MIRROR, *LIVE)
        std, = [a for _, a in fields if num(a, 0, 4) == 16]
        sample = bytearray(raw)
        sample[off:off+r] = bytes(r)
        sample[alt+first+14:alt+first+16] = std[14:16]
        assert sample[alt+first+14:alt+first+16] != raw[alt+first+14:alt+first+16]
        yield sample, (*MIRROR, *LIVE)
        for pos, mask in ((rb, 1 << 6), (vb+(vb//c)//8, 1 << ((vb//c)%8)),
                          (vb+num(raw, 56)//8, 1 << (num(raw, 56)%8))):
            sample = bytearray(raw)
            assert raw[pos] & mask
            sample[pos] ^= mask
            yield sample, opts
        # A partially erased primary cannot be completed from the copy.
        sample = bytearray(raw)
        sample[off:off+r] = bytes(r)
        yield sample, opts

    for item, args in altered():
        with TemporaryDirectory() as td:
            job = Job(exe, Path(td), "ntfs", bytes(item))
            try:
                deny(job, *args)
            except Exception:
                print("unexpected mirror control", count, flush=True)
                raise
            assert not snapshot(job.out)
            count += 1
    assert count == 22
    for s, cluster in ((512, 4096), (4096, 4096)):
        small, _ = new(s, cluster)
        pos, _, _ = position(small)
        with TemporaryDirectory() as td:
            job = Job(exe, Path(td), "ntfs", small)
            deny(job, *MIRROR, *LIVE, "--gap", f"{pos}:1")
            assert not snapshot(job.out)
    print("NT05k controls", len(sites), count, 2, 2, flush=True)


def partial(exe, worker):
    original, wanted = new(512, 8192)
    raw, _ = volume(original, 2, external=True)
    off, _, r = position(raw)
    damaged = erased(raw[:off]+bytes(r)+raw[off+r:])
    options = (*LIVE, *MIRROR, *TAIL)
    data = wanted[-1]
    start = damaged.index(data)
    loss = ("--gap", f"{start+2049}:73")
    with TemporaryDirectory() as td:
        job = Job(exe, Path(td), "ntfs", damaged)
        base, intact = job.run(*options, *loss)
        assert sorted(intact) == sorted(wanted[:2])
        evidence(base, damaged, True, 0)
        pieces, outputs = job.run(*options, *loss, "--allow-partial")
        assert sorted(outputs) == sorted(intact+[data[:2049], data[2122:]])
        evidence(pieces, damaged, True, 0)
        obj, = [a for a in pieces["candidates"] if a["grade"] == "partial"]
        assert obj["readable"] == len(data)-73
        assert [(p["offset"], p["length"]) for p in obj["content"] if p["state"] == "missing"] == [(2049, 73)]
        assert all(rec["verified"] for rec in pieces["receipts"])
        _, none = job.run(*options, *loss, "--match-sha256", sha256(data).hexdigest(), "--allow-partial")
        assert not none and (job.root/"source").read_bytes() == damaged
    print("NT05k partial", len(data), 73, obj["readable"], len(outputs), flush=True)
    if worker:
        replay(exe, damaged, wanted, worker, options, "NT05k")


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    previous = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    mandatory(exe)
    gaps(exe)
    partial(exe, os.getenv("DRE_RESTART_TEST"))
    exercise(exe, previous)
    if previous:
        versions(exe, previous, old="15", tag="NT05k-upgrade")

"""Closed UDF images. Reference bytes are generated before any DRE operation."""
from pathlib import Path
import binascii
import hashlib
import os
from random import Random
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from btrfsset import index
from ext4 import tool
from restart import verify_indexed_files
from selectfiles import Job
from storage import storage_job, striped


def generate(block, rev, ad):
    assert os.environ["DRE_PRIVATE_MOUNT"] == "1" and os.geteuid() != 0
    recipe = Path(__file__).with_name("create-udf.sh").read_text()
    deb = os.getenv("DRE_UDF_DEB")
    result = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                             "/bin/bash", "-c", recipe, "--", str(block), rev, ad, "package" if deb else "system"],
                            capture_output=True, timeout=100, input=Path(deb).read_bytes() if deb else b"")
    assert result.returncode == 0 and len(result.stdout) == 16 << 20, result.stderr[-780:]
    raw = result.stdout
    with TemporaryDirectory() as tmp:
        path = Path(tmp)/"image"
        path.write_bytes(raw)
        path.chmod(0o400)
        info = set(tool("udfinfo", path).decode().splitlines())
        assert {f"blocksize={block}", f"udfrev={rev}", "numfiles=72", "numdirs=3"} <= info, sorted(info)[:20]
        assert raw == path.read_bytes()
    return raw


def originals(page):
    files = {"docs/small": b"inline bytes", "docs/empty": b"", "docs/树": b"tree"*193,
             "docs/report": hashlib.shake_256(b"source").digest(70031),
             "docs/sparse": b"first"+bytes(21*page-5)+b"last"}
    for i in range(65):
        files["wide/entry%03d"%i] = hashlib.shake_256(bytes([i])).digest(i+1)
    return files


def bridge(extra=None):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        src = root / "tree"
        src.mkdir()
        files = {"top": b"optical root", "docs/base": Random(742).randbytes(15837),
                 "docs/short": b"table", "docs/empty": b"", "docs/deep/last": bytes(10313)}
        if extra:
            files.update(extra)
        for name, data in files.items():
            path = src / name
            path.parent.mkdir(exist_ok=True, parents=True)
            path.write_bytes(data)
        img = root / "bridge"
        tool("genisoimage", "-quiet", "-udf", "-iso-level", "3", "-J", "-o", img, src)
        raw = img.read_bytes()
        if os.getenv("DRE_UDF") == "1":
            assert b"udfrev=1.02" in tool("udfinfo", img)
            for name, body in files.items():
                assert tool("isoinfo", "-J", "-i", img, "-x", "/"+name) == body
        return raw, files


def run(exe, raw, *args, live=True):
    with TemporaryDirectory() as tmp:
        job = Job(exe, Path(tmp).resolve(), "udf", raw)
        r, bodies = job.run(*(["--include-live"] if live else []), *args)
        assert (job.root/"source").read_bytes() == raw
        return r, bodies


def compare(r, bodies, files, state="completed"):
    fs, = r["filesystems"]
    assert fs["status"] == state and fs["objects"] == len(files), fs
    paths = index(r)
    expected = set(files)
    if "docs/report" in expected:
        expected.add("other")
        assert paths["other"]["id"] == paths["docs/report"]["id"]
    assert paths.keys() == expected, paths.keys() ^ expected
    recs = r["receipts"]
    assert len(recs) == len(bodies) == len(files)
    by_id = {rec["candidate_id"]: data for rec, data in zip(recs, bodies, strict=True)
             if rec["verified"] and rec["sha256"] == digest(data)}
    assert len(by_id) == len(files)
    for name, data in files.items():
        obj = paths[name]
        assert obj["grade"] == "mapped" and obj["file"]["status"] == "live"
        assert all(v["proven"] and v["visibility"] == "visible" for v in obj["file"]["links"])
        assert by_id[obj["id"]] == data, name
    return paths


def matrix(exe):
    count = total = 0
    for block in (512, 1024, 2048, 4096):
        files = originals(block)
        for rev in ("1.02", "1.50", "2.00", "2.01"):
            for mode in ("short", "long", "inline"):
                raw = generate(block, rev, mode)
                r, bodies = run(exe, raw)
                paths = compare(r, bodies, files)
                states = [x["state"] for x in paths["docs/sparse"]["file"]["runs"]]
                assert states == ["data", "known_zero", "data"], states
                assert r["filesystems"][0]["probe"]["block_size"] == block
                key = paths["docs/small"]["file"]["key"]
                assert key["tree"] == "physical"
                assert any(f"allocation mode {dict(short=0, long=1, inline=3)[mode]}," in e["reason"]
                           for e in paths["docs/small"]["evidence"])
                count += 1
                total += sum(map(len, files.values()))
                print("UD01", block, rev, mode, len(bodies), "files", len(paths), "paths", flush=True)
    print("UD01 native", count, "images", total, "bytes", flush=True)


def half(raw, at):
    return struct.unpack_from("<H", raw, at)[0]


def word(raw, at):
    return struct.unpack_from("<I", raw, at)[0]


def seal(buf, start):
    n = half(buf, start+10)
    value = binascii.crc_hqx(buf[start+16:start+16+n], 0)
    struct.pack_into("<H", buf, start+8, value)
    buf[start+4] = 0
    buf[start+4] = sum(buf[start:start+16]) & 255


def changed(raw, start, offset, value, fmt="I"):
    buf = bytearray(raw)
    struct.pack_into("<"+fmt, buf, start+offset, value)
    seal(buf, start)
    return bytes(buf)


def withheld(exe, raw):
    r, data = run(exe, raw, "--allow-partial")
    assert not data and not r["candidates"], r["filesystems"]
    return r


def damage(exe, raw, files, block=2048):
    anchor = block*256
    assert half(raw, anchor) == 2
    start = word(raw, anchor+20)
    backup = word(raw, anchor+28)
    def find(begin, kind):
        return next(i*block for i in range(begin, begin+16) if half(raw, i*block) == kind)
    main, reserve = find(start, 6), find(backup, 6)
    pd, alternate = find(start, 5), find(backup, 5)
    partition, integrity = word(raw, pd+188), word(raw, main+436)*block
    for pos, proof in ((main, "only reserve"), (reserve, "only main")):
        for gap in (True, False):
            image = bytearray(raw)
            if not gap:
                image[pos+212] ^= 1
            opts = ["--gap", f"{pos+212}:1"] if gap else []
            r, data = run(exe, bytes(image), *opts)
            compare(r, data, files, "partial")
            assert proof in r["filesystems"][0]["probe"]["reason"]
    # Both sequences validate on their own. No guessing the chosen mapping.
    withheld(exe, changed(raw, alternate, 188, partition+1))
    withheld(exe, changed(raw, anchor, 28, backup+1))
    withheld(exe, changed(raw, integrity, 28, 0))
    for offset, value, pattern in ((440, 2, "B"), (444, 1, "H"), (212, block*2, "I"),
                                    (10, 424, "H"), (256, 1, "H")):
        buf = changed(raw, main, offset, value, pattern)
        withheld(exe, changed(buf, reserve, offset, value, pattern))
    fsd = (partition+word(raw, main+252))*block
    withheld(exe, changed(raw, fsd, 12, partition))
    root = (partition + word(raw, fsd+404))*block
    withheld(exe, changed(raw, root, 56, 0xffffffff, "I"))
    # Recover via the last anchor alone, then remove all anchor copies.
    buf = bytearray(raw)
    buf[anchor+4] ^= 1
    buf[-257*block+4] ^= 1
    r, data = run(exe, bytes(buf))
    compare(r, data, files, "partial")
    buf[-block+4] ^= 1
    withheld(exe, bytes(buf))
    r, data = run(exe, raw)
    paths = compare(r, data, files)
    first = paths["docs/base"]
    where = (partition+int(first["file"]["key"]["object"]))*block
    other = (partition+int(paths["top"]["file"]["key"]["object"]))*block
    # A single broken file entry is isolated. Matching CRC with overlap
    # still cannot authorize two distinct objects at one location.
    bad = bytearray(raw)
    bad[where+8] ^= 1
    compare(*run(exe, bytes(bad)), {n: v for n, v in files.items() if n != "docs/base"}, "partial")
    assert half(raw, other+34) & 7 == 0 and half(raw, where+34) & 7 == 0
    withheld(exe, changed(raw, other, 180, word(raw, where+180)))
    incomplete = changed(raw, where, 176, len(files["docs/base"])-1)
    compare(*run(exe, incomplete), {n: v for n, v in files.items() if n != "docs/base"}, "partial")
    directory = (partition+word(raw, root+180))*block
    withheld(exe, changed(raw, directory, 24, 0))
    withheld(exe, changed(raw, directory, 12, 0))
    # Preserve compression ID 8 and every following encoded component
    # in a rendered substitute path. The label cannot authorize extraction.
    first = directory + 16 + half(raw, directory+10)
    assert raw[first+38:first+43] == b"\x08docs"
    buf = bytearray(raw)
    buf[first+38:first+43] = b"\x08a:bc"
    seal(buf, first)
    changed_dir, values = run(exe, bytes(buf))
    names = [link for obj in changed_dir["candidates"] for link in obj["file"]["links"] if "original" in link]
    assert len(names) == 4 and sorted(values) == sorted(files.values())
    for link in names:
        original = link["original"]
        assert original["encoding"] == "osta-cs0" and not link["proven"]
        assert original["components_hex"].startswith("08613a6263/08")
    substituted = names[0]["path"].split("/")[0]
    assert not run(exe, bytes(buf), "--directory", substituted)[1]
    withheld(exe, changed(raw, first, 38, 9, "B"))
    # A physical gap is kept at exactly its observed logical position.
    physical = raw.index(files["docs/base"][:4096])
    r, data = run(exe, raw, "--gap", f"{physical+1759}:73", "--allow-partial")
    assert index(r)["docs/base"]["readable"] == len(files["docs/base"])-73
    assert sorted(data) == sorted([files["docs/base"][:1759], files["docs/base"][1832:]]
                                 + [v for n, v in files.items() if n != "docs/base"])
    with TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        spec = striped(root, raw, 512, 4)
        compare(*storage_job(exe, root, spec, ["--driver", "udf", "--include-live"]), files)
    if os.getenv("DRE_RESTART_TEST"):
        with TemporaryDirectory() as tmp:
            path = Path(tmp)/"image"
            path.write_bytes(raw)
            path.chmod(0o400)
            verify_indexed_files(exe, path, "udf", files, "docs/base")
    print("UD01 anchors, sequences, closed volume, missing entry, physical ownership, directory,"
          " extent length, 73-byte gap, four members", flush=True)


def free_conflict(exe):
    block = 512
    img = generate(block, "2.01", "long")
    data = originals(block)["docs/report"]
    at = img.index(data[:block])
    assert at % block == 0
    seq = word(img, block*256+20)
    loc = {half(img, i*block): i*block for i in range(seq, seq+8)}
    start = word(img, loc[5]+188)
    pos = (start+word(img, loc[5]+68))*block
    assert half(img, pos) == 264
    assert half(img, pos+10) == 8
    idx = at//block-start
    buf = bytearray(img)
    assert not buf[pos+24+idx//8] & (1 << (idx%8))
    buf[pos+24+idx//8] |= 1 << (idx%8)
    withheld(exe, bytes(buf))
    # Match the total again. The new free bit still overlaps a live claim.
    lvid = word(img, loc[6]+436)*block
    withheld(exe, changed(buf, lvid, 80, word(img, lvid+80)+1))
    withheld(exe, changed(img, pos, 16, 17))
    print("UD01 free count, resealed free/used conflict and incorrect bitmap size", flush=True)


def optical(exe):
    raw, files = bridge()
    damage(exe, raw, files)
    r, bodies = run(exe, raw)
    compare(r, bodies, files)
    assert not run(exe, raw, live=False)[1]
    assert sorted(run(exe, raw, "--directory", "docs")[1]) == sorted(v for k, v in files.items()
                                                                    if k.startswith("docs/"))
    print("UD01 ISO bridge", len(files), "named files", sum(map(len, files.values())), "bytes", flush=True)


if __name__ == "__main__":
    optical(sys.argv[1])
    if os.getenv("DRE_UDF") == "1" and os.getenv("DRE_PRIVATE_MOUNT") == "1":
        free_conflict(sys.argv[1])
        matrix(sys.argv[1])

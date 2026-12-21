"""Checkpoint-preferring single-device F2FS tests. Lab-generated files only."""
from pathlib import Path
import hashlib
import os
import struct
import subprocess
import sys
import tempfile
import zlib

from btrfsset import index
from ext4 import tool
from selectfiles import Job

BS = 4096
SIZE = 128 << 20
LIVE = "--include-live"


def u32(b, off):
    return struct.unpack_from("<I", b, off)[0]


def u64(b, off):
    return struct.unpack_from("<Q", b, off)[0]


def blockno(b, off):
    return BS * u32(b, 1024+off)


def kernel(kind):
    script = Path(__file__).with_name("create-f2fs.sh")
    with tempfile.TemporaryFile() as image:
        p = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                            "/bin/bash", "-s", "--", kind], input=script.read_bytes(),
                           stdout=image, stderr=subprocess.PIPE, check=False, timeout=120)
        assert p.returncode == 0, p.stderr[-600:]
        assert b"valid_inode_count matched" in p.stderr and b"[Fail]" not in p.stderr
        assert image.tell() == SIZE
        image.seek(0)
        return image.read()


def job(exe, raw, *opts):
    with tempfile.TemporaryDirectory() as tmp:
        return Job(exe, Path(tmp).resolve(), "f2fs", raw).run(LIVE, *opts)


def truth():
    files = {"empty": b"", "item": b"inline"*42,
             "archive/原件-💾": hashlib.shake_256(b"new").digest(10318),
             "archive/big": hashlib.shake_256(b"big").digest(12940079),
             "archive/sparse": b"hello"+bytes(4132864-5)+b"end!"}
    files.update({f"archive/name{n:03}": bytes([n+1])*37 for n in range(32) if n != 17})
    return files


def compare(r, bodies, files):
    found = index(r)
    assert set(found) == set(files) | {"archive/alias"}
    assert found["archive/alias"] is found["item"]
    assert len(r["receipts"]) == len(bodies) == len(files)
    received = {rec["candidate_id"]: body for rec, body in zip(r["receipts"], bodies, strict=True)
                if rec["verified"]}
    for name, expected in files.items():
        obj = found[name]
        assert obj["grade"] == "mapped" and obj["file"]["status"] == "live"
        assert all(p["proven"] for p in obj["file"]["links"])
        assert received[obj["id"]] == expected, name
    assert all(x["file"]["key"]["snapshot"] for x in found.values())
    runs = found["archive/sparse"]["file"]["runs"]
    assert sum(x["length"] for x in runs if x["state"] == "known_zero") == 4132864-4096
    return found


def mutate(raw, at):
    buf = bytearray(raw)
    buf[at] ^= 1
    return bytes(buf)


def change_header(data, at, ver, elapsed):
    for start in (at, at+(u32(data, at+136)-1)*BS):
        struct.pack_into("<Q", data, start, ver)
        struct.pack_into("<Q", data, start+168, elapsed)
        crc = zlib.crc32(data[start:start+4092], 0xffffffff ^ 0xf2f52010) ^ 0xffffffff
        struct.pack_into("<I", data, start+4092, crc)


def faults(exe, raw, versions, found, expected):
    old, now = versions
    first = found["archive/big"]["file"]["runs"][0]["physical"]
    r, b = job(exe, raw, "--gap", f"{first+13}:73", "--allow-partial")
    item = index(r)["archive/big"]
    assert item["readable"] == len(expected["archive/big"])-73
    assert [(x["offset"], x["length"]) for x in item["content"] if x["state"] == "missing"] == [(13, 73)]
    for rec, data in zip(r["receipts"], b, strict=True):
        if rec["candidate_id"] == item["id"]:
            offset = rec["logical"]["offset"]
            assert data == expected["archive/big"][offset:offset+len(data)]
    # The active NAT bitmap bit, selected by the winning header. An unreadable
    # activated page cannot be replaced using an earlier physical version.
    nat = blockno(raw, 84)
    bit = now+192+u32(raw, now+156)
    active = 1 if raw[bit]&0x80 else 0
    assert active == 1
    r, b = job(exe, raw, "--gap", f"{nat+(1-active)*512*BS+27}:1")
    compare(r, b, expected)
    r, b = job(exe, raw, "--gap", f"{nat+active*512*BS+27}:1")
    assert not b and r["filesystems"][0]["status"] == "partial"
    # An unchanged but stale version of the revised inode is still stored in
    # the base NAT. Its journal update is authoritative for this checkpoint.
    nid = int(found["archive/原件-💾"]["file"]["key"]["object"])
    logs = now+BS
    slots = struct.unpack_from("<H", raw, logs)[0]
    changed = next(logs+2+13*i for i in range(slots) if u32(raw, logs+2+13*i) == nid)
    previous = u32(raw, nat+active*512*BS+nid*9+5)
    current = u32(raw, changed+9)
    assert previous != current
    # The summary verifies the node's ownership for each logical data block.
    off = found["archive/原件-💾"]["file"]["runs"][0]["physical"]//BS
    index0 = off-u32(raw, 1024+92)
    assert index0//512 == u32(raw, now+84)
    summary = now + BS + 1014 + (index0 % 512)*7
    assert u32(raw, summary) == nid
    report, _ = job(exe, mutate(raw, summary), "--allow-partial")
    obj = index(report)["archive/原件-💾"]
    assert obj["readable"] == 10318-BS
    assert obj["content"][0]["state"] == "missing"
    assert index(report)["archive/big"]["grade"] == "mapped"
    # The big file also uses a non-current segment, with an ordinary
    # summary page in SSA instead of the in-checkpoint short form.
    main = u32(raw, 1024+92)
    active_data = set(struct.unpack_from("<III", raw, now+84))
    obj = found["archive/big"]["file"]
    run = next(x for x in obj["runs"] if (x["physical"]//BS - main)//512 not in active_data)
    seg, within = divmod(run["physical"]//BS - main, 512)
    ssa = blockno(raw, 88) + seg*BS + within*7
    assert u32(raw, ssa) != 0
    report, _ = job(exe, mutate(raw, ssa+4), "--allow-partial")
    bad = index(report)["archive/big"]
    assert bad["readable"] == obj["size"] - BS
    assert [(x["offset"], x["length"]) for x in bad["content"]
            if x["state"] == "missing"] == [(run.get("offset", 0), BS)]
    # A bad primary superblock may use the other verified copy.
    report, b = job(exe, mutate(raw, 1024+3068))
    compare(report, b, expected)
    report, b = job(exe, mutate(mutate(raw, 1024+3068), BS+1024+3068))
    assert not b and report["filesystems"][0]["status"] == "not_matched"
    # Reject a changed inode, even if its address record and summary agree.
    r, b = job(exe, mutate(raw, current*BS+100))
    assert "archive/原件-💾" not in index(r)
    assert len(b) == len(expected)-1 and r["filesystems"][0]["status"] == "partial"
    # There is no durable commit until the end of the pack agrees.
    tail = now+(u32(raw, now+136)-1)*BS
    r, b = job(exe, mutate(raw, tail+4092))
    compare(r, b, expected)
    prev = "cp-%016x" % u64(raw, old)
    assert r["filesystems"][0]["status"] == "partial"
    assert all(c["file"]["key"]["snapshot"] == prev for c in r["candidates"])
    # Matching version numbers alone do not authorize conflicting roots.
    conflict = bytearray(raw)
    change_header(conflict, old, u64(raw, now), u64(raw, now+168)+3)
    r, b = job(exe, bytes(conflict))
    assert not b and r["filesystems"][0]["status"] == "partial"
    # A recognized newer dirty pack does not authorize an unmarked fallback.
    dirty = bytearray(raw)
    dirty[now+132] &= 0xfe
    dirty[tail+132] &= 0xfe
    change_header(dirty, now, u64(raw, now), u64(raw, now+168))
    r, b = job(exe, bytes(dirty))
    assert not b and r["filesystems"][0]["status"] == "partial"
    change_header(dirty, now, u64(raw, old), u64(raw, now+168))
    r, b = job(exe, bytes(dirty))
    assert not b and r["filesystems"][0]["status"] == "partial"
    print("F2FS inactive and missing active NAT, journal precedence, SSA mismatch,"
          " inode and super CRC, torn pack, same-version conflict, dirty barrier and 73-byte loss")


def offline(exe):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        source = root/"in"
        source.mkdir()
        files = {"one": b"a"*127, "two": b"b"*181}
        for name, b in files.items():
            (source/name).write_bytes(b)
        img = root/"volume"
        with img.open("xb") as fp:
            fp.truncate(SIZE)
        tool("mkfs.f2fs", "-q", "-f", img)
        tool("sload.f2fs", "-f", source, img)
        check = tool("fsck.f2fs", "-f", "--dry-run", img)
        assert b"[Fail]" not in check
        data = img.read_bytes()
        first = blockno(data, 76)
        second = first + 512*BS
        r, b = job(exe, data)
        assert sorted(b) == sorted(files.values()) and set(index(r)) == set(files)
        if u64(data, first) == u64(data, second) and u32(data, first+148) != u32(data, second+148):
            good, bad = sorted([first, second], key=lambda p: -u32(data, p+148))
            assert r["filesystems"][0]["status"] == "partial"
            assert (u32(data, good+148), u32(data, bad+148)) == (3, 1)
            r, b = job(exe, mutate(data, good+4092))
            assert not b and r["filesystems"][0]["status"] == "partial"
            print("F2FS sload equal version, 3 versus 1 inode, stale copy isolated")
        else:
            print("F2FS sload two regular files")


def deep_nodes(exe):
    raw = kernel("deep")
    r, b = job(exe, raw, "--list-only")
    assert not b and r["summary"]["status"] == "completed", r["filesystems"]
    obj = index(r)["deep"]["file"]
    assert obj["size"] == (9 << 30) + 257
    offsets = [0, 5 << 20, 6 << 30, 9 << 30]
    actual = []
    next_byte = 0
    for x in obj["runs"]:
        at = x.get("offset", 0)
        assert at == next_byte
        next_byte += x["length"]
        if x["state"] == "known_zero":
            continue
        assert x["state"] == "data", x
        actual.append(at)
        assert x["length"] == (257 if at == offsets[-1] else BS)
        p = x["physical"]
        assert raw[p:p+257] == hashlib.shake_256(str(at).encode()).digest(257)
    assert next_byte == obj["size"] and actual == offsets
    print("F2FS sparse", next_byte, "bytes, double indirect,", len(actual), "data runs, listing only")


def main(exe):
    offline(exe)
    deep_nodes(exe)
    expected = truth()
    for name in ("plain", "checksummed"):
        raw = kernel(name)
        first = blockno(raw, 76)
        versions = sorted([first, first+512*BS], key=lambda p: u64(raw, p))
        ver = "cp-%016x" % u64(raw, versions[1])
        r, b = job(exe, raw)
        assert r["summary"]["status"] == "completed", r["filesystems"]
        found = compare(r, b, expected)
        assert all(c["file"]["key"]["snapshot"] == ver for c in r["candidates"])
        assert found["archive/big"]["file"]["size"] > (923+2*1018)*BS
        assert "archive/name017" not in found and "link" not in found
        print("F2FS", name, len(found), "paths", len(b), "files", sum(map(len, b)), "bytes")
        if name == "checksummed":
            assert all(any(e["check"] == "inode checksum" for e in c["evidence"])
                       for c in r["candidates"])
            faults(exe, raw, versions, found, expected)


if __name__ == "__main__":
    if (not __debug__ or os.environ.get("DRE_REMOTE_LAB") != "1" or
            os.environ.get("DRE_PRIVATE_MOUNT") != "1" or os.geteuid() == 0):
        raise SystemExit("Use the isolated lab as its unprivileged test user")
    main(Path(sys.argv[1]).resolve())

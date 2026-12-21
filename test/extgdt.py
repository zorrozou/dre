"""Legacy uninit_bg and CRC16 on two populated inode groups, with independent tools."""
import ctypes as ct
from pathlib import Path
from random import Random
import os
import re
import struct
import sys
from tempfile import TemporaryDirectory

from allocation import inspect
from ext4 import tool
from restart import verify_indexed_files
from selectfiles import Job

lib = ct.CDLL("libext2fs.so.2")
lib.ext2fs_crc16.argtypes = (ct.c_uint, ct.c_char_p, ct.c_uint)
lib.ext2fs_crc16.restype = ct.c_uint


def crc(data, initial=0xffff):
    return lib.ext2fs_crc16(initial, bytes(data), len(data)) & 0xffff


def unpack(b, off, code="I"):
    return struct.unpack_from("<" + code, b, off)[0]


def check_groups(path, page, width):
    raw = path.read_bytes()
    sb = raw[1024:2048]
    assert unpack(sb, 100) & 0x410 == 0x10
    assert bool(unpack(sb, 96) & 0x80) == (width == 64)
    table = page + 1024 if page == 1024 else page
    size, first, bpg = (unpack(sb, k) for k in (4, 20, 32))
    groups = (size-first+bpg-1)//bpg
    assert bpg == 2048 and groups >= 6
    listing = tool("dumpe2fs", path)
    sums = {int(i): int(h, 16) for i, h in re.findall(rb"^Group (\d+):.*?csum 0x([0-9a-fA-F]+)", listing, re.M)}
    assert len(sums) == groups
    uninit = []
    for i in range(groups):
        start = table + i*width
        desc = raw[start:start+width]
        wanted = crc(sb[104:120] + struct.pack("<I", i) + desc[:30] + desc[32:])
        assert unpack(desc, 30, "H") == wanted == sums[i]
        if unpack(desc, 18, "H") & 1:
            uninit.append(i)
    assert uninit and 0 not in uninit and 1 not in uninit
    return raw, table, groups


def prepare(root, page, width):
    v = root / "volume"
    with v.open("xb") as out:
        out.truncate(48 << 20)
    feature = "^metadata_csum,uninit_bg," + ("64bit" if width == 64 else "^64bit")
    tool("mkfs.ext4", "-q", "-F", "-N", 768, "-g", 2048, "-b", page, "-O", feature, v)
    with v.open("rb") as src:
        ipg = unpack(src.read(2048), 1024+40)
    files = {"first": Random(5).randbytes(6133), "second": Random(7).randbytes(11207),
             "lost": Random(709).randbytes(27009)}
    for name, body in files.items():
        (root / name).write_bytes(body)
    lines = ["mkdir /docs", f"write {root/'first'} /docs/first"]
    lines.extend(f"symlink /filler-{i} x" for i in range(14, ipg+1))
    lines.extend(f"write {root/name} /docs/{name}" for name in ("second", "lost"))
    tool("debugfs", "-w", "-f", "-", v, data=("\n".join(lines)+"\n").encode())
    tool("e2fsck", "-fn", v)
    for name, body in files.items():
        info = tool("debugfs", "-R", f"stat /docs/{name}", v)
        inode = int(re.search(rb"Inode:\s+(\d+)", info)[1])
        assert (inode-1)//ipg == (0 if name == "first" else 1)
        assert tool("debugfs", "-R", f"cat /docs/{name}", v) == body
    return v, files


def run(exe, source, *opts):
    with TemporaryDirectory() as temp:
        job = Job(exe, Path(temp).resolve(), "ext4", source)
        report, bodies = job.run("--method", "normal", *opts)
        assert (job.root/"source").read_bytes() == source
        return report, bodies


def compare(exe, raw, expected, *opts):
    r, delivered = run(exe, raw, *opts)
    assert sorted(delivered) == sorted(expected), (r["filesystems"], list(map(len, delivered)))
    for obj in r["candidates"] or []:
        proofs = obj["evidence"]
        assert any(e["check"] == "group descriptor CRC16" and e["result"] == "passed" for e in proofs)
        assert not any(e["check"] == "metadata CRC32C" for e in proofs)
    return r


def flags(exe, raw, page, at, width, files):
    def modified(i, flag):
        img = bytearray(raw)
        start = at + i*width
        img[start+18] |= flag
        checksum = crc(img[1128:1144] + struct.pack("<I", i) + img[start:start+30] + img[start+32:start+width])
        struct.pack_into("<H", img, start+30, checksum)
        return bytes(img)

    # Even valid descriptor checksums must not make uninitialized inode
    # records or uninitialized allocation bits eligible for delivery.
    compare(exe, modified(1, 1), [files["first"]], "--include-live")
    target = raw.index(files["lost"][:2048])
    assert target % page == 0
    group = (target // page - (page == 1024)) // 2048
    assert inspect(exe, raw, "ext4", target, page)["free_bytes"] == page
    blocked = modified(group, 2)
    assert inspect(exe, blocked, "ext4", target, page)["unknown_bytes"] == page
    compare(exe, blocked, [])
    bad = bytearray(raw)
    bad[at+group*width+30] ^= 1
    assert inspect(exe, bytes(bad), "ext4", target, page)["unknown_bytes"] == page
    table = at + width
    forged = bytearray(raw)
    # Supply the result for a CRC that INCLUDES two zero bytes. GDT_CSUM
    # requires omission. Changing a reserved byte handles a coincidental tie.
    for delta in range(256):
        forged[table+22] = delta
        prefix = forged[1128:1144] + struct.pack("<I", 1) + forged[table:table+30]
        tail = forged[table+32:table+width]
        incorrect = crc(prefix + b"\x00\x00" + tail)
        if incorrect != crc(prefix + tail):
            break
    assert incorrect != crc(prefix + tail)
    struct.pack_into("<H", forged, table+30, incorrect)
    r = compare(exe, bytes(forged), [files["first"]], "--include-live")
    assert r["filesystems"][0]["status"] == "partial"


def sample(exe, page, width):
    with TemporaryDirectory() as tmp:
        v, files = prepare(Path(tmp).resolve(), page, width)
        before, at, count = check_groups(v, page, width)
        r = compare(exe, before, files.values(), "--include-live", "--directory", "docs")
        assert len(r["candidates"]) == 3
        if page == 4096 and width == 64 and os.getenv("DRE_RESTART_TEST"):
            verify_indexed_files(exe, v, "ext4", {"docs/"+k: x for k, x in files.items()}, "docs/second")
        tool("debugfs", "-w", "-R", "rm /docs/lost", v)
        tool("e2fsck", "-fn", v)
        image, _, _ = check_groups(v, page, width)
        r = compare(exe, image, [files["lost"]])
        assert len(r["candidates"]) == 1 and r["candidates"][0]["file"]["status"] == "deleted"
        if old := os.getenv("DRE_BEFORE_GDT"):
            for data, opts in ((before, ["--include-live"]), (image, [])):
                r, bodies = run(old, data, *opts)
                assert not bodies and "legacy group descriptor CRC16" in r["filesystems"][0]["probe"]["unsupported"]
        flags(exe, image, page, at, width, files)
        for delta in (0, 30, width-1):
            damaged = bytearray(image)
            damaged[at+width+delta] ^= 1
            r = compare(exe, bytes(damaged), [files["first"]], "--include-live")
            fs, = r["filesystems"]
            assert fs["status"] == "partial" and any("invalid group descriptor" in str(x) for x in fs["issues"])
        print("ET legacy", page, width, count*2, "verified descriptors, 3 live, 1 deleted, 3 bad descriptors", flush=True)
        return count*2


if __name__ == "__main__":
    os.environ["LC_ALL"] = "C"
    result = sum(sample(sys.argv[1], page, width) for page in (1024, 2048, 4096) for width in (32, 64))
    print("ET legacy", result, "verified descriptors", flush=True)

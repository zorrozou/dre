"""Held-open deletions from both kernel orphan representations."""
import hashlib
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

from acceptance import cli
from ext4 import check
from extmeta import crc, inode, fix_inode, fix_super, inode_seed, put16, put32, u16, u32

CASES = ("file", "chain", "inline", "indirect")
HELD = [hashlib.shake_256(k).digest(n) for k, n in
        [(b"large", 161201), (b"short", 65), (b"empty", 0)]]
CLOSED = hashlib.shake_256(b"closed").digest(3431)
LIVE = hashlib.shake_256(b"stable").digest(5237)
ORPHAN = ("--method", "orphan")
JOURNAL = ("--method", "ext4.journal")
NORMAL = ("--method", "normal")


def snapshot(name):
    with tempfile.TemporaryFile() as image:
        script = Path(__file__).with_name("create-orphan.sh").read_bytes()
        proc = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation",
                               "private", "/bin/bash", "-s", "--", name],
                              input=script, stdout=image, stderr=subprocess.PIPE, timeout=120)
        assert proc.returncode == 0, proc.stderr[-300:]
        image.seek(0)
        ids = {k: int(n) for k, n in (s.split() for s in proc.stderr.decode().splitlines()
                                     if s.split()[:1] in (["large"], ["short"], ["empty"],
                                                         ["closed"], ["stable"]))}
        return image.read(), ids


def plan_checks(exe, raw):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        image = root/"data"
        image.write_bytes(raw)
        (root/"work").mkdir()
        (root/"out").mkdir()
        common = ["plan", "--source", image, "--work", root/"work", "--output", root/"out",
                  "--driver", "ext4"]
        p = cli(exe, *common, *ORPHAN, *NORMAL, *JOURNAL)
        b = cli(exe, *common, *JOURNAL, "--method", "ext4.normal", "--method", "ext4.orphan")
        assert p == b and p["request"]["methods"] == ["ext4.journal", "ext4.normal", "ext4.orphan"]
        assert p["id"] != cli(exe, *common, *ORPHAN)["id"]
        for extra in [("--method", "ext4.orphan"), ("--method", "ntfs.orphan"),
                      ("--method", "bogus"), ("--driver", "ntfs"), ("--find-volumes",),
                      ("--inspect-allocation", "0:200")]:
            cli(exe, *common, *ORPHAN, *extra, fail=True)
        p["request"]["methods"].pop()
        plan = root/"plan"
        plan.write_text(json.dumps(p))
        cli(exe, "run", "--plan", plan, "--approve", p["id"], fail=True)
        assert not list((root/"work").iterdir()) and not list((root/"out").iterdir())


def positives(exe, kind, raw, ids):
    assert u32(raw, 1024+96)&4 == 0  # frozen after a clean journal checkpoint
    expected = {str(ids[key]) for key in ("large", "short", "empty")}
    if kind in ("file", "inline"):
        assert u32(raw, 1024+100)&65536 and u32(raw, 1024+0x280) != 0
    else:
        assert u32(raw, 1024+0xe8) == ids["empty"]
    if kind == "inline":
        assert u32(raw, inode(raw, ids["short"])+32) & 0x10000000
    if kind == "indirect":
        loc = inode(raw, ids["large"])
        assert not u32(raw, loc+32) & 0x80000 and u32(raw, loc+40+12*4) > 0
    items = check(exe, raw, HELD, *ORPHAN)
    assert {c["file"]["key"]["object"] for c in items} == expected
    for c in items:
        assert c["file"]["status"] == "deleted"
        assert any(f["check"] == "orphan" and f["result"] == "listed" for f in c["evidence"])
        assert not any(link["proven"] for link in c["file"].get("links", []))
    items = check(exe, raw, [CLOSED, HELD[2]], *JOURNAL)
    assert len(items) == 2 and all(c["version"].startswith("jbd2-") for c in items)
    assert {c["file"]["key"]["object"] for c in items} == {str(ids["closed"]), str(ids["empty"])}
    retained = [] if kind == "indirect" else HELD[:1] if kind == "inline" else HELD[:2]
    check(exe, raw, retained, *NORMAL, partial=True)
    check(exe, raw, [*retained, CLOSED, HELD[2]], *JOURNAL, *NORMAL)
    items = check(exe, raw, [*HELD, CLOSED])
    assert len({c["id"] for c in items}) == len(items) == 4
    if kind == "file":
        check(exe, raw, [*HELD, CLOSED], *ORPHAN, *JOURNAL, *NORMAL)
        check(exe, raw, [*HELD, LIVE], *ORPHAN, "--include-live")
        check(exe, raw, [], *ORPHAN, "--directory", "unproven")
        plan_checks(exe, raw)
    print("ET03", kind, "3 open deletions, closed journal, 4 combined", flush=True)


def modern(exe, raw, ids):
    num = u32(raw, 1024+0x280)
    loc = inode(raw, num)
    assert u16(raw, loc+40) == 0xf30a and u16(raw, loc+42) == 1
    start = u32(raw, loc+60)
    found = {}
    for block in range(start, start+u16(raw, loc+56)):
        base = block*4096
        assert u32(raw, base+4088) == 0x0b10ca04
        for pos in range(base, base+4088, 4):
            if (n := u32(raw, pos)):
                found[n] = pos
    assert set(found) == {ids[k] for k in ("large", "short", "empty")}
    pos = found[ids["empty"]]
    page = pos // 4096
    base = page*4096

    def sign(buf):
        value = crc(struct.pack("<Q", page), inode_seed(buf, num))
        put32(buf, base+4092, crc(buf[base:base+4088], value))

    for off in (base+4088, base+4092, loc+124, inode(raw, ids["large"])+124):
        buf = bytearray(raw)
        buf[off] ^= 1
        check(exe, bytes(buf), [], *ORPHAN, partial=True)
    check(exe, raw, [], *ORPHAN, "--gap", f"{base+33}:1", partial=True)
    for n in (ids["short"], ids["closed"], num, 0xfffffffe):
        buf = bytearray(raw)
        put32(buf, pos, n)
        sign(buf)
        check(exe, bytes(buf), [], *ORPHAN, partial=True)
    # A linked inode on the list is not a deleted file.
    buf = bytearray(raw)
    put32(buf, pos, ids["stable"])
    sign(buf)
    check(exe, bytes(buf), HELD[:2], *ORPHAN, partial=True)
    # Redirect a short orphan to a live data block or another orphan. Fix
    # the inode checksum to ensure we are testing ownership, not CRC failure.
    for other, wanted in (("stable", [HELD[0], HELD[2]]), ("large", [HELD[2]])):
        buf = bytearray(raw)
        put32(buf, inode(buf, ids["short"])+60, u32(buf, inode(buf, ids[other])+60))
        fix_inode(buf, ids["short"])
        items = check(exe, bytes(buf), wanted, *ORPHAN, "--allow-partial", partial=True)
        assert any(c["disposition"] == "withheld" and
                   any(x["check"] == "allocation ownership" for x in c["evidence"]) for c in items)
    # A valid extent at/after EOF (KEEP_SIZE preallocation) has no
    # readable payload but still owns its physical blocks.
    buf = bytearray(raw)
    stable = inode(buf, ids["stable"])
    put32(buf, stable+4, 0)
    put16(buf, stable+56, 32769)
    put32(buf, stable+60, u32(buf, inode(buf, ids["short"])+60))
    fix_inode(buf, ids["stable"])
    check(exe, bytes(buf), [HELD[0], HELD[2]], *ORPHAN, partial=True)
    buf = bytearray(raw)
    put32(buf, 1024+100, u32(raw, 1024+100) & ~65536)
    fix_super(buf)
    check(exe, bytes(buf), [], *ORPHAN, partial=True)
    print("ET03 orphan file tail, gap, repeated, stale, invalid and conflicting owners passed", flush=True)


def legacy(exe, raw, ids):
    num = ids["empty"]
    assert u32(raw, inode(raw, num)+20) == ids["short"]
    for target in (num, 8, ids["closed"], 0xffffffff):
        buf = bytearray(raw)
        put32(buf, inode(buf, num)+20, target)
        fix_inode(buf, num)
        check(exe, bytes(buf), [], *ORPHAN, partial=True)
    buf = bytearray(raw)
    put32(buf, 1024+96, u32(raw, 1024+96)|4)
    fix_super(buf)
    check(exe, bytes(buf), [], *ORPHAN, partial=True)
    print("ET03 legacy cycle, reserved target, released slot, out of bounds and dirty journal passed", flush=True)



def legacy128(exe):
    from selectfiles import Job

    data,ids = snapshot("legacy128")
    assert u16(data,1024+88)==128 and not u32(data,1024+100)&0x400
    assert u32(data,1024+232)==ids["empty"] and not u32(data,1024+96)&0x44
    large,short,empty,live,log = [inode(data,ids[k]) for k in ("large","short","empty","stable")]+[inode(data,8)]
    assert [u32(data,p+20) for p in (empty,short,large)]==[ids["short"],ids["large"],0]
    def run(expected, edits=(), flags=ORPHAN):
        buf = bytearray(data)
        for start,value in edits:
            buf[start:start+len(value)]=value
        with tempfile.TemporaryDirectory() as tmp:
            j = Job(exe,Path(tmp),"ext4",bytes(buf))
            r,payloads = j.run(*flags)
            assert sorted(expected)==sorted(payloads),(edits,list(map(len,payloads)),r["filesystems"])
            for c in r.get("candidates") or []:
                assert not any(e["check"]=="metadata CRC32C" for e in c["evidence"])
    def ptr(p):
        return data[p+40:p+44]
    run(HELD)
    run(HELD,flags=())
    run([],[(large+20,struct.pack("<I",ids["short"]))])
    run([HELD[0],b""],[(short+26,b"\1\0")])
    run([HELD[0],b"",b""],[(short+i,bytes(n)) for i,n in ((4,4),(28,4),(40,60),(108,4))])
    run([b""],[(short+40,ptr(large))])
    run(HELD[1:],[(large+40,ptr(log))])
    run(HELD[1:],[(large+44,ptr(large))])
    run(HELD[1:],[(large+40,ptr(live))])
    # A data pointer aliases another orphan’s indirect block. Neither
    # claim is preferred when a legacy table has no inode checksums.
    run([b""],[(short+40,data[large+88:large+92])])
    run([],flags=(*ORPHAN,"--gap",f"{short+20}:1"))
    print("ET03d ext3 128, 3 unlinked files, cycle, truncation, duplicate, journal, stale, indirect and gap",flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("requires isolated kernel lab")
    exe = Path(sys.argv[1]).resolve()
    legacy128(exe)
    for kind in CASES:
        raw, ids = snapshot(kind)
        positives(exe, kind, raw, ids)
        if kind == "file":
            modern(exe, raw, ids)
        if kind == "chain":
            legacy(exe, raw, ids)

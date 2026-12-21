"""Independent oracles for versioned ext4 metadata and current payload use."""
from pathlib import Path
import hashlib
import os
import struct
import subprocess
import sys
import tempfile

from ext4 import check, tool
from extmeta import crc, inode, inode_seed, put32, u16, u32

CASES = {"small": 17, "multi": 383, "indirect": 53, "double": 555, "triple": 23}
BLOCK = 4096
JOURNAL = ("--method", "journal")


def make(name):
    with tempfile.TemporaryFile() as disk:
        recipe = Path(__file__).with_name("create-extents.sh").read_bytes()
        proc = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                               "/bin/bash", "-s", "--", name], input=recipe,
                              stdout=disk, stderr=subprocess.PIPE, timeout=90)
        assert proc.returncode == 0, proc.stderr[-300:]
        line = next(s for s in proc.stderr.decode().splitlines() if s.startswith("former "))
        _, number, length = line.split()
        disk.seek(0)
        return disk.read(), int(number), int(length)


def original(case):
    count = CASES[case]
    block, start = (1024, 12+256+65536+7) if case == "triple" else (BLOCK, 7)
    out = bytearray()
    for i in range(count):
        out.extend(bytes((2*i+start)*block-len(out)))
        n = block if i+1 < count else block//2+133
        out.extend(hashlib.shake_256(f"former-{i}".encode()).digest(n))
    return bytes(out)


def physical_pages(raw):
    # Independently enumerate the internal journal blocks on these small
    # extent-formatted images. No current pointer is used for a lost file.
    loc = inode(raw, 8)+40
    assert u16(raw, loc) == 0xf30a and u16(raw, loc+6) == 0
    out = []
    for i in range(u16(raw, loc+2)):
        pos = loc+12*(i+1)
        start, n, high, first = struct.unpack_from("<IHHI", raw, pos)
        assert start == len(out) and high == 0 and 0 < n <= 32768
        out.extend(range(first, first+n))
    return out


def journal_leaves(raw, number):
    pages = physical_pages(raw)
    seed = crc(raw[1024+104:1024+120])
    found = {}
    for idx, at in enumerate(pages):
        start = at*BLOCK
        magic, kind, seq = struct.unpack_from(">III", raw, start)
        if magic != 0xc03b3998 or kind != 1:
            continue
        tag_seed = crc(raw[start+8:start+12], seed)
        pos = start+12
        current = idx
        while True:
            target, flags, hi, check = struct.unpack_from(">IIII", raw, pos)
            current += 1
            page = pages[current]*BLOCK
            data = raw[page:page+BLOCK]
            assert not hi and crc(data, tag_seed) == check
            if (u16(data, 0) == 0xf30a and u16(data, 6) == 0 and u16(data, 2) and
                    crc(data[:-4], inode_seed(raw, number)) == u32(data, BLOCK-4)):
                found.setdefault(target, []).append((seq, start, pos, page))
            if flags & 8:
                break
            pos += 16 if flags & 2 else 32
    return {target: max(v) for target, v in found.items()}


def fix_log_tag(raw, desc, pos, page):
    # Keep JBD2 consistent when deliberately breaking the nested extent CRC.
    seed = crc(raw[1024+104:1024+120])
    tag = crc(raw[desc+8:desc+12], seed)
    struct.pack_into(">I", raw, pos+12, crc(raw[page:page+BLOCK], tag))
    end = desc+BLOCK
    struct.pack_into(">I", raw, end-4, 0)
    struct.pack_into(">I", raw, end-4, crc(raw[desc:end], seed))


def faults(exe, raw, number, expected):
    leaves = journal_leaves(raw, number)
    assert len(leaves) == 2, leaves
    target, (_, desc, tag, page) = next(iter(leaves.items()))
    # Present-day metadata is deliberately wrong or unreadable. An authentic
    # older transaction is still sufficient to reconstruct the index.
    buf = bytearray(raw)
    for block in leaves:
        buf[block*BLOCK:(block+1)*BLOCK] = b"!"*BLOCK
    check(exe, bytes(buf), [expected], *JOURNAL)
    check(exe, raw, [expected], *JOURNAL, "--gap", f"{target*BLOCK+18}:7", partial=True)
    # Destruction of a journal copy must not switch to the readable disk copy.
    buf = bytearray(raw)
    buf[page+24] ^= 1
    check(exe, bytes(buf), [], *JOURNAL, partial=True)
    fix_log_tag(buf, desc, tag, page)
    check(exe, bytes(buf), [], *JOURNAL, partial=True)
    check(exe, raw, [], *JOURNAL, "--gap", f"{page+13}:1", partial=True)
    # Even a checksummed page may belong to another logical child.
    buf = bytearray(raw)
    put32(buf, page+12, u32(raw, page+12)+1)
    put32(buf, page+BLOCK-4, crc(buf[page:page+BLOCK-4], inode_seed(buf, number)))
    fix_log_tag(buf, desc, tag, page)
    check(exe, bytes(buf), [], *JOURNAL, partial=True)
    # A present owner of a payload block takes precedence over an old index.
    with tempfile.TemporaryDirectory() as tmp:
        src = Path(tmp)/"test.img"
        src.write_bytes(raw)
        victim = raw.index(expected[7*BLOCK:8*BLOCK])//BLOCK
        tool("debugfs", "-w", "-R", f"setb {victim}", src)
        result = check(exe, src.read_bytes(), [], *JOURNAL, partial=True)
        assert len(result) == 1 and result[0]["readable"] == len(expected)-BLOCK
    print("ET04 live index damage, lost historical data, CRC, wrong child and reallocated payload passed", flush=True)


def verify(exe, case, raw, number, length):
    expected = original(case)
    assert len(expected) == length
    assert u32(raw, inode(raw, number)+4) == 0
    c = check(exe, raw, [expected], *JOURNAL)
    assert len(c) == 1 and c[0]["file"]["key"]["object"] == str(number)
    refs = [e for e in c[0]["evidence"] if e["check"] == "journal index reference"]
    assert len(refs) == {"small": 1, "multi": 2, "indirect": 1, "double": 3, "triple": 3}[case]
    assert any(e["check"] == "historical index" and e["result"] == "resolved" for e in c[0]["evidence"])
    print("ET04", case, length, "bytes", len(refs), "historical pages passed", flush=True)
    if case == "multi":
        check(exe, raw, [expected])
        faults(exe, raw, number, expected)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("requires isolated kernel lab")
    exe = Path(sys.argv[1]).resolve()
    for case in CASES:
        verify(exe, case, *make(case))

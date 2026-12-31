"""Cross-check current allocation independently of the DRE file scanners."""
import hashlib
import os
from pathlib import Path
import re
import sys
import tempfile

from acceptance import cli, run_job
from ext4 import tool
from fat import fixture, get, originals, SEG
from storage import gpt_ext4_disk, storage_job, striped, MIB

BLOCK = 4096
CASES = []


def checked(r, name, start, length, *, member="data"):
    assert not r.get("candidates") and not r.get("receipts") and not r.get("filesystems")
    s, a = r["summary"], r["allocation"]
    assert s["written"] == s["scanned"] == s["delivered"] == 0
    assert a["member"] == member and a["driver"]["name"] == name
    assert (a["offset"], a["length"]) == (start, length)
    pos = start
    counts = dict(free=0, occupied=0, unknown=0, conflict=0)
    for row in a["segments"]:
        assert pos == row["offset"] and row["length"] > 0
        end = pos + row["length"]
        for ref in row.get("references", []):
            ev = a["evidence"][ref]
            assert start <= ev["offset"] <= pos < end <= ev["offset"]+ev["length"] <= start+length
        k = row["allocation"]
        counts["occupied" if k in {"reserved", "used", "shared"} else k] += row["length"]
        pos = end
    assert pos == start + length
    for k, value in counts.items():
        assert a[k+"_bytes"] == value
    assert (a["status"] == "completed") == (s["status"] == "completed")
    CASES.append((name, s["read_bytes"]))
    return a


def inspect(exe, raw, name, start, length, *extra):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        args = ["--driver", name, "--inspect-allocation", f"{start}:{length}",
                "--max-read", 256*MIB if "--allocation-history" in extra else 8*MIB, *extra]
        s, items, bodies = run_job(exe, root, raw, args)
        assert not items and not bodies and not list((root/"out").iterdir())
        r = cli(exe, "query", "--work", root/"work", "--job", s["job_id"])
        assert r["summary"]["read_bytes"] == 2*s["read_bytes"]
        return checked(r, name, start, length)


def as_blocks(a, unit=BLOCK):
    out = []
    for w in a["segments"]:
        assert w["offset"] % unit == w["length"] % unit == 0
        k = w["allocation"]
        out.extend(["used" if k == "reserved" else k] * (w["length"]//unit))
    return out


def ext(exe, root, inspect=inspect):
    path = root/"e.img"
    with path.open("xb") as stream:
        stream.truncate(32*MIB)
    tool("mkfs.ext4", "-Fq", "-b", BLOCK, path)
    original = root/"original"
    original.write_bytes(hashlib.shake_256(b"ext4").digest(27*BLOCK))
    tool("debugfs", "-w", "-R", f"write {original} /test", path)
    info = tool("dumpe2fs", path).decode()
    bit = int(re.search(r"Block bitmap at (\d+)", info)[1])*BLOCK
    free = re.search(r"^  Free blocks: (.*)$", info, re.M)[1]
    raw = path.read_bytes()
    expected = ["used"]*(len(raw)//BLOCK)
    for item in free.split(", "):
        pair = list(map(int, item.split("-")))
        begin, end = pair[0], pair[-1]+1
        expected[begin:end] = ["free"]*(end-begin)
    a = inspect(exe, raw, "ext4", 0, len(raw))
    assert as_blocks(a) == expected
    at = raw.index(original.read_bytes())
    # Even if a payload is missing, its allocation metadata can be known.
    a = inspect(exe, raw, "ext4", at+11, 3*BLOCK-65, "--gap", f"{at}:17")
    assert a["occupied_bytes"] == a["length"]
    a = inspect(exe, raw, "ext4", at-3, 2*BLOCK, "--gap", f"{bit+7}:1")
    assert a["unknown_bytes"] == a["length"] and a["status"] == "partial"
    bad = bytearray(raw)
    bad[bit+7] ^= 1
    a = inspect(exe, bad, "ext4", at, BLOCK)
    assert a["unknown_bytes"] == BLOCK
    assert inspect(exe, raw, "ntfs", 0, BLOCK)["status"] == "not_matched"
    a = inspect(exe, b"*"*73+raw, "ext4", at-13, 219, "--read", f"73:{len(raw)}")
    assert a["occupied_bytes"] == 219
    print("IX02 ext4", len(expected), "blocks vs dumpe2fs, payload gap and invalid bitmaps passed", flush=True)


def layered(exe, inspect=inspect):
    disk, body = gpt_ext4_disk()
    start = disk.index(body)-MIB
    a = inspect(exe, disk, "ext4", start, len(body), "--partition", 1)
    assert a["free_bytes"] == len(body)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        r, bodies = storage_job(exe, root, striped(root, disk, BLOCK, 2),
              ["--partition", 1, "--driver", "ext4", "--inspect-allocation", f"{start}:{len(body)}",
               "--max-read", 256*1024])
        assert not bodies
        b = checked(r, "ext4", start, len(body))
        assert b["segments"] == a["segments"] and b["evidence"] == a["evidence"]
    print("IX02 striped GPT ext4 deleted", len(body), "current free, identical partition-relative answers", flush=True)


def nt(exe, root, inspect=inspect):
    path = root/"n.img"
    with path.open("xb") as stream:
        stream.truncate(48*MIB)
    tool("mkntfs", "-Q", "-F", "-s", 512, "-c", BLOCK, path)
    body = hashlib.shake_256(b"ntfs").digest(97*BLOCK)
    original = root/"nt"
    original.write_bytes(body)
    tool("ntfscp", path, original, "/live")
    raw = path.read_bytes()
    bitmap = tool("ntfscat", "-i", 6, path)
    bits = get(raw, 40, 8)*512//BLOCK
    expected = ["used" if bitmap[i//8] & (1 << (i%8)) else "free" for i in range(bits)]
    a = inspect(exe, raw, "ntfs", 0, bits*BLOCK)
    assert as_blocks(a) == expected
    cluster = int(re.search(rb"^\s+0\s+(\d+)\s+\d+\s*$",
                      tool("ntfscluster", "-I", 6, path), re.M)[1])
    index = raw.index(body)//BLOCK//8+3
    a = inspect(exe, raw, "ntfs", 0, bits*BLOCK, "--gap", f"{cluster*BLOCK+index}:1")
    assert a["unknown_bytes"] == 8*BLOCK
    expected[index*8:index*8+8] = ["unknown"]*8
    assert as_blocks(a) == expected
    print("IX02 NTFS", bits, "clusters vs ntfscat, missing byte restricted to eight clusters", flush=True)


def xfs(exe, root, inspect=inspect):
    path = root/"x.img"
    with path.open("xb") as stream:
        stream.truncate(384*MIB)
    tool("mkfs.xfs", "-fq", "-b", "size=4096", "-d", "agcount=4", path)
    raw = path.read_bytes()
    ag = int.from_bytes(raw[84:88], "big")
    expected = ["used"]*(len(raw)//BLOCK)
    for i in range(4):
        rows = tool("xfs_db", "-r", "-c", f"agf {i}", "-c", "addr bnoroot", "-c", "p recs", path)
        assert b"[startblock,blockcount]" in rows
        for start, count in re.findall(rb"\[(\d+),(\d+)\]", rows):
            begin = i*ag + int(start)
            expected[begin:begin+int(count)] = ["free"]*int(count)
    a = inspect(exe, raw, "xfs", 0, len(raw))
    assert as_blocks(a) == expected
    off = ag*BLOCK + int.from_bytes(raw[102:104],"big")
    a = inspect(exe, raw, "xfs", 0, len(raw), "--gap", f"{off}:1")
    expected[ag:ag*2] = ["unknown"]*ag
    assert as_blocks(a) == expected and a["unknown_bytes"] == ag*BLOCK
    print("IX02 XFS", len(expected), "blocks vs xfs_db BNO trees, AGF loss isolated to group 1", flush=True)


def removable(exe, inspect=inspect):
    raw = fixture("32")
    table = get(raw, 14, 2)*512
    table_size = get(raw, 36, 4)*512
    heap = table+table_size*2
    unit = raw[13]*512
    live = raw.index(originals()["project/pieces.dat"][:4096])
    first = 2+(live-heap)//unit
    deleted = raw.index(SEG[:unit])
    a = inspect(exe, raw, "fat", live+11, unit-43)
    assert a["occupied_bytes"] == unit-43
    assert inspect(exe, raw, "fat", deleted, unit)["free_bytes"] == unit
    damaged = bytearray(raw)
    damaged[table+first*4:table+first*4+4] = bytes(4)
    a = inspect(exe, damaged, "fat", live-1, unit+2)
    assert a["conflict_bytes"] == unit and a["status"] == "partial"
    # The first table by itself says free. The missing entry in the
    # second table must stop that copy from certifying free space.
    a = inspect(exe, damaged, "fat", live, unit,
                "--gap", f"{table+table_size+first*4}:1")
    assert a["unknown_bytes"] == unit
    raw = fixture("exfat")
    unit = 1 << (raw[108]+raw[109])
    heap = get(raw, 88, 4) << raw[108]
    root = heap+(get(raw, 96, 4)-2)*unit
    slot, = [i for i in range(root, root+unit, 32) if raw[i] == 0x81]
    bit = heap+(get(raw, slot+20, 4)-2)*unit
    deleted = raw.index(SEG)
    live = raw.index(originals()["project/pieces.dat"][:4096])
    a = inspect(exe, raw, "exfat", live+13, unit-27)
    assert a["occupied_bytes"] == unit-27
    assert inspect(exe, raw, "exfat", deleted, len(SEG))["free_bytes"] == len(SEG)
    # Avoid the system files when injecting a gap into just one bitmap byte.
    index = (deleted-heap)//unit//8
    assert index > 0
    start = heap+(index-1)*8*unit
    a = inspect(exe, raw, "exfat", start, 24*unit, "--gap", f"{bit+index}:1")
    assert a["unknown_bytes"] == 8*unit, a
    print("IX02 FAT32 and exFAT live/deleted positions, conflicting copies and one bitmap byte passed", flush=True)


def main(exe):
    if os.getenv("DRE_REMOTE_LAB") != "1" or not __debug__:
        raise SystemExit("run on the remote lab with assertions enabled")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        ext(exe, root)
        layered(exe)
        nt(exe, root)
        xfs(exe, root)
    if os.getenv("DRE_PRIVATE_MOUNT") == "1":
        removable(exe)
    print("IX02", len(CASES), "independent allocation jobs, maximum metadata read", max(n for _, n in CASES), flush=True)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())

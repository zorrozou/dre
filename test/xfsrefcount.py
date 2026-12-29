"""XF03. XFS allocation checks with two or three writers sharing file blocks."""
from collections import Counter, defaultdict
from hashlib import shake_256, sha256
from pathlib import Path
import re
import struct
import sys
from tempfile import TemporaryDirectory

from allocation import checked
from extmeta import crc
from xfsdatareleased import xfs_info
from xfsdevices import create, require_lab, spec, trial, write_at

CHUNK = 4096
MODES = {"refsmall": 20, "refdeep": 896, "ref1k": 448}


def inspect(exe, root, doc, start, size):
    report, bodies = trial(exe, root, doc, "--inspect-allocation", f"{start}:{size}")
    assert not bodies
    return checked(report, "xfs", start, size)


def originals(root, unit, count):
    # Independent pre-unmount FIEMAP and source data. Do not infer
    # sharing from equal bytes or derive target offsets from DRE.
    content = shake_256(b"base").digest(count*CHUNK)
    expected = {}
    for name in ("source", "twin", "third"):
        body = bytearray(content)
        if name != "source":
            for i in range(count):
                if i % 2 or (name == "third" and i%4 == 2):
                    body[i*CHUNK:(i+1)*CHUNK] = shake_256(f"{name}-{i}".encode()).digest(CHUNK)
        expected[name] = bytes(body)
    owners = defaultdict(set)
    shared = Counter()
    cursor = Counter()
    last = set()
    ids = {}
    with (root/"image").open("rb") as stream:
        for line in (root/"shares").read_text().splitlines():
            tag, name, *fields = line.split()
            number, off, pos, length, flags = map(int, fields)
            assert tag == "DRE_SHARED" and name in expected and name not in last
            assert ids.setdefault(number, name) == name
            assert off == cursor[name] and off%unit == pos%unit == length%unit == 0
            assert not flags & ~0x2001 and length > 0
            stream.seek(pos)
            assert stream.read(length) == expected[name][off:off+length]
            for physical in range(pos, pos+length, unit):
                assert name not in owners[physical]
                owners[physical].add(name)
                shared[physical] += int(bool(flags & 0x2000))
            cursor[name] += length
            if flags & 1:
                last.add(name)
    assert last == set(expected) and len(ids) == 3
    assert cursor == {key: count*CHUNK for key in expected}
    for pos, files in owners.items():
        assert shared[pos] == (len(files) if len(files) > 1 else 0)
    assert sum(unit for files in owners.values() if len(files)==3) == count*CHUNK//4
    assert sum(unit for files in owners.values() if len(files)==2) == count*CHUNK//4
    return owners, {k: expected[v] for k,v in ids.items()}


def headers(image):
    data = xfs_info(image, "sb 0", "p blocksize sectsize agblocks", "agf 0", "p")
    nums = dict((k,int(v)) for k,v in re.findall(r"^(\w+) = (\d+)$", data, re.M))
    return nums["blocksize"], nums["sectsize"], nums["agblocks"], nums["refcntroot"], nums["refcntlevel"], nums["refcntblocks"]


def by_tree(image, unit, depth, pages):
    assert depth in (1,2)
    leaf = ["agf 0", "addr refcntroot"]
    leaves = [leaf]
    if depth == 2:
        root = xfs_info(image, *leaf, "p numrecs")
        n = int(re.search(r"numrecs = (\d+)", root)[1])
        assert n >= 2 and pages == n+1
        leaves = [[*leaf, f"addr ptrs[{i}]"] for i in range(1,n+1)]
    result = {}
    for commands in leaves:
        body = xfs_info(image, *commands, "p recs")
        assert "[startblock,blockcount,refcount,cowflag]" in body, body[:170]
        rows = re.findall(r"^\d+:\[(\d+),(\d+),(\d+),0\]", body, re.M)
        assert rows
        for start, count, refs in rows:
            for i in range(int(start), int(start)+int(count)):
                assert i*unit not in result
                result[i*unit] = int(refs)
    return result


def live(exe, root, doc, truth, partial=False):
    report, data = trial(exe, root, doc, "--include-live")
    assert len(set(data)) == len(data) == len(truth)
    objects = {c["id"]: c["file"] for c in report["candidates"]}
    assert len(objects) == len(truth)
    for rec, body in zip(report["receipts"], data, strict=True):
        obj = objects.pop(rec["candidate_id"])
        assert truth[int(obj["key"]["object"])] == body
        assert rec["verified"] and rec["sha256"] == sha256(body).hexdigest()
    issues = report["filesystems"][0].get("issues", [])
    assert any(row["check"] == "XFS reference counts" for row in issues) == partial
    return sum(map(len, data))


def read_at(path, at, n):
    with path.open("rb") as f:
        f.seek(at)
        data = bytearray(f.read(n))
    assert len(data)==n
    return data


def reseal(page, pos=52):
    page[pos:pos+4] = bytes(4)
    struct.pack_into("<I", page, pos, crc(page)^0xffffffff)


def faults(exe, root, mode, truth, target):
    image, doc = root/"image", spec(root,None)
    unit, sector, stride, origin, depth, pages = headers(image)
    root_at = origin*unit
    page = read_at(image, root_at, unit)
    assert page[:4] == b"R3FC"
    entries = struct.unpack_from(">H",page,6)[0]
    cap = (unit-56)//8
    if depth==1:
        leaf_at = root_at
    else:
        leaf_at = unit*struct.unpack_from(">I",page,56+4*(cap+entries-1))[0]
    leaf = read_at(image, leaf_at, unit)
    assert leaf[:6] == b"R3FC\x00\x00"
    header = read_at(image,sector,sector)
    free = xfs_info(image, "freesp -d")
    def free_in(group):
        return max((int(a)+int(n)-2+group*stride)*unit
                   for g,a,n in re.findall(r"^\s*(\d+)\s+(\d+)\s+(\d+)\s*$",free,re.M)
                   if int(g)==group and int(n)>=2)
    own, other = free_in(0), free_in(1)
    assert inspect(exe,root,doc,own,unit)["free_bytes"] == unit
    def unknown(variant):
        a = inspect(exe,root,variant,own,unit)
        assert a["status"]=="partial" and a["unknown_bytes"]==unit and not a["free_bytes"]
        assert any("reference count tree unavailable" in r["source"] for r in a["evidence"])
    incomplete = spec(root,None)
    incomplete["members"][0]["gaps"] = [dict(offset=leaf_at+57,length=1)]
    unknown(incomplete)
    occupied = inspect(exe,root,incomplete,target,unit)
    assert occupied["status"]=="partial" and occupied["occupied_bytes"]==unit
    assert not any(item["kind"] == "shared" for item in occupied["evidence"])
    unaffected = inspect(exe,root,incomplete,other,unit)
    assert unaffected["status"]=="completed" and unaffected["free_bytes"]==unit
    assert live(exe,root,incomplete,truth,True)==sum(map(len,truth.values()))

    cases = [(leaf_at,leaf,52,None), (leaf_at,leaf,0,52), (leaf_at,leaf,23,52),
             (leaf_at,leaf,32,52), (leaf_at,leaf,51,52), (leaf_at,leaf,11,52),
             (leaf_at,leaf,15,52), (sector,header,87,216)]
    if depth>1:
        cases.extend(((root_at,page,59,52),(root_at,page,56+cap*4+3,52)))
    for at,raw,off,pos in cases:
        b = bytearray(raw)
        b[off] ^= 1
        if pos is not None:
            reseal(b,pos)
        try:
            write_at(image,at,b)
            unknown(doc)
        finally:
            write_at(image,at,raw)
    last=56+12*(struct.unpack_from(">H",leaf,6)[0]-1)
    for start,length,count in ((1,0,2),(own//unit,1,1),(own//unit|1<<31,1,2),(stride-1,2,3)):
        b=bytearray(leaf)
        struct.pack_into(">III",b,last,start,length,count)
        reseal(b)
        try:
            write_at(image,leaf_at,b)
            unknown(doc)
        finally:
            write_at(image,leaf_at,leaf)
    b=bytearray(leaf)
    struct.pack_into(">III",b,last,own//unit,1,2)
    reseal(b)
    try:
        write_at(image,leaf_at,b)
        conflict = inspect(exe,root,doc,own,unit)
        assert conflict["status"]=="partial" and conflict["conflict_bytes"]==unit
        want={"free","shared"}
        if mode=="refdeep":
            want.add("unknown")
            assert any("sharing mismatch" in v["source"] for v in conflict["evidence"])
        assert {v["kind"] for v in conflict["evidence"]}==want
    finally:
        write_at(image,leaf_at,leaf)
    assert inspect(exe,root,doc,own,unit)["free_bytes"]==unit
    print("XF03a faults",mode,len(cases)+4,1,1,3,flush=True)


def removed(exe, root, previous=None):
    create(root, "refremoved")
    image, doc = root/"image", spec(root,None)
    unit, _, _, tree, depth, pages = headers(image)
    assert (unit,depth,pages)==(4096,1,1)
    owners, truth = originals(root,unit,20)
    gone = [line.split() for line in (root/"shares").read_text().splitlines()
            if line.startswith("DRE_SHARED source ")]
    number = int(gone[0][2])
    original = truth.pop(number)
    source = {int(row[3]):int(row[4]) for row in gone}
    assert len(source)==20 and set(source)==set(range(0,20*unit,unit))
    shared = {pos:len(names-{"source"}) for pos,names in owners.items() if len(names-{"source"})>1}
    assert len(shared)==5 and by_tree(image,unit,depth,pages)==shared
    offsets=list(range(unit,len(original),2*unit))
    def parts(binary, variant, keep):
        report,bodies=trial(binary,root,variant,"--allow-partial")
        assert len(bodies)==len(keep)
        if not keep:
            assert not report["summary"]["written"] and report["summary"]["status"]=="partial"
            return
        candidate,=report["candidates"]
        assert int(candidate["file"]["key"]["object"])==number and candidate["grade"]=="partial"
        assert candidate["readable"]==len(keep)*unit
        for rec,body,off in zip(report["receipts"],bodies,keep,strict=True):
            assert rec["logical"]==dict(offset=off,length=unit)
            assert body==original[off:off+unit]
            assert rec["verified"] and rec["sha256"]==sha256(body).hexdigest()
    if previous:
        parts(previous,doc,offsets)
    parts(exe,doc,offsets)
    # Only one input byte is unavailable. The complete ownership tree
    # can no longer be checked. Independent allocated data still reads.
    gap=spec(root,None)
    gap["members"][0]["gaps"]=[dict(offset=tree*unit+61,length=1)]
    parts(exe,gap,[])
    report,kept=trial(exe,root,gap,"--include-live")
    assert sorted(kept)==sorted(truth.values())
    # Keep a valid shape and checksum, but place the last ownership
    # record in one currently free block at the end of the deleted file.
    pos=source[offsets[-1]]
    page=read_at(image,tree*unit,unit)
    assert pos>max(shared)
    for kind,count,flag in (("shared",2,0),("used",1,1<<31)):
        b=bytearray(page)
        struct.pack_into(">III",b,56+4*12,pos//unit|flag,1,count)
        reseal(b)
        try:
            write_at(image,tree*unit,b)
            parts(exe,doc,offsets[:-1])
            info=inspect(exe,root,doc,pos,unit)
            assert info["conflict_bytes"]==unit and {row["kind"] for row in info["evidence"]}=={"free",kind}
        finally:
            write_at(image,tree*unit,page)
    parts(exe,doc,offsets)
    print("XF03a deleted",len(offsets),len(offsets)*unit,9,9,0,len(kept),int(bool(previous)),flush=True)


def check(exe, root, mode, previous):
    create(root, mode)
    image, doc = root/"image", spec(root, None)
    unit, sector, stride, origin, depth, pages = headers(image)
    assert depth == (1 if mode=="refsmall" else 2)
    owners, truth = originals(root, unit, MODES[mode])
    wanted = {p:len(v) for p,v in owners.items() if len(v)>1}
    assert by_tree(image, unit, depth, pages) == wanted
    start, stop = min(owners), max(owners)+unit
    if previous:
        old = inspect(previous, root, doc, start, stop-start)
        assert old["driver"]["version"] == "14"
        assert not any(row["allocation"] == "shared" for row in old["segments"])
        print("XF03a previous", mode, 0, live(previous, root, doc, truth), flush=True)
    result = inspect(exe, root, doc, start, stop-start)
    assert result["status"] == "completed" and not result["unknown_bytes"]
    actual = {}
    for row in result["segments"]:
        if row["allocation"] != "shared":
            continue
        claims = [result["evidence"][i] for i in row["references"]]
        origin_text, = [item["source"] for item in claims if item["kind"]=="shared"]
        refs = int(re.fullmatch(r"XFS AG 0 refcount (\d+)", origin_text)[1])
        assert any(v["kind"] == "used" for v in claims)
        for i in range(row["offset"], row["offset"]+row["length"], unit):
            assert i not in actual
            actual[i] = refs
    assert actual == wanted
    cut = inspect(exe, root, doc, min(wanted)+73, 157)
    first, = cut["segments"]
    assert first["allocation"] == "shared" and first["length"] == 157
    size = live(exe, root, doc, truth)
    split = Counter(actual.values())
    print("XF03a refs", mode, unit, sector, depth, pages, split[2]*unit, split[3]*unit, size, flush=True)
    faults(exe, root, mode, truth, min(wanted))


if __name__ == "__main__":
    require_lab()
    for mode in MODES:
        with TemporaryDirectory() as tmp:
            check(Path(sys.argv[1]).resolve(strict=True), Path(tmp), mode,
                  Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None)
    with TemporaryDirectory() as tmp:
        removed(Path(sys.argv[1]).resolve(strict=True), Path(tmp),
                Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None)

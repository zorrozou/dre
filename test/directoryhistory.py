"""ET08e. Check names only through paired journal commits on lab images."""
import os
from pathlib import Path
import struct
import sys

from directory import changed, exercise, identity, make
from extmeta import crc, fix_inode, inode, inode_seed, put16, put32, u16, u32
from historical import fix_log_tag, physical_pages

HISTORY = "--directory-history"


def check(exe, raw, truth, kind, size):
    current, _ = exercise(exe, raw)
    r, (stats, tree) = exercise(exe, raw, HISTORY, retry=True, browse=True)
    if kind == "legacy":
        assert identity(r) == identity(current) and not any(p.get("journal") for p in r["pages"])
        assert r["status"] == "partial" and r["issues"] and stats["generated"] == 2
        print("ET08e", size, kind, "no historical names without checksums", flush=True)
        return
    extra = {("11", "2", b"lost+found")}
    # The case is specifically about adjacent, recoverable parent versions.
    # Include a minimal transaction trace if the kernel splits this write.
    if r["status"] != "completed":
        mapping, commits = records(raw, size)
        roots = {p["offset"]//size for p in current["pages"] if p["kind"] == "root" and p["state"] == "active"}
        versions = {b: sorted(seq for seq, block in mapping if block == b) for b in sorted(roots)}
        raise AssertionError((size, kind, sorted(commits), versions, r.get("issues")))
    assert identity(r) == truth | extra
    assert not stats["generated"] and not stats["detached"]
    assert stats["distinct_names"] == len(truth)+1
    assert len([p for p in r["pages"] if p.get("journal")]) == 2
    assert stats["file_names"] == 7+500*(kind=="indexed")
    observed = {x["display_path"] for x in tree}
    assert {"gone/once", "gone/old-link", "kept/former/nested/旧文件.txt", "kept/former/empty"} <= observed
    if kind == "indexed":
        assert all("big/known-%04d-data.bin" % i in observed for i in range(500))
    locations = physical_pages(raw)
    inode_size = u16(raw, 1024+88)
    added = set()
    for v in r["entries"]:
        p = r["pages"][v["page"]]
        if not p.get("journal"):
            assert not v.get("release")
            continue
        j = p["journal"]
        home = r["pages"][j["home_page"]]
        assert p["state"] == home["state"] == "active"
        assert p["generation"] == home["generation"] and p["owner"] == home["owner"]
        assert j["release_sequence"] == (j["sequence"]+1) % (1<<32)
        assert locations[j["log_block"]]*size == p["offset"]
        before, after = p["offset"], j["after_offset"]
        assert after//size in locations and before != after
        assert raw[after:after+size] == raw[home["offset"]:home["offset"]+size]
        x = v["release"]
        child = r["pages"][x["root_page"]]
        assert child["state"] == "released" and child["parent"] == home["owner"]
        assert v["kind"] == "directory" and v["target"] == "deleted" and v["evidence"] == "journal"
        start = v["offset"]
        number = u32(raw, start)
        assert child["owner"] == v["object"] == str(number)
        name = bytes.fromhex(v["name_hex"])
        assert name == raw[start+8:start+8+raw[start+6]]
        old, dead, now = x["before_record"], x["after_record"], inode(raw, number)
        assert old//size in locations and dead//size in locations and old != dead
        assert raw[now:now+inode_size] == raw[dead:dead+inode_size]
        assert u16(raw, old+26) >= 2 and not u32(raw, old+20)
        assert u16(raw, dead+26) == 0 and u32(raw, dead+20) != 0
        assert str(u32(raw, old+100)) == str(u32(raw, dead+100)) == child["generation"]
        assert u32(raw, old+60)*size == child["offset"]
        added.add((v["object"], home["owner"], name))
    assert added == truth-identity(current)
    private, _ = exercise(exe, raw, HISTORY, live=False)
    assert all(x["target"] == "deleted" for x in private["entries"])
    assert identity(private) == {x for x in truth if x[2] not in (b"visible.dat", b"old-link", b"kept")}
    print("ET08e",size,kind,"prior names",len(added),"of",len(truth),"relations, all matched",flush=True)
    return current, r

def records(raw, size=4096):
    mapping, commits = {}, {}
    pages = physical_pages(raw)
    for idx, block in enumerate(pages):
        desc = block*size
        magic, typ, seq = struct.unpack_from(">III", raw, desc)
        if magic != 0xc03b3998:
            continue
        if typ == 2:
            commits[seq] = desc
        if typ != 1:
            continue
        pos = desc+12
        while True:
            target, flags, hi, value = struct.unpack_from(">IIII", raw, pos)
            assert not hi and not flags&1
            idx += 1
            mapping[seq, target] = desc, pos, pages[idx]*size
            if flags & 8:
                break
            pos += 16 if flags&2 else 32
    return mapping, commits


def fix_record(buf, no, at):
    size = u16(buf, 1024+88)
    assert size >= 152
    put16(buf, at+124, 0)
    put16(buf, at+130, 0)
    checksum = crc(buf[at:at+size], inode_seed(buf, no))
    put16(buf, at+124, checksum & 65535)
    put16(buf, at+130, checksum >> 16)


def faults(exe, raw, current, report):
    mapping, commits = records(raw)
    named = {v["display"]:v for v in report["entries"] if v.get("release")}
    gone, big = named["gone"], named["big"]
    root_page = report["pages"][gone["page"]]
    home = report["pages"][root_page["journal"]["home_page"]]
    number = int(gone["object"])
    current_at = inode(raw, number)
    before = root_page["journal"]["sequence"]
    after = root_page["journal"]["release_sequence"]
    child = report["pages"][gone["release"]["root_page"]]
    parent = int(home["owner"])
    parent_at = inode(raw, parent)
    size = 4096
    seen = []

    def check_bad(label, buf, blocked, *opts):
        r, _ = exercise(exe, buf, HISTORY, *opts)
        assert r["status"]=="partial", (label, r.get("issues"))
        assert identity(current) <= identity(r) <= identity(report), label
        withheld = {v[2] for v in identity(report)-identity(r)}
        assert withheld == set(blocked), (label, withheld, r.get("issues"))
        seen.append(label)

    every = {b"gone", b"big", b"former"}
    both = {b"gone", b"big"}
    for seq in (before,after):
        check_bad("commit "+str(seq),changed(raw, commits[seq]+16),every)
    check_bad("journal gap",raw,every,"--gap",f"{gone['offset']+8}:1")
    check_bad("journal page",changed(raw, gone["offset"]+8),every)
    check_bad("after page",changed(raw, root_page["journal"]["after_offset"]+20),every)
    for label in ("duplicate","separator","span","bad-parent","parent-tail"):
        buf=bytearray(raw)
        desc, tag, page = mapping[before,home["offset"]//size]
        assert page==root_page["offset"]
        if label=="duplicate":
            put32(buf,big["offset"],number)
        elif label=="separator":
            buf[gone["offset"]+8]=ord("/")
        elif label=="span":
            put16(buf,gone["offset"]+4,0)
        elif label=="bad-parent":
            put32(buf,page+12,number)
        else:
            buf[page+size-2] ^= 1
        if label!="parent-tail":
            put32(buf,page+size-4,crc(buf[page:page+size-12],inode_seed(raw,parent)))
        fix_log_tag(buf,desc,tag,page)
        check_bad(label,buf,both)
    # Journal tags and inode checksums remain valid in the following cases.
    for label, no, target, seq, off, blocked in [
            ("child-birth",number,current_at,before,144,{b"gone"}),
            ("child-mapping",number,current_at,before,60,{b"gone"}),
            ("child-lifetime",number,current_at,after,20,{b"gone"}),
            ("parent-birth",parent,parent_at,before,144,both),
            ("parent-mapping",parent,parent_at,before,60,both),
            ("parent-lifetime",parent,parent_at,after,144,both)]:
        buf=bytearray(raw)
        desc, tag, page = mapping[seq,target//size]
        at = page+target%size
        buf[at+off] ^= 1
        fix_record(buf,no,at)
        fix_log_tag(buf,desc,tag,page)
        check_bad(label,buf,blocked)
    buf=bytearray(raw)
    desc,tag,page = mapping[before,child["offset"]//size]
    put32(buf,page+12,number)
    put32(buf,page+size-4,crc(buf[page:page+size-12],inode_seed(raw,number)))
    fix_log_tag(buf,desc,tag,page)
    check_bad("child dots",buf,{b"gone"})
    buf=bytearray(raw)
    buf[current_at+144]^=1
    fix_inode(buf,number)
    check_bad("current lifetime",buf,{b"gone"})
    for seq in (before,after):
        buf=bytearray(raw)
        target=u32(raw,size+4)
        desc,tag,page=mapping[seq,target]
        buf[page+(number-1)//8]^=1<<((number-1)%8)
        fix_log_tag(buf,desc,tag,page)
        check_bad("inode map "+str(seq),buf,every)
    print("ET08e",len(seen),"missing or inconsistent witnesses, surviving relationships unchanged",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("DRE_PRIVATE_MOUNT")=="1" and os.getuid()!=0
    exe=Path(sys.argv[1]).resolve()
    for bs in (1024,2048,4096):
        for k in ("small","legacy","indexed"):
            image, reference = make(bs,k)
            result=check(exe,image,reference,k,bs)
    base, observed = result
    faults(exe,image,base,observed)
    striped,_=exercise(exe,image,HISTORY,members=True,retry=True)
    assert striped==observed
    print("ET08e four members match direct history, including evidence locations")

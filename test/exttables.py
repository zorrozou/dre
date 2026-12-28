"""Recover damaged primary ext4 group descriptors, never write them back."""
import json
import os
from pathlib import Path
import struct
import sys
import tempfile

from acceptance import cli, digest
from ext4 import kernel_image
from extbackup import KINDS, WANT, baseline, positions, recovery
from extmeta import block_size, crc, inode, put16, put32, seed, u16, u32
from indexed import deny
from selectfiles import Job
from xfsdevices import require_lab, write_at

MODE = ("--method", "backup-gdt")
LABEL = "ext4 group table recovery"


def layout(image):
    b = block_size(image)
    sb = image[1024:2048]
    count = (u32(sb,4)-u32(sb,20)-1)//u32(sb,32)+1
    width = max(32,u16(sb,254))
    return b, (1+u32(sb,20))*b, count, width


def fields(data, at, i, width, initial):
    row = bytearray(data[at+i*width:at+(i+1)*width])
    stored = u16(row,30)
    put16(row,30,0)
    assert crc(struct.pack("<I",i)+row, initial)&65535 == stored
    def address(off):
        return u32(row,off) + (u32(row,off+32)<<32 if width==64 else 0)
    def check(off):
        return u16(row,off) + (u16(row,off+32)<<16 if width==64 else 0)
    return (i, address(0), address(4), address(8), u16(row,18), check(24), check(26))


def table(raw, at):
    _,_,n,w = layout(raw)
    initial = seed(raw)
    return [fields(raw,at,i,w,initial) for i in range(n)]


def fingerprint(rows):
    return digest("".join("/".join(map(str,x))+"\n" for x in rows).encode())


def test(exe, kind):
    img = kernel_image("ext4-"+kind)
    b,at,n,w = layout(img)
    main = table(img,at)
    assert w == (32 if kind=="narrow" else 64)
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp)/"original"
        path.write_bytes(img)
        path.chmod(0o400)
        groups = positions(path,b)
        copies = [table(img,offset+b) for _,offset in groups]
        assert len(groups)>=2 and all(x==copies[0] for x in copies)
        changed = [a[0] for a,c in zip(main,copies[0]) if a!=c]
        assert changed and all(a[:4]==c[:4] for a,c in zip(main,copies[0]))
    broken = img[:at]+bytes(n*w)+img[at+n*w:]
    for present in (True,False):
        raw = broken if present else broken[:1024]+bytes(1024)+broken[2048:]
        directory = os.getenv("DRE_EVIDENCE") if os.getenv("DRE_PROBE_REFERENCE") else None
        with tempfile.TemporaryDirectory(dir=directory) as tmp:
            root = Path(tmp)
            job = Job(exe,root,"ext4",raw)
            baseline(root/"source",groups,img[1024:2048])
            report,files = job.run(*MODE,"--include-live")
            [fs] = report["filesystems"]
            assert sorted(files)==sorted(WANT),(kind,present,list(map(len,files)),str(fs)[:1100])
            assert report["summary"]["status"]=="partial" and len(report["candidates"])==4
            assert fs["probe"]["volume_id"]==img[1128:1144].hex()
            assert ("primary state clean" if present else "primary state unknown") in fs["probe"]["reason"]
            [proof] = [item for item in fs["issues"] if item["check"]==LABEL]
            text = proof["reason"]
            assert proof["result"]=="corroborated" and text.endswith(fingerprint(main)), (text,main)
            assert f"{n}/{n} descriptors recovered from {len(groups)} backup tables" in text
            assert "0 unavailable bitmaps" in text and "@" in text
            assert sum(x["file"]["status"]=="deleted" for x in report["candidates"])==3
            for x in report["candidates"]:
                assert proof in x["file"]["evidence"]
                assert any(y["check"]=="ext4 backup geometry" for y in x["file"]["evidence"])
                if x["file"]["status"]=="deleted":
                    assert x["version"].startswith("jbd2-") and not any(a["proven"] for a in x["file"].get("links") or [])
            _,scoped = job.run(*MODE,"--include-live","--directory","project")
            assert scoped==[b"live"]
            # An existing method must not silently switch to reassembly.
            _,old = job.run("--method","normal" if present else "backup","--include-live")
            assert not old
            assert (root/"source").read_bytes()==raw and (root/"source").stat().st_mode&0o777==0o400
            print("ET06b",kind,"header",present,"width",w,"stale",changed,len(files),sum(map(len,files)),
                  "bytes",text.split(", page@")[0],flush=True)
    return img, broken, groups


def upgrade(exe,previous,image,before="12"):
    # Both released and new binaries understand the original backup method.
    raw = image[:1024]+bytes(1024)+image[2048:]
    flags = ["--method","backup","--include-live"]
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(previous,root,"ext4",raw)
        keys, versions = [], []
        for owner,other,version in ((previous,exe,before),(exe,previous,"16")):
            j.exe = owner
            report,_ = j.run(*flags,"--list-only","--save-index")
            versions.append(report["filesystems"][0]["driver"]["version"])
            assert versions[-1] == version
            key = report["summary"]["index_id"]
            keys.append(key)
            j.exe = other
            cli(other,"resume","--plan",root/"plan","--approve",report["summary"]["job_id"],fail=True)
            deny(j,*flags,"--from-index",key)
            assert not list(j.out.iterdir())
        assert keys[0]!=keys[1]
        for owner,key in zip((previous,exe),keys):
            j.exe = owner
            report,bodies = j.run(*flags,"--from-index",key)
            assert report["summary"]["reused_index"]==key and sorted(bodies)==sorted(WANT)
        deny(j,*MODE,"--include-live","--from-index",keys[1])
        assert (root/"source").read_bytes()==raw
        print(f"ET06b v{versions[0]}/v{versions[1]} reject foreign plans and indexes both ways, own indexes recover originals",flush=True)


def faults(exe,image,broken,groups):
    b,at,n,w = layout(image)
    assert (b,at,n,w)==(4096,4096,12,64)
    tables = [off+b for _,off in groups]
    assert len(tables)==5
    journal = image.index(bytes.fromhex("c03b399800000004"))
    logpage = image.index(image[at:at+n*w],journal+b)
    assert logpage%b==0
    jg = journal//b//u32(image,1024+32)
    rootmap = b*u32(image,at+4)
    jmap = b*u32(image,at+jg*w)
    def change(t,i,off,val=None):
        pos = t+i*w
        row = bytearray(image[pos:pos+w])
        if val is None:
            row[off] ^= 1
        else:
            put32(row,off,val)
        put16(row,30,0)
        put16(row,30,crc(struct.pack("<I",i)+row,seed(image))&65535)
        return pos,row
    def flip(pos):
        return pos,bytes([image[pos]^1])
    def header(off):
        sb = bytearray(image[1024:2048])
        sb[off] ^= 1
        put32(sb,1020,crc(sb[:1020]))
        return 1024,sb
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        path = root/"disk"
        path.write_bytes(broken)
        path.chmod(0o400)
        cases = 0
        def check(why, count=0, edits=(), gaps=()):
            nonlocal cases
            member = dict(id="disk", path=str(path), gaps=[dict(offset=x,length=1) for x in sorted(gaps)])
            manifest = root/"view"
            manifest.write_text(json.dumps(dict(members=[member],views=[],target="disk")))
            for pos,data in edits:
                write_at(path,pos,data)
            try:
                with tempfile.TemporaryDirectory(dir=root) as temp:
                    plan = root/"plan"
                    p = cli(exe,"plan","--storage",manifest,"--driver","ext4","--work",temp,"--list-only","--include-live",*MODE)
                    plan.write_text(json.dumps(p))
                    s = cli(exe,"run","--plan",plan,"--approve",p["id"])
                    report = cli(exe,"query","--work",temp,"--job",p["id"])
                    assert not s["written"] and not report.get("receipts")
                    got = len(report.get("candidates") or [])
                    evidence = str(report["filesystems"])
                    assert got==count and why in evidence,(cases,why,count,got,evidence[:1400])
                    cases += 1
            finally:
                for pos,data in edits:
                    write_at(path,pos,broken[pos:pos+len(data)])
        intact = [(at,image[at:at+n*w])]
        check("primary descriptors are intact",edits=intact)
        check("1/12 descriptors recovered",4,intact,[at+7*w+26])
        check("1/12 descriptors recovered",4,[(at+w,image[at+w:at+n*w])])
        check("12/12 descriptors recovered",4,gaps=[at+7*w+26])
        check("12/12 descriptors recovered",4,edits=[flip(t+30) for t in tables[:3]])
        check("12/12 descriptors recovered",4,gaps=[t+33 for t in tables[:3]])
        check("fewer than two checksummed copies",gaps=[t+33 for t in tables[:4]])
        check("fewer than two checksummed copies",edits=[flip(t+30) for t in tables[:4]])
        check("conflicting descriptor locations",edits=[change(tables[-1],0,8,2000)])
        check("conflicting descriptor locations",edits=[change(tables[-1],0,8,2000)],gaps=[tables[-1]+w+7])
        check("conflicting descriptor locations",edits=[change(at,1,8,2000)])
        check("checksummed invalid group",edits=[change(tables[0],0,4,0)])
        check("conflicting backup bitmap evidence",edits=[change(tables[0],0,26)])
        check("unsupported flags",edits=[change(tables[0],0,19)])
        check("overlapping",edits=[change(t,1,8,u32(image,at+8)) for t in tables])
        check("overlapping",edits=[change(t,0,0,tables[1]//b) for t in tables])
        check("overlapping",edits=[change(t,0,0,2) for t in tables])
        check("invalid or conflicting journal descriptor",edits=[change(t,0,0,2500) for t in tables])
        check("geometries conflict",edits=[header(104)])
        check("not a supported clean",edits=[header(58)])
        check("primary state unknown",4,edits=[flip(2044)])
        check("primary state unknown",4,gaps=[1048])
        check("allocation is not verified",edits=[flip(rootmap)])
        check("allocation is not verified",gaps=[rootmap+2])
        check("cannot establish journal",edits=[flip(inode(image,8)+124)])
        check("incomplete or unanchored",edits=[flip(logpage+1)])
        check("cannot establish journal",gaps=[logpage+100])
        sb = bytearray(image[journal:journal+1024])
        sb[88:92] = bytes(4)
        sb[252:256] = bytes(4)
        struct.pack_into(">I",sb,252,crc(sb))
        check("incomplete or unanchored",edits=[(journal,sb)])
        # Stale journal-group bitmap checksums may locate JBD2 metadata, but
        # the final view can only be authorized by the verified current map.
        check("0 unavailable bitmaps",4,edits=[change(t,jg,24) for t in tables])
        check("inconsistent internal journal",edits=[flip(jmap)])
        check("inconsistent internal journal",gaps=[jmap+1])
        # A single bad bitmap in a disjoint group does not suppress the
        # root or journal. Never use the failed bitmap as free space.
        spare = 3
        sparemap = b*u32(image,at+spare*w)
        assert spare!=jg and not u16(image,at+spare*w+18)&2
        check("unconfirmed group 3 bitmap flag 2",4,edits=[flip(sparemap)])
        check("1 unavailable bitmaps",4,gaps=[sparemap+5])
        assert path.read_bytes()==broken
        print("ET06b",cases,"row, replica, geometry, bitmap, journal and gap cases passed",flush=True)


def run(exe):
    require_lab()
    for name in ("narrow",)+KINDS:
        image,broken,groups = test(exe,name)
    faults(exe,image,broken,groups)
    if os.getenv("DRE_BEFORE_GDT_RECOVERY"):
        upgrade(exe,Path(os.environ["DRE_BEFORE_GDT_RECOVERY"]).resolve(),image)
    if os.getenv("DRE_BEFORE_TERMINAL"):
        upgrade(exe,Path(os.environ["DRE_BEFORE_TERMINAL"]).resolve(),image,"13")
    if os.getenv("DRE_BEFORE_FAST_HISTORY"):
        upgrade(exe,Path(os.environ["DRE_BEFORE_FAST_HISTORY"]).resolve(),image,"14")
    recovery(exe,broken,Path(os.environ["DRE_RESTART_TEST"]),MODE)


if __name__=="__main__":
    run(Path(sys.argv[1]).resolve())

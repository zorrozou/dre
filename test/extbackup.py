"""Secondary ext4 headers, real deletions and independently verified positions."""
from pathlib import Path
import json
import os
import struct
import subprocess
import sys
import tempfile
import uuid

from acceptance import cli,digest
from ext4 import kernel_image,tool
from extmeta import u16,u32,put16,put32,crc,inode,inode_seed,block_size
from restart import Job,compare
from selectfiles import Job as Pick
from xfsdevices import write_at,require_lab
from storage import striped

MODE=("--method","backup")
REPORT=b"DRE-kernel-data\n"*8192+b"EndOfRecord"
LOST=[REPORT,b"",b"abc"]
WANT=LOST+[b"live"]
KINDS=("sparse1","sparse2","ends","seed","all","sparse4")


def baseline(source,groups,main):
    if not os.environ.get("DRE_PROBE_REFERENCE"):
        return
    out=source.parent/"evidence"
    out.mkdir()
    before=digest(source.read_bytes())
    p=subprocess.run([os.environ["DRE_RUNNER"],os.environ["DRE_OLD"],"--probe-backups",out,source],
                     capture_output=True,timeout=120,check=True)
    assert digest(source.read_bytes())==before and source.stat().st_mode&0o777==0o400
    doc=json.loads(p.stdout)
    assert doc["complete"] and doc["scan_start"]==0 and doc["scan_end"]==source.stat().st_size
    [c]=doc["candidates"]
    assert c["status"]=="supported" and c["uuid"]==str(uuid.UUID(bytes=bytes(main[104:120])))
    b=c["block_size"]
    assert b==1024<<u32(main,24)
    assert c["blocks_count"]==u32(main,4) and c["first_data_block"]==u32(main,20)
    assert c["inodes_count"]==u32(main,0) and c["inodes_per_group"]==u32(main,40)
    assert c["blocks_per_group"]==u32(main,32) and c["inode_size"]==u16(main,88)
    assert [(x["group"],x["block"],x["offset"]) for x in c["evidence"]]==[(i,at//b,at) for i,at in groups]
    if os.environ.get("DRE_EXT_REFERENCE_RUNNER"):
        for mode in ("--normal","--journal"):
            dest=source.parent/mode[2:]
            dest.mkdir()
            r=subprocess.run([os.environ["DRE_EXT_REFERENCE_RUNNER"],os.environ["DRE_OLD"],mode,dest,source],
                             capture_output=True,timeout=180)
            assert digest(source.read_bytes())==before and source.stat().st_mode&0o777==0o400
            found=set()
            for p in dest.rglob("*"):
                if p.is_file() and not p.is_symlink() and p.suffix not in (".json",".jsonl",".csv",".log"):
                    if p.stat().st_size in {len(x) for x in WANT} and p.read_bytes() in WANT:
                        found.add(p.read_bytes())
            print("ET06 original",mode,"exit",r.returncode,"known originals",len(found),flush=True)


def positions(path,b):
    rows=[]
    for row in tool("dumpe2fs","-g",path).splitlines():
        if row[:1].isdigit():
            group,_,sb=map(int,row.split(b":")[:3])
            if group and sb>0:
                rows.append((group,sb*b))
    return rows


def check_prepared(source):
    subprocess.run(["go", "test", "-count=1", "-race", "-v", "-run", "^TestBackupReadEquivalence$",
                    "./internal/fs/ext4"], env=dict(os.environ, DRE_EXT4_PREPARED=str(source.resolve())),
                   timeout=120, check=True)


def test(exe,kind):
    image=kernel_image("ext4-"+kind)
    main=image[1024:2048]
    block=block_size(image)
    raw=image[:1024]+bytes(1024)+image[2048:]
    directory=os.environ.get("DRE_EVIDENCE") if os.environ.get("DRE_PROBE_REFERENCE") else None
    with tempfile.TemporaryDirectory(dir=directory) as tmp:
        root=Path(tmp)
        current=root/"original"
        current.write_bytes(image)
        current.chmod(0o400)
        groups=positions(current,block)
        assert len(groups)>=2
        for i,at in groups:
            assert u16(raw,at+90)==i and u32(raw,at+1020)==crc(raw[at:at+1020])
        j=Pick(exe,root,"ext4",raw)
        baseline(root/"source",groups,main)
        check_prepared(root/"source")
        r,files=j.run(*MODE,"--include-live")
        assert sorted(files)==sorted(WANT),(kind,list(map(len,files)),r["filesystems"])
        assert r["summary"]["status"]=="partial"
        [fs]=r["filesystems"]
        h=fs["probe"]
        assert h["volume_id"]==main[104:120].hex() and h["block_size"]==block
        proof=h["reason"]
        assert f"{len(groups)}/{len(groups)} checked" in proof
        assert "groups include ["+" ".join(str(i) for i,_ in groups)+"]" in proof
        for label,n in [("blocks",u32(main,4)),("first",u32(main,20)),("blocks per group",u32(main,32)),
                        ("inodes",u32(main,0)),("inodes per group",u32(main,40)),("inode size",u16(main,88))]:
            assert label+" "+str(n) in proof
        assert len(r["candidates"])==4
        for c in r["candidates"]:
            assert any(x["check"]=="ext4 backup geometry" and x["reason"]==proof for x in c["file"]["evidence"])
            if c["file"]["status"]=="deleted":
                assert c["version"].startswith("jbd2-")
                assert not any(x["proven"] for x in c["file"].get("links") or [])
        assert sum(c["file"]["status"]=="deleted" for c in r["candidates"])==3
        _,scoped=j.run(*MODE,"--include-live","--directory","project")
        assert scoped==[b"live"]
        _,standard=j.run("--include-live")
        assert not standard
        assert (root/"source").read_bytes()==raw
        print("ET06",kind,"copies",len(groups),"objects",len(files),sum(map(len,files)),"bytes, charged",r["summary"]["read_bytes"],"reference",bool(os.environ.get("DRE_PROBE_REFERENCE")),flush=True)
    return image,groups

def faults(exe,image,groups):
    block=block_size(image)
    assert block==4096 and [i for i,_ in groups]==[1,3,5,7,9]
    main=image[1024:2048]
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        path=root/"disk"
        path.write_bytes(image)
        path.chmod(0o400)
        member=dict(id="disk",path=str(path))
        doc=dict(members=[member],views=[],target="disk")
        def check(n,reason):
            with tempfile.TemporaryDirectory(dir=root) as temp:
                work=Path(temp)
                manifest=root/"view"
                manifest.write_text(json.dumps(doc))
                p=cli(exe,"plan","--storage",manifest,"--driver","ext4","--work",work,"--list-only","--include-live",*MODE)
                plan=root/"plan"
                plan.write_text(json.dumps(p))
                s=cli(exe,"run","--plan",plan,"--approve",p["id"])
                r=cli(exe,"query","--work",work,"--job",p["id"])
                assert not s["written"] and not r.get("receipts")
                assert len(r.get("candidates") or [])==n and reason in str(r["filesystems"]),(n,reason,len(r.get("candidates") or []),str(r["filesystems"])[:900])
        check(0,"primary header present")
        bad=bytearray(main)
        bad[1020]^=1
        write_at(path,1024,bad)
        check(4,"5/5 checked")
        write_at(path,1024,bytes(1024))
        def attempt(changes,n,why):
            for at,b in changes:
                write_at(path,at,b)
            try:
                check(n,why)
            finally:
                for at,b in changes:
                    write_at(path,at,image[at:at+len(b)])
        def edit(index,off,value):
            group,start=groups[index]
            b=bytearray(image[start:start+1024])
            b[off:off+len(value)]=value
            put32(b,1020,crc(b[:1020]))
            return start,b
        # Every accepted header must agree on stable fields. Group and
        # journal identity still matter if an individual checksum passes.
        attempt([(at,bytes(1024)) for _,at in groups[:-2]],4,"2/5 checked")
        attempt([(at,bytes(1024)) for _,at in groups[:-1]],0,"fewer than two")
        attempt([(at,bytes(1024)) for _,at in groups],0,"no self-locating")
        attempt([edit(1,104,b"X"*16)],0,"conflicting")
        attempt([edit(2,0x270,b"Y"*4)],0,"conflicting")
        attempt([edit(2,90,b"\x03\x00")],0,"group number")
        attempt([edit(2,12,b"m"*4)],4,"5/5 checked")
        attempt([edit(2,44,b"T"*4)],4,"5/5 checked")
        attempt([edit(2,224,b"\x0b\x00\x00\x00")],0,"conflicting")
        attempt([edit(i,224,bytes(4)) for i in range(len(groups))],0,"internal journal")
        # Even a coherent set of old sector copies cannot replace current
        # descriptors, directory identity or live journal checks.
        attempt([edit(i,104,b"t"*16) for i in range(len(groups))],0,"allocation is not verified")
        attempt([(block+30,bytes([image[block+30]^1]))],0,"allocation is not verified")
        imap=u32(image,block+4)*block
        attempt([(imap,bytes([image[imap]^2]))],0,"allocation is not verified")
        ri=inode(image,2)
        attempt([(ri+124,bytes([image[ri+124]^1]))],0,"unverified root inode")
        assert u16(image,ri+40)==0xf30a
        at=block*u32(image,ri+60)
        row=bytearray(image[at:at+block])
        assert row[8:9]==b"." and row[20:22]==b".."
        row[12]^=1
        put32(row,block-4,crc(row[:-12],inode_seed(image,2)))
        attempt([(at,row)],0,"root directory identity")
        attempt([(at+block-4,bytes([image[at+block-4]^1]))],0,"root directory checksum")
        jstart=image.index(bytes.fromhex("c03b399800000004"))
        jsb=image[jstart:jstart+1024]
        assert jsb[48:64]==main[104:120]
        for off in (28,32,48,64,252):
            b=bytearray(jsb)
            b[off]^=1
            if off!=252:
                b[252:256]=bytes(4)
                struct.pack_into(">I",b,252,crc(b))
            attempt([(jstart,b)],0,"JBD2" if off==64 else "inconsistent internal journal")
        for offset,n,reason in [(groups[1][1]+208,4,"4/5 checked"),(block+10,0,"descriptor table unavailable"),
                                (at+20,0,"unavailable root directory"),(jstart+252,0,"inconsistent internal journal")]:
            member["gaps"]=[dict(offset=offset,length=1)]
            check(n,reason)
        member.pop("gaps")
        member["read"]=dict(offset=0,length=len(image)-1)
        check(0,"no self-locating")
        member.pop("read")
        write_at(path,1024,main)
        member["gaps"]=[dict(offset=1024+39,length=1)]
        check(4,"5/5 checked")
        assert path.read_bytes()==image
        print("ET06 sparse copy count, valid conflicts, location, GDT, bitmaps, root, journal, 5 single-byte gaps and short view passed",flush=True)

def recovery(exe,raw,worker,mode=MODE):
    data=raw[:1024]+bytes(1024)+raw[2048:]
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        spec=striped(root,data,1<<20,4)
        opts=("--driver","ext4","--include-live")
        def execute(stage=None):
            j=Job(exe,worker,root/(stage or "direct"),spec,opts)
            p=j.plan(*mode,"--save-index")
            if stage:
                j.stop(p,stage)
                j.call("resume",p)
            else:
                j.call("run",p)
            r=j.report(p)
            assert sorted(j.files(p,r))==sorted(WANT)
            j.call("resume",p)
            compare(j.report(p),r)
            return j,r
        j,ref=execute()
        for stage in ("probe","filesystem-batch","validated","published","index-ready"):
            compare(execute(stage)[1],ref)
        key=ref["summary"]["index_id"]
        which=next(c["id"] for c in ref["candidates"] if c["readable"]==len(REPORT))
        p=j.plan(*mode,"--from-index",key,"--candidate",which,"--match-sha256",digest(REPORT))
        j.call("run",p)
        assert j.files(p,j.report(p))==[REPORT]
        for opts in ((),("--method","normal"),("--method","journal"),
                     ("--method","backup-gdt" if mode==MODE else "backup")):
            p=j.plan(*opts,"--from-index",key)
            j.call("run",p,fail=True)
            assert not j.output(p).exists()
        p=j.plan(*mode,"--max-read",len(data)+512)
        j.call("run",p,fail=True)
        result=j.report(p)["summary"]
        assert not j.output(p).exists() and result["status"]=="budget_exhausted" and not j.report(p).get("receipts")
        print("ET06 four-member stripe, 5 restart boundaries, index scope, digest and read budget passed",flush=True)
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        shift=513
        j=Pick(exe,root,"ext4",b"!"*shift+data+b"?"*113)
        for name in ("backup","backup-gdt","normal","journal","aggressive","orphan","prior-journal","prior-unmount","raw-tree","raw-leaves"):
            j.plan(*mode,"--method",name,fail=True)
        r,b=j.run(*mode,"--read",f"{shift}:{len(data)}")
        assert sorted(b)==sorted(LOST)
        r,b=j.run(*mode)
        assert not b and not r.get("candidates")
        print("ET06 unaligned bounded view, explicit range required",flush=True)

if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    for name in KINDS:
        image,groups=test(exe,name)
    faults(exe,image,groups)
    recovery(exe,image,Path(os.environ['DRE_RESTART_TEST']))

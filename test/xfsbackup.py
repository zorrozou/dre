"""XFS v5 secondary layout with an unreadable primary. Remote lab only."""
from pathlib import Path
import json
import os
import struct
import subprocess
import sys
import tempfile

from acceptance import cli, digest
from ext4 import kernel_image
from extmeta import crc
from selectfiles import Job as Pick
from restart import Job as Restart
from xfs import MIB, LOST, REPORT, FRAGMENTS
from xfsdevices import require_lab

MODE=("--method","backup")
LIVE=[b"live",b"M"*MIB]


def field(b,at,n=4):
    return int.from_bytes(b[at:at+n],"big")


def evidence(report):
    [fs]=report["filesystems"]
    return fs["probe"]["reason"]


def reference(old,root,source,expected):
    if old is None:
        return
    before=digest(source.read_bytes())
    for name,args in [("xfsrecover",["-q","-o"]),("xfsrecover-go",["-out"])]:
        out=root/name
        out.mkdir()
        p=subprocess.run([old/name,*args,out,source],cwd=root,capture_output=True,timeout=120)
        assert digest(source.read_bytes())==before
        match=set()
        for sub in ("files","raw"):
            for path in (out/sub).glob("*"):
                if not path.is_symlink() and path.is_file() and path.stat().st_size in {len(x) for x in expected}:
                    data=path.read_bytes()
                    if data in expected:
                        match.add(data)
        print("XF06c independent reference",name,"status",p.returncode,"exact original files and segments",len(match),sum(map(len,match)),flush=True)
        if name=="xfsrecover":
            assert p.returncode==0
            assert match==set(expected)-{b""},[(len(x),digest(x)) for x in match]


def verify(exe,name,old):
    raw=bytearray(kernel_image(name))
    block,sector,groups=field(raw,4),field(raw,102,2),field(raw,88)
    stride=field(raw,84)*block
    root_id=field(raw,56,8)
    uuid=raw[32:48].hex()
    assert field(raw,8,8)*block==len(raw)
    assert groups>2 and len(raw)<=(groups*stride)
    roots=[field(raw,stride*i+56,8) for i in range(1,groups)]
    assert roots.count(root_id)>=1 and set(roots)<={root_id,2**64-1}
    live=LIVE if name=="xfs" else LIVE[:1]
    with tempfile.TemporaryDirectory() as d:
        root=Path(d)
        data=bytes(sector)+raw[sector:]
        j=Pick(exe,root,"xfs",data)
        r,files=j.run(*MODE,"--include-live")
        assert sorted(files)==sorted(LOST+live),(name,[len(x) for x in files],r["filesystems"])
        assert r["summary"]["status"]=="partial"
        [fs]=r["filesystems"]
        proof=evidence(r)
        assert fs["probe"]["volume_id"]==uuid and fs["probe"]["block_size"]==block
        assert f"{groups-1}/{groups-1} checked" in proof and f"stride {stride}" in proof
        assert f"root {root_id} from {roots.count(root_id)} headers" in proof
        assert all(any(ev["check"]=="XFS secondary geometry" and ev["reason"]==proof for ev in c["file"]["evidence"]) for c in r["candidates"])
        assert len(r["candidates"])==len(files)+(name=="xfs")
        target=next(c for c in r["candidates"] if c["readable"]==len(REPORT))
        assert target["file"]["status"]=="deleted"
        paths={x["path"] for x in target["file"]["links"]}
        assert not any(x["proven"] for x in target["file"]["links"])
        print("XF06c",name,block,sector,groups,"originals",len(files),sum(map(len,files)),"historical aliases",sorted(paths),flush=True)
        assert paths=={"project/report.txt","project/renamed","project/report-link"}
        if name=="xfs":
            shared=next(c for c in r["candidates"] if c["grade"]=="partial")
            assert shared["disposition"]=="withheld"
            assert [x["state"] for x in shared["content"]]==["data","missing","data"]
            full,parts=j.run(*MODE,"--include-live","--allow-partial")
            assert sorted(parts)==sorted(LOST+LIVE+FRAGMENTS)
            assert sorted((rec["logical"]["offset"],rec["sha256"]) for rec in full["receipts"] if rec["candidate_id"]==shared["id"])==[(0,digest(FRAGMENTS[0])),(2*MIB,digest(FRAGMENTS[1]))]
            r,named=j.run(*MODE,"--include-live","--directory","project","--allow-partial")
            assert sorted(named)==sorted(LIVE)
            reference(old,root,root/"source",parts)
        else:
            reference(old,root,root/"source",files)
        assert (root/"source").read_bytes()==data
    return raw

def faults(exe,raw):
    from xfsdevices import listing,write_at
    sector=field(raw,102,2)
    block=field(raw,4)
    stride=block*field(raw,84)
    assert sector==512 and block==4096 and len(raw)==stride*4
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        path=root/"disk"
        path.write_bytes(raw)
        path.chmod(0o400)
        doc=dict(members=[dict(id="data",path=str(path))],views=[],target="data")
        def check(expect, why="", flags=MODE):
            result=listing(exe,root,doc,*flags,"--include-live")
            fs=result["filesystems"][0]
            n=len(result.get("candidates") or [])
            assert n==expect and why in str(fs),(expect,why,n,str(fs)[:540])
            return fs
        check(0,"checksummed primary")
        for other in ("residue","residue-trim","standard","backup"):
            listing(exe,root,doc,*MODE,"--method",other,invalid=True)
        bad=bytearray(raw[:sector])
        bad[224]^=1
        write_at(path,0,bad)
        check(0,"checksum mismatch",())
        check(6,"3/3 checked")
        write_at(path,0,b"NTFS")
        check(0,"occupied primary")
        write_at(path,0,bytes(sector))
        check(0,flags=())
        def inject(changes,n=0,why=""):
            for at,b in changes:
                write_at(path,at,b)
            try:
                check(n,why)
            finally:
                for at,b in changes:
                    write_at(path,at,raw[at:at+len(b)])
        def edit(i,at,value):
            start=i*stride
            b=bytearray(raw[start:start+sector])
            b[at:at+len(value)]=value
            b[224:228]=bytes(4)
            struct.pack_into("<I",b,224,crc(b)^0xffffffff)
            return start,b
        # A bad sector is distinct from a locally valid but divergent copy.
        inject([(stride,bytes(sector))],6,"2/3 checked")
        inject([(stride,bytes(4)),(2*stride,bytes(4))],0,"fewer than two")
        inject([edit(3,32,b"Z"*16)],0,"conflicting")
        inject([edit(3,56,(field(raw,56,8)+1).to_bytes(8,"big"))],0,"conflicting secondary root")
        inject([edit(3,4,(8192).to_bytes(4,"big"))],0,"conflicting")
        inject([edit(3,96,(field(raw,96)-1).to_bytes(4,"big"))],0,"conflicting")
        inject([edit(3,220,b"\0\0\0\x01")],0,"unsupported")
        inject([edit(3,176,b"\0\x01")],0,"supported internal-log geometry")
        inject([edit(3,144,b"\x77"*8)],6,"3/3 checked")
        inject([edit(i,56,b"\xff"*8) for i in (1,2,3)],0,"no unambiguous root")
        inject([edit(i,32,b"X"*16) for i in (1,2,3)],0,"AGI identity")
        inject([edit(i,8,(field(raw,8,8)-1).to_bytes(8,"big")) for i in (1,2,3)],0,"exact data volume")
        inject([edit(i,48,bytes(8)) for i in (1,2,3)],0,"internal-log geometry")
        # Null roots, unrelated data, and repeated AG identifiers cannot
        # substitute for two independent supporting groups and a real root.
        inject([(2*sector+312,bytes(4))],0,"group zero")
        inject([(2*stride+sector,bytes(4))],6,"2 AG pairs")
        inject([(i*stride+sector,bytes(4)) for i in (2,3)],0,"fewer than two matching")
        inject([(i*stride+2*sector,raw[stride+2*sector:stride+3*sector]) for i in (2,3)],0,"fewer than two matching")
        inode_size=field(raw,104,2)
        pos=field(raw,56,8)*inode_size
        assert raw[pos:pos+2]==b"IN"
        inject([(pos,bytes(2))],0,"invalid root directory inode")
        inode=bytearray(raw[pos:pos+inode_size])
        assert inode[5]==1
        inode[181]^=1
        inode[100:104]=bytes(4)
        struct.pack_into("<I",inode,100,crc(inode)^0xffffffff)
        inject([(pos,inode)],0,"root namespace")
        # Retain only the format-time record, no authenticated unmount.
        log=field(raw,48,8)
        group,rel=divmod(log,1<<raw[124])
        at=group*stride+rel*block
        size=field(raw,96)*block
        assert raw[at:at+4]==bytes.fromhex("feedbabe")
        others=[i for i in range(at+512,at+size,512) if raw[i:i+4]==bytes.fromhex("feedbabe") and field(raw,i+4)>0]
        others.sort(key=lambda i: field(raw,i+16,8))
        assert all(raw[i+304:i+320]==raw[32:48] and field(raw,i+20)==(i-at)//512 for i in others)
        assert len(others)>1
        inject([(i,bytes(4)) for i in others],0,"no verified clean log")
        inject([(others[-1]+304,b"X"*16)],0,"log identity mismatch")
        inject([(others[-1]+32,bytes([raw[others[-1]+32]^1]))],0,"no verified clean log")
        # One missing copy can be isolated. Losing a second copy must stop.
        member=doc["members"][0]
        member["gaps"]=[dict(offset=2*stride+17,length=1)]
        check(6,"2/3 checked")
        member["gaps"].append(dict(offset=3*stride+1,length=1))
        check(0,"fewer than two")
        member.pop("gaps")
        member["read"]=dict(offset=0,length=len(raw)-1)
        check(0)
        member.pop("read")
        write_at(path,0,raw[:sector])
        member["gaps"]=[dict(offset=224,length=1)]
        check(6,"3/3 checked")
        assert path.read_bytes()==raw
        print("XF06c independent identities, roots, flags, occupied primary, local AG loss, log, three missing-byte cases and truncation passed",flush=True)

def recovery(exe,raw,worker):
    from restart import compare
    from storage import striped
    data=bytes(512)+raw[512:]
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        spec=striped(root,data,1<<20,4)
        opts=("--driver","xfs","--include-live")
        def execute(stage=None):
            j=Restart(exe,worker,root/(stage or "direct"),spec,opts)
            p=j.plan(*MODE,"--save-index")
            if stage:
                j.stop(p,stage)
                j.call("resume",p)
            else:
                j.call("run",p)
            r=j.report(p)
            assert sorted(j.files(p,r))==sorted(LOST+LIVE)
            j.call("resume",p)
            compare(j.report(p),r)
            return j,r
        j,ref=execute()
        for stage in ("probe","filesystem-batch","validated","published","index-ready"):
            compare(execute(stage)[1],ref)
        key=ref["summary"]["index_id"]
        which=next(c["id"] for c in ref["candidates"] if c["readable"]==len(REPORT))
        p=j.plan(*MODE,"--from-index",key,"--candidate",which,"--match-sha256",digest(REPORT))
        j.call("run",p)
        assert j.files(p,j.report(p))==[REPORT]
        for opts in ((),("--method","standard"),("--method","residue")):
            p=j.plan(*opts,"--from-index",key)
            j.call("run",p,fail=True)
            assert not j.output(p).exists()
        p=j.plan(*MODE,"--max-read",len(data)+512)
        j.call("run",p,fail=True)
        result=j.report(p)["summary"]
        assert not j.output(p).exists() and result["status"]=="budget_exhausted" and not j.report(p).get("receipts")
        print("XF06c four-member stripe, 5 restart boundaries, index scope, digest and read budget passed",flush=True)
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        shift=137
        j=Pick(exe,root,"xfs",b"!"*shift+data+b"?"*113)
        r,b=j.run(*MODE,"--read",f"{shift}:{len(data)}")
        assert sorted(b)==sorted(LOST)
        r,b=j.run(*MODE)
        assert not b and not r.get("candidates")
        print("XF06c unaligned bounded view, explicit range required",flush=True)

if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    old=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    for name in ("xfs-small","xfs-large"):
        verify(exe,name,old)
    raw=verify(exe,"xfs",old)
    faults(exe,raw)
    recovery(exe,raw,Path(os.environ["DRE_RESTART_TEST"]))

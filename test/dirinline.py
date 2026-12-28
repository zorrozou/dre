"""ET08f. Directory pages stored in inode records. Independent kernel truth."""
import json
import os
from pathlib import Path
import subprocess
import sys
import struct

from directory import exercise,identity,legacy_names
from extmeta import inode,u16,u32,put16,put32,fix_inode


def make(size,kind):
    recipe=Path(__file__).with_name("create-directory.sh")
    proc=subprocess.run(["sudo","-n","unshare","--mount","--propagation","private",
                         "/bin/bash","-s","--",str(size),kind],input=recipe.read_bytes(),
                        capture_output=True,timeout=90)
    assert proc.returncode==0,proc.stderr[-484:]
    rows=json.loads(proc.stderr.split(b"DRE_TRUTH ")[1].splitlines()[0])
    assert len(rows)==11 and len(proc.stdout)==64<<20
    return proc.stdout,{(str(i),str(p),bytes.fromhex(h)) for i,p,h,_ in rows}


def survey(exe,size,kind):
    raw,expected=make(size,kind)
    r,(stats,tree)=exercise(exe,raw,browse=True,retry=True)
    pages=r.get("pages",[])
    byname={name:int(i) for i,p,name in expected}
    start=inode(raw,byname[b"box"])
    child=inode(raw,byname[b"sub"])
    stride=u16(raw,1024+88)
    assert stride==(512 if kind=="inline-large" else 256)
    assert u32(raw,start+40)==2 and u32(raw,child+40)==byname[b"box"]
    # Independently locate system.data via its bytes in the known
    # parent record. This experiment deliberately has one local xattr.
    pos=raw.index(b"\x04\x07",start+160,start+stride)
    assert raw[pos+16:pos+20]==b"data" and pos==start+132+u16(raw,start+128)
    off=pos+u16(raw,pos+2)
    n=u32(raw,pos+8)
    assert n in (68,324) and off+n==start+stride
    lost={x for x in expected if x[2] in (b"gone",b"late")}
    slots=[(start+44,b"gone"),(off,b"late")]
    for at,name in slots:
        assert u16(raw,at+4)==24 and raw[at+12:at+24]==bytes(12)
        assert name not in raw[start:start+stride]
    observed=identity(r)
    assert r["status"]==stats["status"]=="completed" and not r.get("issues")
    assert observed&expected==expected-lost and observed-expected=={("11","2",b"lost+found")}
    assert stats["generated"]==stats["detached"]==0
    positions={start+44:(start,56,2,"inline"),off:(start,n,2,"inline-extra"),
               child+44:(child,56,byname[b"box"],"inline")}
    check="unavailable" if kind=="inline-old" else "passed"
    inline={p["offset"]:p for p in pages if p.get("inode_record")}
    assert inline.keys()==positions.keys()
    for at,(where,length,parent,role) in positions.items():
        page=inline[at]
        assert page["length"]==length and page["inode_record"]==dict(offset=where,length=stride)
        assert page["parent"]==str(parent) and page["kind"]==role and page["state"]=="active"
        assert page["checksum"]==check and page["generation"]==str(u32(raw,where+100))
    actual=0
    for v in r["entries"]:
        p=pages[v["page"]]
        if not p.get("inode_record"):continue
        where=v["offset"]
        assert raw[where+8:where+8+raw[where+6]]==bytes.fromhex(v["name_hex"])
        assert v["object"]==str(u32(raw,where)) and v["evidence"]=="row"
        assert p["offset"]<=where<where+u16(raw,where+4)<=p["offset"]+p["length"]
        actual+=1
    assert actual==8
    # A separate synthetic positive control restores two complete
    # historical records to slack. Never credit the unmodified image.
    buf=bytearray(raw)
    for at,name in slots:
        struct.pack_into("<IHBB4s",buf,at+12,byname[name],12,4,1,name)
    if check=="passed":fix_inode(buf,byname[b"box"])
    residual,_=exercise(exe,buf,live=False)
    assert identity(residual)==lost
    assert {v["offset"] for v in residual["entries"]}=={at+12 for at,name in slots}
    assert all(v["evidence"]=="slack" and v["target"]=="deleted" for v in residual["entries"])
    if len(sys.argv)==3:
        old=Path(sys.argv[2]).resolve()
        prior=legacy_names(old,raw)&expected
        synth=legacy_names(old,buf)&lost
        print("ET08f old",size,kind,len(prior),len(synth),flush=True)
        assert prior<=observed and synth<=identity(residual)
    print("ET08f rows",size,kind,len(inline),actual,len(lost),len(residual["entries"]),flush=True)
    if size==4096 and kind=="inline":
        shifted,_=exercise(exe,bytes(513)+raw,"--read",f"513:{len(raw)}")
        striped,_=exercise(exe,raw,members=True)
        assert shifted==striped==r
        old,_=exercise(exe,raw,"--directory-history")
        assert identity(old)==observed
        hidden,_=exercise(exe,raw,live=False)
        assert not identity(hidden)
        exercise(exe,raw,"--max-candidates",1,fail=True)
        damage(exe,raw,byname[b"box"],start,off,pos)
    return raw,expected,r


def damage(exe,raw,owner,start,off,pos):
    def broken(i):
        v=bytearray(raw)
        if i==0:
            v[start+52]^=1
            return v
        if i==1:put32(v,start+40,11)
        if i==2:put16(v,start+48,60)
        if i==3:put16(v,off+4,80)
        if i==4:put32(v,pos+8,76)
        if i==5:put16(v,pos+2,0)
        if i==6:put32(v,start+4,60)
        if i==7:v[off+6],v[off+8:off+11]=3,b"one"
        if i==8:put32(v,start+32,u32(v,start+32)|0x80000)
        if i==9:put32(v,pos+4,42)
        if i==10:put32(v,pos+20,0x1234)
        fix_inode(v,owner)
        return v
    for i in range(12):
        bad,opts=(broken(i),[]) if i<11 else (raw,["--gap",f"{start+54}:1"])
        r,_=exercise(exe,bad,*opts)
        assert r["status"]=="partial" and r.get("issues"),(i,r["status"])
        assert not any(p["owner"]==str(owner) for p in r.get("pages",[])),i
        assert all(p["kind"] not in ("inline","inline-extra") for p in r.get("pages",[])),i
        assert any(p["owner"]=="2" for p in r["pages"]),i
    print("ET08f faults 12 withheld, intact root retained, shifted, stripe, history, budget",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("unprivileged private lab only")
    exe=Path(sys.argv[1]).resolve()
    for size in (1024,2048,4096):
        for kind in ("inline","inline-large","inline-old"):
            survey(exe,size,kind)

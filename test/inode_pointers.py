"""ET08k. The classic 15 inode words are observations, not recovery runs."""
from copy import deepcopy
import json
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from extmeta import fix_inode, inode, put32, u32
from inode_map import ATTR, LIVE, MAP, OPT, Inspect, numbers, reference
from orphans import snapshot
from restart import encoded
from xfsphases import require_lab

CASES=("indirect1k","indirect2k","indirect","double1k","double2k","double4k",
       "deep1k","sparse2k","legacy128")


def expected(raw,no,b):
    a=inode(raw,no)
    per=b//4
    logical=0
    for i,physical in enumerate(struct.unpack_from("<15I",raw,a+40)):
        level=max(0,i-11)
        rows=per**level
        yield dict(record_offset=40+4*i,logical=logical,capacity=rows,level=level,
                   physical=physical,state="declared" if physical else "empty")
        logical+=rows


def observe(exe,old,kind,raw,no,live):
    b=1024<<u32(raw,1048)
    words=list(expected(raw,no,b))
    direct=[v["physical"] for v in words if v["physical"] and not v["level"]]
    indirect=[v["physical"] for v in words if v["physical"] and v["level"]]
    if live:
        assert direct and indirect
    else:
        assert not direct and not indirect
    args=(OPT,no,LIVE) if live else (OPT,no)
    with TemporaryDirectory() as td:
        j=Inspect(exe,Path(td),raw)
        bare,budget=j.run(j.plan(*args))
        base,=bare["observations"]
        assert "map" not in base["fields"] and "classic_pointers" not in bare["geometry"]
        p=j.plan(*args,MAP)
        r,s=j.run(p)
        v,=r["observations"]
        assert r["status"]==s["status"]=="completed" and r["geometry"]["classic_pointers"]
        assert v["fields"]["map"]==dict(state="pointers",pointers=words)
        assert "details" not in v["fields"] and s["read_bytes"]==budget["read_bytes"]
        ref=reference(j.path,no,v,r["geometry"])
        if ref:
            assert ref["extent_root"]["legacy_pointers"]==[x["physical"] for x in words]
            print("ET08k legacy",kind,int(live),15,flush=True)
        if old:
            j.exe=old
            q=j.plan(*args,MAP)
            j.run(p,"resume",fail=True)
            got,prior=j.run(q)
            assert prior["status"]=="partial" and q["id"]!=p["id"]
            assert got["observations"][0]["fields"]["map"]==dict(state="unsupported")
            j.exe=exe
            j.run(q,"resume",fail=True)
            print("ET08k prior",kind,int(live),flush=True)
        if live:
            hidden,_=j.run(j.plan(OPT,no,MAP,OPT,8))
            reserved,masked=hidden["observations"]
            assert reserved==dict(number=8,state="reserved")
            assert masked["state"]=="live_not_requested" and "fields" not in masked
            gaps=[x for addr in direct+indirect for x in ("--gap",f"{b*addr}:{b}")]
            limited,cost=j.run(j.plan(*args,MAP,*gaps))
            assert cost["read_bytes"]==budget["read_bytes"] and limited==r
        assert j.path.read_bytes()==raw
        # Offline metadata reports must not need a source or authorization for content.
        j.path.rename(j.root/"removed")
        assert j.query(p)["inode_inspection"]==r
        print("ET08k slots",kind,int(live),len(direct),len(indirect),s["read_bytes"],flush=True)


def variants(exe,raw,deleted,no):
    pos=inode(raw,no)
    size=1024<<u32(raw,1048)
    addr=u32(raw,pos+40)
    blocks=len(raw)//size
    def inspect(buf,include=True):
        with TemporaryDirectory() as td:
            j=Inspect(exe,Path(td),buf)
            r,s=j.run(j.plan(OPT,no,MAP,ATTR,*([LIVE] if include else [])))
            row,=r["observations"]
            return row,s["status"]
    bad=bytearray(raw)
    bad[pos+40]^=1
    row,status=inspect(bad)
    assert status=="partial" and row["state"]=="invalid_record" and "fields" not in row
    assert size==1024
    bitmap=u32(raw,2*size+4)
    table=u32(raw,2*size+8)
    cases=((0,blocks),(1,0xffffffff),(12,addr),(14,blocks-1),
           (2,1),(3,2),(4,bitmap),(5,table),(6,table+7))
    for slot,x in cases:
        bad=bytearray(raw)
        put32(bad,pos+40+4*slot,x)
        fix_inode(bad,no)
        row,status=inspect(bad)
        m=row["fields"]["map"]
        assert status=="partial" and m["state"]=="conflict"
        assert m["pointers"][slot]["state"]==("outside_size" if slot==14 else "invalid")
        if slot==12:
            assert m["pointers"][0]["state"]=="invalid"
    for flags in (0x10000000,0x80000,4,0x1000):
        bad=bytearray(raw)
        put32(bad,pos+32,flags)
        fix_inode(bad,no)
        row,status=inspect(bad)
        assert status=="partial" and row.get("fields",{}).get("map",{}).get("state","unsupported")=="unsupported"
        assert "pointers" not in str(row)
    bad=bytearray(deleted)
    for slot in (0,1,12):
        put32(bad,pos+40+4*slot,u32(raw,pos+40+4*slot))
    fix_inode(bad,no)
    row,status=inspect(bad,False)
    slots=row["fields"]["map"]["pointers"]
    assert [i for i,s in enumerate(slots) if s["state"]=="residual"]==[0,1,12]
    print("ET08k changes",1,len(cases),4,3,flush=True)


def controls(exe,raw,no):
    with TemporaryDirectory() as td:
        j=Inspect(exe,Path(td),raw)
        p=j.plan(OPT,no,LIVE,MAP)
        r,_=j.run(p)
        path=j.work/("job-"+p["id"])/"state.json"
        original=path.read_bytes()
        for i in range(15):
            wrapper=json.loads(original)
            state=wrapper["body"]
            result=state["report"]["inode_inspection"]
            fields=result["observations"][0]["fields"]
            m=fields["map"]
            ptr=m["pointers"]
            if i==0:del result["geometry"]["classic_pointers"]
            if i==1:m["state"]="root"
            if i==2:ptr.pop()
            if i==3:ptr.append(deepcopy(ptr[-1]))
            if i==4:ptr[1]["record_offset"]+=4
            if i==5:ptr[13]["level"]=0
            if i==6:ptr[14]["logical"]-=1
            if i==7:ptr[13]["capacity"]+=1
            if i==8:ptr[1]["physical"]=ptr[0]["physical"]
            if i==9:ptr[1]["physical"]=result["geometry"]["blocks"]
            if i==10:ptr[1]["state"]="empty"
            if i==11:m["header"]=dict(entries=0,capacity=4,depth=0,generation=0)
            if i==12:m["slots"]=[dict(record_offset=52,state="declared",logical=0,physical=99)]
            if i==13:fields["flags"]=0x10000000
            if i==14:del m["pointers"]
            wrapper["digest"]=digest(encoded(state))
            altered=encoded(wrapper)
            path.write_bytes(altered)
            j.query(p,fail=True)
            j.run(p,"resume",fail=True)
            assert path.read_bytes()==altered
        path.write_bytes(original)
        assert j.run(p,"resume")[0]==r
        print("ET08k controls",15,flush=True)


if __name__=="__main__":
    require_lab()
    assert len(sys.argv) in (2,3)
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for kind in CASES:
        raw,ids=snapshot(kind+"-linked")
        assert len(raw)==128<<20
        a,z=raw[:64<<20],raw[64<<20:]
        del raw
        for image,live in ((a,True),(z,False)):
            observe(exe,old,kind,image,ids["large"],live)
        if kind=="indirect1k":
            variants(exe,a,z,ids["large"])
            controls(exe,a,ids["large"])
        del a,z,image

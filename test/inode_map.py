"""ET08j. Check root slots and their limits independently of delivery."""
from copy import deepcopy
import os
import json
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from directory import make as on_disk
from extmeta import u16,u32,put32,put16,fix_inode,inode
from inodes import Inspect,numbers,OPT,GEO,LIVE,make,reference
from restart import encoded

MAP="--inode-map"
ATTR="--inode-details"


def compare(job,raw,v,geo):
    no=v["number"]
    root=v["fields"]["map"]
    at=inode(raw,no)
    magic,count,maximum,depth,gen=struct.unpack_from("<HHHHI",raw,at+40)
    old=reference(job.path,no,v,geo)
    if old:old=old["extent_root"]
    assert magic==0xf30a and root["header"]==dict(entries=count,capacity=maximum,depth=depth,generation=gen)
    assert len(root["slots"])==4
    if old:assert old["header_valid"] and old["header"]["entries"]==count and old["header"]["depth"]==depth
    for i,slot in enumerate(root["slots"]):
        off=52+i*12
        physical=at+off
        assert slot["record_offset"]==off
        assert slot["logical"]==u32(raw,physical)
        if not depth:
            w=u16(raw,physical+4)
            addr=u16(raw,physical+6)*2**32+u32(raw,physical+8)
            assert slot["length_raw"]==w and slot["blocks"]==(w if w<=32768 else w-32768)
            assert slot.get("unwritten",False)==(w>32768) and "index_unused" not in slot
        else:
            addr=u32(raw,physical+4)+u16(raw,physical+8)*2**32
            assert slot["index_unused"]==u16(raw,physical+10)
            assert not any(k in slot for k in ("blocks","length_raw","unwritten"))
        assert slot["physical"]==addr
        if i<count:assert slot["state"] in ("declared","invalid")
        elif raw[physical:physical+12]==bytes(12):assert slot["state"]=="empty"
        else:assert slot["state"] in ("residual","residual_unbounded","logical_only")
        if old:
            row=old["slots"][i]
            assert row["slot"]==i and row["offset"]==off
            assert row["active_by_header"]==(i<count)
            obj=row["index" if depth else "extent"]
            assert slot["logical"]==obj["logical"] and addr==obj["physical"]
            if depth:assert row["index"]["unused"]==slot["index_unused"]
            else:assert slot["blocks"]==obj["length"] and slot.get("unwritten",False)==obj["unwritten"]


def natural(exe,raw,truth,size,kind):
    ids=sorted({int(i) for i,_,_ in truth}|{2})
    opts=numbers(ids)
    with TemporaryDirectory() as d:
        j=Inspect(exe,Path(d),raw)
        base=j.plan(*opts,LIVE)
        p=j.plan(*opts,MAP,LIVE)
        assert p["id"]!=base["id"] and "+inode-map/1" in p["algorithm"]
        j.run(p,grant=base["id"],fail=True)
        j.run(base,grant=p["id"],fail=True)
        assert not list(j.work.iterdir())
        r,s=j.run(p)
        assert r==j.run(p,"resume")[0]
        original,prior=j.run(base)
        assert prior["read_bytes"]==s["read_bytes"] and r["status"]=="completed",r["status"]
        rows=[v for v in r["observations"] if "fields" in v]
        assert len(rows)==len(ids)
        states=[]
        for v in rows:
            m=v["fields"]["map"]
            assert m["state"]=="root"
            compare(j,raw,v,r["geometry"])
            states.extend(slot["state"] for slot in m["slots"])
        quiet,_=j.run(j.plan(*opts,MAP))
        gone=[v for v in rows if v["allocation"]=="free"]
        assert gone and [v for v in quiet["observations"] if "fields" in v]==gone
        combined,_=j.run(j.plan(*opts,MAP,LIVE,ATTR))
        for a,b in zip(rows,combined["observations"],strict=True):
            assert b["fields"].pop("details")["state"]=="decoded" and b==a
            assert a["fields"].pop("map")
        assert r==original and j.path.read_bytes()==raw
        print("ET08j natural",size,kind,len(rows),len(gone),len(states),
            states.count("declared"),states.count("residual"),states.count("empty"),s["read_bytes"],flush=True)


def mapped(exe,unit):
    import subprocess
    src=Path(__file__).with_name("create-directory.sh")
    proc=subprocess.run(["sudo","-n","unshare","--mount","--propagation","private",
                         "/bin/bash","-s","--",str(unit),"slots"],input=src.read_bytes(),timeout=90,capture_output=True)
    assert proc.returncode==0,proc.stderr[-510:]
    raw=proc.stdout
    original=json.loads(proc.stderr.split(b"DRE_ROOTS ")[1].splitlines()[0])
    active=cleared=residual=logical=groups=0
    with TemporaryDirectory() as tmp:
        j=Inspect(exe,Path(tmp),raw)
        args=numbers(n for n,_ in original.values())
        r,s=j.run(j.plan(*args,MAP,LIVE))
        assert r["status"]=="completed",r
        rows={v["number"]:v for v in r["observations"]}
        for name,(n,runs) in original.items():
            v=rows[n]
            compare(j,raw,v,r["geometry"])
            m=v["fields"]["map"]
            slots=m["slots"]
            assert v["allocation"]==("free" if name=="gone" else "allocated")
            if name=="tree":
                assert m["header"]["depth"]==1 and slots[0]["state"]=="declared"
                # Do not confuse the tree page with a mapped file block.
                assert slots[0]["physical"] not in {v[1] for v in runs}
                groups+=1
                continue
            assert m["header"]["depth"]==0
            count={"keep":4,"cut":1,"gone":0,"reserved":1}[name]
            assert m["header"]["entries"]==count
            for k,want in enumerate(runs):
                x=slots[k]
                if k<count:
                    assert x["state"]=="declared"
                    active+=1
                elif x["state"]=="empty":
                    cleared+=1
                    continue
                elif x["state"]=="logical_only":
                    assert want[0]==x["logical"] and x["blocks"]==x["physical"]==0 and want[1]>0
                    logical+=1
                    continue
                else:
                    assert x["state"]=="residual",x
                    residual+=1
                assert [x["logical"],x["physical"],x["blocks"],x.get("unwritten",False)]==want
        assert j.path.read_bytes()==raw
        assert cleared+logical+residual==7 and active==6 and groups==1
        print("ET08j original",unit,len(rows),active,cleared,logical,residual,groups,flush=True)
    return raw,original


def variants(exe,raw,truth):
    no,runs=truth["gone"]
    rec=inode(raw,no)
    live=truth["keep"][0]
    def create(entries=1,capacity=4,depth=0,magic=0xf30a):
        b=bytearray(raw)
        struct.pack_into("<HHHHI",b,rec+40,magic,entries,capacity,depth,0x12345678)
        b[rec+52:rec+100]=bytes(48)
        return b

    def leaf(b,i,lo,n,address):
        struct.pack_into("<IHHI",b,rec+52+12*i,lo,n,address>>32,address&0xffffffff)

    def branch(b,i,lo,address):
        struct.pack_into("<IIHH",b,rec+52+12*i,lo,address&0xffffffff,address>>32,0)

    def check(b,state,extra=()):
        fix_inode(b,no)
        with TemporaryDirectory() as tmp:
            j=Inspect(exe,Path(tmp),b)
            q=j.plan(OPT,no,MAP,*extra)
            r,s=j.run(q)
            plain,small=j.run(j.plan(OPT,no,*extra))
            assert s["read_bytes"]==small["read_bytes"]
            v=r["observations"][0]
            m=v["fields"]["map"]
            assert m["state"]==state and r["status"]==("completed" if state=="root" else "partial")
            if "header" in m:compare(j,b,v,r["geometry"])
            else:assert set(m)=={"state"}
            assert j.path.read_bytes()==b and not plain["observations"][0]["fields"].get("map")
            return m.get("slots",[])

    b=create(entries=0)
    for i,(l,p,n,u) in enumerate(runs):leaf(b,i,l,n,p)
    slots=check(b,"root")
    assert all(s["state"]=="residual" for s in slots)
    for got,(lo,at,n,_) in zip(slots,runs,strict=True):
        assert [got["logical"],got["physical"],got["blocks"]]==[lo,at,n]

    b=create(depth=1)
    branch(b,0,0,15000)
    branch(b,1,10,15555)
    branch(b,2,18,2**33)
    branch(b,3,30,0)
    assert [s["state"] for s in check(b,"root",("--gap",f"{15000*4096}:4096"))]==[
        "declared","residual","residual_unbounded","logical_only"]
    for length,n,uw in ((0x7fff,0x7fff,False),(0x8000,0x8000,False),(0x8001,1,True),(0xffff,0x7fff,True)):
        b=create(entries=0)
        leaf(b,0,0,length,21)
        x=check(b,"root")[0]
        assert x["blocks"]==n and x.get("unwritten",False)==uw

    for args in (dict(entries=5),dict(capacity=0),dict(capacity=5),dict(magic=0),dict(depth=6)):
        check(create(**args),"invalid_header")
    for first,second in (
        ((0,0,500),None),((0,3,0),None),((0xffffffff,4,768),None),((0,2,16383),None),
        ((0,1,2**40),None),((5,2,20),(6,1,50)),((5,1,20),(4,1,50)),((0,3,50),(4,2,52))):
        b=create(entries=2 if second else 1)
        leaf(b,0,*first)
        if second:leaf(b,1,*second)
        assert any(x["state"]=="invalid" for x in check(b,"conflict"))
    b=create(depth=1,entries=0)
    check(b,"conflict")
    b=create(depth=2,entries=2)
    branch(b,0,0,14008)
    branch(b,1,8,14008)
    assert [s["state"] for s in check(b,"conflict")][:2]==["invalid","invalid"]
    print("ET08j synthetic 4 old addresses, missing child, 4 length boundaries, 5 bad headers, 10 conflicts",flush=True)


def controls(exe,raw,truth):
    no=truth["keep"][0]
    with TemporaryDirectory() as t:
        j=Inspect(exe,Path(t),raw)
        for opts in ((GEO,),("--list-only",),("--inspect-directories",),(OPT,no,"--save-index"),(OPT,no,"--max-write",1)):
            j.plan(MAP,*opts,fail=True)
        p=j.plan(OPT,no,MAP,LIVE)
        basic=j.plan(OPT,no,LIVE)
        rich,_=j.run(p)
        plain,_=j.run(basic)
        for plan,status,total in ((p,rich,15),(basic,plain,1)):
            f=j.work/("job-"+plan["id"])/"state.json"
            original=f.read_bytes()
            for k in range(total):
                wrapper=json.loads(original)
                v=wrapper["body"]
                fields=v["report"]["inode_inspection"]["observations"][0]["fields"]
                if k==0:
                    if "map" in fields:del fields["map"]
                    else:fields["map"]=rich["observations"][0]["fields"]["map"]
                else:
                    m=fields["map"]
                    slots=m["slots"]
                    if k==1:m["header"]["entries"]=3
                    if k==2:m["header"]["capacity"]=5
                    if k==3:m["header"]["depth"]=1
                    if k==4:m["state"]="conflict"
                    if k==5:slots.pop()
                    if k==6:slots[2]["record_offset"]+=1
                    if k==7:slots[0]["state"]="residual"
                    if k==8:slots[0]["length_raw"]+=1
                    if k==9:slots[3]["physical"]=slots[2]["physical"]
                    if k==10:slots[2]["logical"]=0
                    if k==11:slots[0]["unwritten"]=True
                    if k==12:slots[2]["index_unused"]=0
                    if k==13:fields["flags"]|=0x10000000
                    if k==14:del slots[0]["blocks"]
                wrapper["digest"]=digest(encoded(v))
                bad=encoded(wrapper)
                f.write_bytes(bad)
                j.query(plan,fail=True)
                j.run(plan,"resume",fail=True)
                assert f.read_bytes()==bad
            f.write_bytes(original)
            assert j.run(plan,"resume")[0]==status
    print("ET08j controls 5 invalid plans, 16 bad states",flush=True)

def inline(exe):
    raw,truth=make(4096,"inline")
    ids=sorted(int(i) for i,p,n in truth if n in (b"box",b"one",b"sub",b"ok"))
    assert len(ids)==4
    with TemporaryDirectory() as t:
        j=Inspect(exe,Path(t),raw)
        report,stats=j.run(j.plan(*numbers(ids),MAP,LIVE))
        assert stats["status"]=="completed"
        assert all(v["fields"]["map"]==dict(state="inline") for v in report["observations"])
    b=bytearray(raw)
    for i,n in enumerate(ids):
        at=inode(b,n)
        if i%2:
            put32(b,at+32,u32(b,at+32)|0x80000)
        else:
            put32(b,at+32,u32(b,at+32)&~0x10000000)
        fix_inode(b,n)
    with TemporaryDirectory() as t:
        j=Inspect(exe,Path(t),b)
        report,stats=j.run(j.plan(*numbers(ids),MAP,LIVE))
        assert stats["status"]=="partial"
        assert all(v["fields"]["map"]==dict(state="unsupported") for v in report["observations"])
    print("ET08j inline 4 inline and 4 ambiguous flags, no slot fields",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("use a private remote lab")
    exe=Path(sys.argv[1]).resolve()
    for size in (1024,2048,4096):
        raw,old=mapped(exe,size)
        if size==4096:
            variants(exe,raw,old)
            controls(exe,raw,old)
            inline(exe)
        for kind in ("small","legacy"):
            raw,truth=on_disk(size,kind)
            natural(exe,raw,truth,size,kind)
    if os.getenv("DRE_INODE_REFERENCE"):print("ET08j reference matched")

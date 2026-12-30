"""XF07l. Exchange-enabled clean volumes, post-exchange mappings only."""
from hashlib import sha256, shake_256
import json
import os
from pathlib import Path
import struct
import sys

from restart import Job, snapshot
from xfsowners import Map, UNWRITTEN
from xfsdevices import CURRENT_XFS, create, listing, require_lab, retained_case, spec, trial, write_at
from xfsrefcount import read_at, reseal

ARGS=("--method","current","--include-live")
JOBS=("--driver","xfs",*ARGS)
SIZES=dict(alpha=19,beta=21,gamma=9,delta=9,kept=5,removed=7)


def coordinates(ranges,unit):
    out=[]
    for logical,physical,n in ranges:
        assert logical==len(out)*unit and physical%unit==n%unit==0 and n>0
        out.extend(range(physical,physical+n,unit))
    return out


def expected(root,unit):
    logs=list(map(json.loads,(root/"exchange").read_text().splitlines()))
    old={v["name"]:v for v in logs if v["stage"]=="before"}
    new={v["name"]:v for v in logs if v["stage"]=="after"}
    assert len(logs)==11 and set(old)==set(SIZES) and set(new)==set(old)-{"removed"}
    assert len({v["ino"] for v in old.values()})==6
    originals={k:shake_256(("pair-"+k).encode()).digest(n*4096) for k,n in SIZES.items()}
    data,blocks={},{}
    for key,rec in old.items():
        b=originals[key]
        assert sha256(b).hexdigest()==rec["digest"]
        data[key]=[b[i:i+unit] for i in range(0,len(b),unit)]
        blocks[key]=coordinates(rec["extent"],unit)
        assert len(blocks[key])==len(data[key])
    # Reconstruct by destination, independently of the fixture's operations.
    truth={}
    for table in (data,blocks):
        a,b=table["alpha"],table["beta"]
        r=4096//unit
        table["alpha"]=a[:r]+b[4*r:9*r]+a[6*r:14*r]+b[13*r:15*r]+a[16*r:]
        table["beta"]=b[:4*r]+a[r:6*r]+b[9*r:13*r]+a[14*r:16*r]+b[15*r:]
        table["gamma"],table["delta"]=table["delta"],table["gamma"]
    with (root/"image").open("rb") as stream:
        for key,rec in new.items():
            assert rec["ino"]==old[key]["ino"]
            value=b"".join(data[key])
            assert sha256(value).hexdigest()==rec["digest"]
            assert (value==originals[key])==(key=="kept")
            assert blocks[key]==coordinates(rec["extent"],unit)
            for physical,part in zip(blocks[key],data[key],strict=True):
                stream.seek(physical)
                assert stream.read(unit)==part
            truth[str(rec["ino"])]=(key,value,blocks[key])
    return truth


def verify(r,bodies,truth,unit):
    rows={c["id"]:c for c in r["candidates"]}
    assert len(r["candidates"])==len(rows)==len(bodies)==len(truth)==len(r["receipts"])
    assert r["summary"]["written"]==sum(len(v[1]) for v in truth.values())
    seen=set()
    for rec,actual in zip(r["receipts"],bodies,strict=True):
        c=rows.pop(rec["candidate_id"])
        obj=c["file"]
        name,value,owners=truth[obj["key"]["object"]]
        assert name not in seen
        seen.add(name)
        assert obj["status"]=="live" and not (obj["key"].get("snapshot") or obj["key"].get("stream"))
        assert c["grade"]=="mapped" and not c.get("missing") and c["readable"]==obj["size"]==len(value)
        assert value==actual and rec["verified"] and rec["sha256"]==sha256(value).hexdigest()
        assert rec["logical"]==dict(offset=0,length=len(value))
        assert all(l["proven"] and l["visibility"]=="visible" for l in obj["links"])
        assert {l["path"] for l in obj["links"]}==({"work/alpha","alias"} if name=="alpha" else {"work/"+name})
        assert all(s["state"]=="data" and s["member"]=="data" for s in obj["runs"])
        assert all(s["state"]=="data" and s["source_id"]=="main" for s in c["content"])
        for seq in (obj["runs"],c["content"]):
            assert owners==coordinates([(s["offset"],s["physical"],s["length"]) for s in seq],unit)
        checks={(e["check"],e["result"]) for e in obj["evidence"]}
        assert {("XFS range exchange","current"),("XFS reverse mapping","corroborated")}<=checks


def scope(exe,root,doc,truth,unit,report):
    listing(exe,root,doc,"--method","current",invalid=True)
    for args in (("--include-live",),("--include-live","--method","no-log"),
                 ("--method","journal",),("--include-live","--method","user-xattr")):
        got=listing(exe,root,doc,*args)
        assert not got.get("candidates") and got["filesystems"][0]["status"]=="unsupported"
    j=Job(exe,None,root/"index",doc,JOBS)
    p=j.plan("--list-only","--save-index")
    j.call("run",p)
    r=j.report(p)
    assert not r.get("receipts") and not list(j.out.iterdir())
    index=r["summary"]["index_id"]
    obj,=[c for c in r["candidates"] if truth[c["file"]["key"]["object"]][0]=="alpha"]
    one=j.plan("--from-index",index,"--candidate",obj["id"])
    j.call("run",one)
    assert j.files(one,j.report(one))==[truth[obj["file"]["key"]["object"]][1]]
    j.args=("--driver","xfs","--include-live")
    wrong=j.plan("--from-index",index)
    j.call("run",wrong,fail=True)
    assert not j.output(wrong).exists()
    if worker:=os.getenv("DRE_RESTART_TEST"):
        for event in ("filesystem-batch","published"):
            j=Job(exe,worker,root/event,doc,JOBS)
            p=j.plan()
            j.stop(p,event)
            j.call("resume",p)
            got=j.report(p)
            verify(got,j.files(p,got),truth,unit)
            assert got["candidates"]==report["candidates"]
            saved=snapshot(j.output(p))
            j.call("resume",p)
            assert saved==snapshot(j.output(p))
    print("XF07l grants",5,1,1,2 if worker else 0,flush=True)


def gaps(doc,pos):
    fresh=json.loads(json.dumps(doc))
    fresh["members"][0]["gaps"]=[dict(offset=pos,length=1)]
    return fresh


def faults(exe,root,doc,unit,sector,truth):
    image=root/"image"
    sb=read_at(image,0,sector)
    assert int.from_bytes(sb[4:8],"big")==unit and int.from_bytes(sb[102:104],"big")==sector
    assert sb[219]&64 and sb[215]&6==6
    def empty(variant):
        report=listing(exe,root,variant,*ARGS)
        assert not report.get("candidates"),str(report["filesystems"])[:370]
    for pos,mask in ((219,16),(219,128),(218,1),(219,1),(215,4),(215,2),(215,16),(223,1),(126,1)):
        changed=sb.copy()
        changed[pos]^=mask
        reseal(changed,224)
        try:
            write_at(image,0,changed)
            empty(doc)
        finally:
            write_at(image,0,sb)
    log=int.from_bytes(sb[48:56],"big")*unit
    assert read_at(image,log,4)==bytes.fromhex("feedbabe")
    empty(gaps(doc,log+32))
    # The first allocation group holds these test files. Do not assume
    # the other groups are also invalid on a localized metadata fault.
    group=int.from_bytes(sb[84:88],"big")*unit
    assert all(0<=pos<group for _,_,v in truth.values() for pos in v)
    header=read_at(image,sector,sector)
    for at,magic in ((24,b"RMB3"),(88,b"R3FC")):
        pos=int.from_bytes(header[at:at+4],"big")*unit
        assert read_at(image,pos,4)==magic
        r,b=trial(exe,root,gaps(doc,pos+52),*ARGS)
        assert not b and not r["summary"]["written"],str(r["filesystems"])[:370]
        assert all(c["readable"]==0 for c in r.get("candidates") or [])
    print("XF07l invalid",unit,sector,9,1,2,flush=True)


def mismatches(exe,root,doc,truth):
    # Change ownership of exactly one exchanged block on a synthetic copy,
    # preserving all other allocations and the rmap block checksum.
    tree=Map(root)
    alpha,=[int(k) for k,val in truth.items() if val[0]=="alpha"]
    beta,=[int(k) for k,val in truth.items() if val[0]=="beta"]
    key=str(alpha)
    target=truth[key][2][3]//4096
    previous,=[r for r in tree.rows if r[2]==alpha and r[0]<=target<r[0]+r[1]]
    pos,count,_,off=previous
    assert off+target-pos==3
    sides=[]
    if pos<target:
        sides.append((pos,target-pos,alpha,off))
    if pos+count>target+1:
        sides.append((target+1,pos+count-target-1,alpha,4))
    def fragments(variant,missing,length):
        r,b=trial(exe,root,variant,*ARGS,"--allow-partial")
        index={c["id"]:c for c in r["candidates"]}
        assert len(index)==5
        found={}
        for rec,payload in zip(r["receipts"],b,strict=True):
            item=index[rec["candidate_id"]]
            number=item["file"]["key"]["object"]
            raw=truth[number][1]
            start=rec["logical"]["offset"]
            end=start+rec["logical"]["length"]
            assert rec["verified"] and payload==raw[start:end] and start<end
            assert rec["sha256"]==sha256(payload).hexdigest()
            assert item["grade"]==("partial" if number==key else "mapped")
            if number==key:
                assert rec["file"].endswith(".part")
                assert end<=missing or start>=missing+length
            found.setdefault(number,[]).append((start,end))
        assert set(found)==set(truth)
        for number,parts in found.items():
            cursor=0
            for start,end in sorted(parts):
                if number==key and cursor==missing:
                    cursor+=length
                assert start==cursor
                cursor=end
            assert cursor==len(truth[number][1])
        assert sum(map(len,b))==258048-length
    for owner,logical in ((alpha,66),(beta,77),(alpha,UNWRITTEN|3)):
        with tree.edit([*sides,(target,1,owner,logical)],previous):
            r,b=trial(exe,root,doc,*ARGS)
            assert sorted(b)==sorted(v[1] for n,v in truth.items() if n!=key)
            fragments(doc,3*4096,4096)
    fragments(gaps(doc,target*4096+404),3*4096+404,1)
    print("XF07l localized",3,4,253952,258047,flush=True)


def upgrade(exe,old,root,doc,previous="40",label="exchange",args=JOBS):
    j=Job(exe,None,root/"upgrade",doc,args)
    jobs,indices=[],[]
    for binary,version in ((old,previous),(exe,CURRENT_XFS)):
        j.exe=binary
        p=j.plan("--list-only","--save-index")
        j.call("run",p)
        report=j.report(p)
        assert report["filesystems"][0]["driver"]==dict(name="xfs",version=version)
        jobs.append(p)
        indices.append(report["summary"]["index_id"])
    assert indices[0]!=indices[1] and jobs[0]["id"]!=jobs[1]["id"]
    for binary,i in ((old,1),(exe,0)):
        j.exe=binary
        j.call("resume",jobs[i],fail=True)
        j.call("run",j.plan("--from-index",indices[i]),fail=True)
        assert not list(j.out.iterdir())
    print(label,"upgrade",previous,CURRENT_XFS,4,flush=True)


def check(exe,old,root,mode,unit,sector):
    create(root,mode)
    doc=spec(root,None)
    truth=expected(root,unit)
    if old:
        prev,b=trial(old,root,doc,*ARGS)
        assert not b and not prev.get("candidates") and prev["filesystems"][0]["status"]=="unsupported"
        print("previous",mode,0,flush=True)
    result,bodies=trial(exe,root,doc,*ARGS)
    verify(result,bodies,truth,unit)
    print("XF07l clean",unit,sector,len(bodies),sum(map(len,bodies)),sum(len(v[2]) for v in truth.values()),flush=True)
    faults(exe,root,doc,unit,sector,truth)
    if mode=="xexchange":
        scope(exe,root,doc,truth,unit,result)
        mismatches(exe,root,doc,truth)
        if old:
            upgrade(exe,old,root,doc)


if __name__=="__main__":
    require_lab()
    binary=Path(sys.argv[1]).resolve(strict=True)
    prior=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for mode,unit,sector in (("xexchange",4096,512),("xexchange1k",1024,512),("xexchange4k",4096,4096)):
        with retained_case(mode) as root:
            check(binary,prior,root,mode,unit,sector)

"""XF03g. Link targets stay byte streams, including cycles and invalid UTF-8."""
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import struct
import sys
from tempfile import TemporaryDirectory

from restart import Job, snapshot
from xfsattrleaf import edit
from xfsdatareleased import xfs_info
from xfsdevices import create, listing, require_lab, spec, trial
from xfsowners import Map
from xfsrefcount import headers, read_at

ARGS=("--method","link-target","--include-live")
TARGETS={ "relative":b"body","up":b"../outside","absolute":b"/dre-sample-no-target/item",
            "raw":b"item-\xff","self":b"self","cycle-a":b"cycle-b","cycle-b":b"cycle-a",
            **{f"long-{length}":(b"item/segment-"*90)[:length] for length in (336,337,968,969,1023)},
            "retired":b"prior"}


def originals(root):
    path=root/"image"
    unit,sector,*_=headers(path)
    rows={}
    live={}
    locations={}
    for line in (root/"links").read_text().splitlines():
        tag,name,key,size,digest=line.split()
        assert tag=="DRE_LINK" and name not in rows
        rows[name]=int(key)
        data=TARGETS[name]
        assert len(data)==int(size) and digest==sha256(data).hexdigest()
        if name=="retired":
            continue
        # Both AG and inode strides are powers of two on the test images.
        pos=rows[name]*512
        raw=read_at(path,pos,512)
        assert raw[:2]==b"IN" and int.from_bytes(raw[152:160],"big")==rows[name]
        if len(data)<=336:
            assert raw[5]==1 and raw[176:176+len(data)]==data
            places=[(0,len(data),pos+176)]
        else:
            assert raw[5]==2
            info=xfs_info(path,"inode "+key,"bmap -d")
            recs=re.findall(r"^data offset (\d+) startblock (\d+) \(\d+/\d+\) count (\d+) flag 0",info,re.M)
            assert recs
            blocks=total=0
            places=[]
            for record in recs:
                logical,first,count=map(int,record)
                at=first*unit
                b=read_at(path,at,count*unit)
                valid=min(len(data)-total,len(b)-56)
                assert logical==blocks and valid>0 and b[:4]==b"XSLM"
                assert struct.unpack_from(">II",b,4)==(total,valid)
                assert b[56:56+valid]==data[total:total+valid]
                places.append((total,valid,at+56))
                blocks+=count
                total+=valid
            assert blocks==1+(len(data)-1)//(unit-56) and total==len(data)
        locations[name]=places
        live[rows[name]]=name
    assert set(rows)==set(TARGETS) and len(set(rows.values()))==len(rows)
    assert len(live)==12 and len(locations)==12 and len(locations["long-1023"])==1
    return rows,live,locations,unit,sector


def examine(report,bodies,live,locations,broken=None):
    entries={}
    names=set()
    for c in report.get("candidates") or []:
        obj=c["file"]
        key=obj["key"]
        name=live[int(key["object"])]
        assert c["id"] not in entries and name not in names
        names.add(name)
        assert key["stream"]=="symlink.target" and key["generation"] and obj["status"]=="live"
        assert obj["size"]==len(TARGETS[name])
        links={v["path"] for v in obj["links"] if v["proven"]}
        assert links==({"d/relative","d/alias"} if name=="relative" else {"d/"+name})
        check,=[e for e in c["evidence"] if e["check"]=="XFS symlink target"]
        if name==broken:
            assert c["grade"]=="partial" and not c.get("readable")
            assert check["result"]=="incomplete"
            r,=obj["runs"]
            assert r["state"]=="missing" and r["offset"]==0 and r["length"]==obj["size"] and not r.get("physical")
            continue
        assert c["grade"]=="mapped" and check["result"]=="corroborated"
        for r,(off,size,pos) in zip(obj["runs"],locations[name],strict=True):
            assert r["state"]=="data" and r["member"]=="data"
            assert (r["offset"],r["length"],r["physical"])==(off,size,pos)
        entries[c["id"]]=name
    assert names==set(live.values()) and len(entries)==len(bodies)
    for rec,payload in zip(report["receipts"],bodies,strict=True):
        name=entries.pop(rec["candidate_id"])
        assert payload==TARGETS[name] and sha256(payload).hexdigest()==rec["sha256"] and rec["verified"]
        assert rec["logical"]==dict(offset=0,length=len(payload))
        assert "/" not in rec["file"] and not rec["file"].endswith(".part")
    assert not entries
    assert "dre-sample-no-target" not in json.dumps(report)
    return sum(len(v) for v in bodies)


def scope(exe,root,doc,ids,live,locations):
    for invalid in (("--method","link-target"),(*ARGS,"--method","standard"),(*ARGS,"--method","user-xattr"),
                    (*ARGS,"--method","journal")):
        listing(exe,root,doc,*invalid,invalid=True)
    for opts in (("--directory","sibling"),("--object",str(ids["retired"]))):
        r,b=trial(exe,root,doc,*ARGS,*opts)
        assert not b and not r["summary"]["written"]
    selected=ids["relative"]
    r,b=trial(exe,root,doc,*ARGS,"--object",str(selected))
    assert b==[b"body"] and examine(r,b,{selected:"relative"},locations)==4
    j=Job(exe,None,root/"index",doc,("--driver","xfs",*ARGS))
    p=j.plan("--list-only","--save-index")
    j.call("run",p)
    r=j.report(p)
    assert not r.get("receipts") and not list(j.out.iterdir())
    key=r["summary"]["index_id"]
    c,=[c for c in r["candidates"] if int(c["file"]["key"]["object"])==ids["raw"]]
    choose=j.plan("--from-index",key,"--candidate",c["id"])
    j.call("run",choose)
    assert j.files(choose,j.report(choose))==[TARGETS["raw"]]
    for other in ((),("--method","user-xattr")):
        j.args=("--driver","xfs","--include-live",*other)
        wrong=j.plan("--from-index",key)
        j.call("run",wrong,fail=True)
        assert not j.output(wrong).exists()
    worker=os.getenv("DRE_RESTART_TEST")
    if worker:
        for event in ("filesystem-batch","published"):
            w=Job(exe,worker,root/event,doc,("--driver","xfs",*ARGS))
            plan=w.plan()
            w.stop(plan,event)
            w.call("resume",plan)
            result=w.report(plan)
            output=w.output(plan)
            paths=list(output.iterdir())
            assert len(paths)==12 and all(not p.is_symlink() and p.is_file() for p in paths)
            assert examine(result,w.files(plan,result),live,locations)==3697
            saved=snapshot(output)
            w.call("resume",plan)
            assert snapshot(output)==saved
    print("XF03g grants",4,2,1,2,2 if worker else 0,flush=True)


def run(exe,root,mode,prior):
    create(root,mode)
    doc=spec(root,None)
    image=root/"image"
    ids,live,locations,unit,sector=originals(root)
    name="long-1023"
    pos=locations[name][0][2]-56
    inline="relative"
    home=ids[inline]*512

    def check(variant=doc,*,bad=False,omit=None):
        r,b=trial(exe,root,variant,*ARGS,"--allow-partial")
        want={n:k for n,k in live.items() if k!=omit}
        return examine(r,b,want,locations,name if bad else None)

    r,data=trial(exe,root,doc,"--include-live")
    assert data==[b"unrelated regular data"] and not any(c["file"]["key"].get("stream") for c in r["candidates"])
    if prior:
        _,before=trial(prior,root,doc,"--include-live")
        assert before==data
        listing(prior,root,doc,*ARGS,invalid=True)
        print("XF03g prior",mode,len(data),flush=True)
    r,data=trial(exe,root,doc,*ARGS,"--directory","d")
    assert examine(r,data,live,locations)==3697
    print("XF03g healthy",mode,unit,sector,len(data),sum(map(len,data)),sum(len(c["file"]["links"]) for c in r["candidates"]),flush=True)
    variant=spec(root,None)
    variant["members"][0]["gaps"]=[dict(offset=pos+56+1022,length=1)]
    assert check(variant,bad=True)==2674
    variant["members"][0]["gaps"]=[dict(offset=home+177,length=1)]
    assert check(variant,omit=inline)==3693
    print("XF03g gaps",mode,2674,3693,flush=True)
    if mode!="xlinks":
        return
    scope(exe,root,doc,ids,live,locations)
    page=read_at(image,pos,unit)
    defects=[(56,1,False),(0,1),(7,1),(11,1),(25,1),(39,1),(47,1),(48,128),(52,128),(56,page[56])]
    for m in defects:
        with edit(image,pos,page,*m):
            assert check(bad=True)==2674
    inode=read_at(image,home,512)
    changes=[(100,1,False),(159,1),(177,inode[177]),(63,4),(62,2),(5,3),(82,255),(19,3)]
    for offset,mask,*keep in changes:
        with edit(image,home,inode,offset,mask,not keep,checksum=100):
            assert check(omit=inline)==3693
    print("XF03g damaged",len(defects),len(changes),flush=True)
    m=Map(root)
    row,=[r for r in m.rows if r[0]==pos//unit and r[2]==ids[name]]
    assert row[1]==1 and row[3]==0
    for rows in ([],[(row[0],1,ids["up"],0)],[(row[0],1,ids[name],1)]):
        with m.edit(rows,row):
            assert check(bad=True)==2674
    assert check()==3697
    print("XF03g owners",3,len(live),flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    prior=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for mode in ("xlinks","xlinks1k","xlinks4k"):
        with TemporaryDirectory() as tmp:
            run(exe,Path(tmp),mode,prior)

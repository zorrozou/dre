"""XF03e. Opt-in XFS user attributes, recovery and authorization."""
from hashlib import sha256, shake_256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from urllib.parse import quote_from_bytes

from restart import Job, snapshot
from xfsdatareleased import xfs_info
from xfsdevices import create, listing, require_lab, spec, trial, write_at
from xfsrefcount import read_at, reseal

ARGS=("--include-live","--method","user-xattr")
SMALL={b"note":b"alpha",b"empty":b"",b"binary":bytes(range(33)),b"folder/item":b"/a/b",
       b"%FF":b"percent",b"\xff":b"last",bytes.fromhex("e6a087e7adbe"):b"tag"}
JOBS=("--driver","xfs",*ARGS)


def sources(root,many=False,*,entries=None):
    expected={"small":SMALL,"zero":{b"note":b"zero"},"plain":{},
              "large":{b"blob":shake_256(b"blob").digest(4901)},"retire":{b"gone":b"prior"}}
    if many:
        expected={f"part-{i}":{f"key-{j}".encode():f"sample-{i}-{j}".encode() for j in range(7)} for i in range(19)}
    if entries is not None:
        expected=entries
    ids={}
    truth={}
    for row in (root/"attributes").read_text().splitlines():
        tag,name,*fields=row.split()
        if tag=="DRE_ATTR":
            assert name in expected and name not in ids
            ids[name]=int(fields[0])
            assert int(fields[1])==len(expected[name])
            continue
        assert tag=="DRE_VALUE"
        key=bytes.fromhex(fields[0])
        value=expected[name][key]
        assert [str(len(value)),sha256(value).hexdigest()]==fields[1:]
        pair=(ids[name],"xattr.user."+quote_from_bytes(key,safe=""))
        assert pair not in truth
        truth[pair]=value
    assert set(ids)==set(expected) and len(set(ids.values()))==len(ids)
    assert len(truth)==sum(map(len,expected.values()))
    return truth,ids


def items(report):
    by_id={}
    for c in report.get("candidates") or []:
        obj=c["file"]
        k=obj["key"]
        assert obj["status"]=="live" and k["generation"] and c["grade"]=="mapped"
        assert any(v["check"]=="XFS user attribute" for v in c["evidence"])
        assert any(v["check"]=="XFS attribute home" for v in c["evidence"])
        assert c["id"] not in by_id
        by_id[c["id"]]=(int(k["object"]),k["stream"])
    assert len(by_id)==len(set(by_id.values()))
    return by_id


def verify(root,report,data,want,ids):
    by_id=items(report)
    assert set(by_id.values())==set(want) and len(data)==len(want)
    objects={c["id"]:c["file"] for c in report["candidates"]}
    names={v:k for k,v in ids.items()}
    with (root/"image").open("rb") as image:
        for rec,value in zip(report["receipts"],data,strict=True):
            obj=objects.pop(rec["candidate_id"])
            pair=by_id[rec["candidate_id"]]
            name=names[pair[0]]
            assert value==want[pair] and len(value)==obj["size"]
            assert rec["verified"] and rec["sha256"]==sha256(value).hexdigest()
            assert rec["logical"]==dict(offset=0,length=len(value))
            assert not Path(rec["file"]).is_absolute() and "/" not in rec["file"]
            assert {x["path"] for x in obj["links"] if x["proven"]}==({"d/small","d/alias"} if name=="small" else {"d/"+name})
            if not value:
                assert not obj.get("runs")
                continue
            if name=="large":
                cursor=0
                for r in obj["runs"]:
                    assert r["offset"]==cursor and r["state"]=="data"
                    image.seek(r["physical"]-56)
                    assert image.read(4)==b"XARM"
                    image.seek(r["physical"])
                    assert image.read(r["length"])==value[cursor:cursor+r["length"]]
                    cursor+=r["length"]
                assert cursor==len(value)
                continue
            run,=obj["runs"]
            assert run["state"]=="data" and run["length"]==len(value) and run["offset"]==0
            # Both fixture geometries have a power-of-two AG stride.
            pos=pair[0]*512
            assert pos+176<=run["physical"]<=pos+512-len(value)
            image.seek(run["physical"])
            assert image.read(len(value))==value
    assert not objects


def faults(exe,root,doc,ids,want):
    path=root/"image"
    number=ids["small"]
    other={k:v for k,v in want.items() if k[0]!=number}
    pos=number*512
    raw=read_at(path,pos,512)
    assert raw[:2]==b"IN" and raw[83]==1
    start=176+8*raw[82]
    assert raw[start+4:start+11]==b"\x04\x05\x00note"
    def attempt(variant,allowed):
        report,data=trial(exe,root,variant,*ARGS)
        verify(root,report,data,allowed,ids)
        return report
    gap=spec(root,None)
    gap["members"][0]["gaps"]=[dict(offset=pos+start+13,length=1)]
    attempt(gap,other)
    # Checksum, identity, fork offset, format, number of extents,
    # list length, count, name, value, unknown and incomplete flags.
    changes=((100,1,False),(159,1,True),(82,255,True),(83,3,True),(79,1,True),
             (start,255,True),(start+2,1,True),(start+3,1,True),(start+4,4,True),
             (start+5,255,True),(start+6,128,True),(start+6,6,True),(start+7,ord("n"),True))
    for where,mask,seal in changes:
        b=bytearray(raw)
        b[where]^=mask
        if seal:
            reseal(b,100)
        try:
            write_at(path,pos,b)
            attempt(doc,other)
        finally:
            write_at(path,pos,raw)
    filtered={k:v for k,v in want.items() if k!=(number,"xattr.user.note")}
    for flag in (2,4,8):
        b=bytearray(raw)
        b[start+6]=flag
        reseal(b,100)
        try:
            write_at(path,pos,b)
            attempt(doc,filtered)
        finally:
            write_at(path,pos,raw)
    assert read_at(path,pos,512)==raw
    attempt(doc,want)
    assert len(other)==2 and any(k[0]==ids["large"] for k in other)
    print("XF03e isolation",len(changes),1,3,sum(k[0]==ids["zero"] for k in other),flush=True)


def scope(exe,root,doc,ids,want):
    for args in (("--method","user-xattr"), (*ARGS,"--method","standard"),
                 (*ARGS,"--method","no-log"),(*ARGS,"--method","released")):
        listing(exe,root,doc,*args,invalid=True)
    for args in (("--directory","sibling"),("--object",str(ids["retire"]))):
        r,b=trial(exe,root,doc,*ARGS,*args)
        assert not b and not r["summary"]["written"]
    item=(ids["small"],"xattr.user.binary")
    r,b=trial(exe,root,doc,*ARGS,"--object",str(ids["small"]),"--match-sha256",sha256(want[item]).hexdigest())
    assert b==[want[item]]
    j=Job(exe,None,root/"index",doc,JOBS)
    p=j.plan("--list-only","--save-index")
    j.call("run",p)
    r=j.report(p)
    assert not r.get("receipts") and not list(j.out.iterdir())
    idx=r["summary"]["index_id"]
    candidate,=[c["id"] for c in r["candidates"] if c["file"]["key"]["stream"]=="xattr.user.binary"]
    one=j.plan("--from-index",idx,"--candidate",candidate)
    j.call("run",one)
    assert j.files(one,j.report(one))==[want[item]]
    j.args=("--driver","xfs","--include-live")
    wrong=j.plan("--from-index",idx)
    j.call("run",wrong,fail=True)
    assert not j.output(wrong).exists()
    print("XF03e grants",4,2,1,1,flush=True)


def batch(exe,root):
    create(root,"xattrmany")
    doc=spec(root,None)
    want,ids=sources(root,True)
    report,bodies=trial(exe,root,doc,*ARGS)
    verify(root,report,bodies,want,ids)
    assert len(want)==133 and report["filesystems"][0]["batches"]==2
    worker=os.getenv("DRE_RESTART_TEST")
    if worker:
        for event in ("filesystem-batch","published"):
            j=Job(exe,worker,root/event,doc,JOBS)
            p=j.plan()
            interrupted=j.stop(p,event)
            if event=="filesystem-batch":
                assert len(interrupted["candidates"])==128 and interrupted["filesystems"][0]["cursor"]&0xffff==2
            j.call("resume",p)
            q=j.report(p)
            verify(root,q,j.files(p,q),want,ids)
            assert q["candidates"]==report["candidates"]
            saved=snapshot(j.output(p))
            j.call("resume",p)
            assert saved==snapshot(j.output(p))
    print("XF03e batch",len(want),2,2 if worker else 0,flush=True)


def check(exe,root,mode):
    create(root,mode)
    doc=spec(root,None)
    truth,ids=sources(root)
    want={k:v for k,v in truth.items() if k[0] in (ids["small"],ids["zero"])}
    raw=xfs_info(root/"image","inode "+str(ids["small"]),"p core.forkoff core.aformat a")
    assert "core.aformat = 1 (local)" in raw and "a.sfattr.hdr.count = 7" in raw
    r,main=trial(exe,root,doc,"--include-live")
    assert not any(c["file"]["key"].get("stream") for c in r["candidates"])
    assert {b"file data",b"",b"large data fork",b"ordinary"}<=set(main)
    if len(sys.argv)>2:
        prior=Path(sys.argv[2]).resolve(strict=True)
        older,baseline=trial(prior,root,doc,"--include-live")
        assert sorted(baseline)==sorted(main) and len(r["candidates"])==len(older["candidates"])
        listing(prior,root,doc,*ARGS,invalid=True)
        print("XF03e prior",mode,len(main),flush=True)
    report,bodies=trial(exe,root,doc,*ARGS,"--directory","d")
    want.update({k:v for k,v in truth.items() if k[0]==ids["large"]})
    verify(root,report,bodies,want,ids)
    assert len(want)==9 and sum(map(len,bodies))==4961
    short=[v for k,v in want.items() if k[0]!=ids["large"]]
    external=[v for k,v in want.items() if k[0]==ids["large"]]
    print("XF03e values",mode,len(short),sum(map(len,short)),len(SMALL),1,flush=True)
    print("XF03f additional",mode,len(external),sum(map(len,external)),flush=True)
    faults(exe,root,doc,ids,want)
    if mode=="xattr":
        scope(exe,root,doc,ids,want)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    for mode in ("xattr","xattr1k"):
        with TemporaryDirectory() as tmp:
            check(exe,Path(tmp),mode)
    with TemporaryDirectory() as tmp:
        batch(exe,Path(tmp))

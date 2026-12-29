"""CP02d. A payload ceiling may shorten one explicitly authorized part."""
import copy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest,record
from preview import Pair
from queryreports import audit,BODY,GZIP,LUCENE
from restart import Job,snapshot
from xfsphases import XFS,HISTORY,FRAG,MIB,LOST,FRAGMENTS,kernel_image,require_lab

CUT="--copy-to-limit"
PART="--allow-partial"
WRITE="--max-write"


def limit(n):return (CUT,WRITE,str(n))


def files(folder,r):
    items=r.get("receipts") or []
    assert {a["file"] for a in items}==set(snapshot(folder))
    result=[]
    for a in items:
        body=(folder/a["file"]).read_bytes()
        assert a["verified"] and a["sha256"]==digest(body) and len(body)==a["logical"]["length"]
        result.append((a,body))
    assert sum(len(b) for _,b in result)==r["summary"]["written"]
    return result


def expected(prefix,n):
    # Use the verified output from the same source without a ceiling.
    # Do not reuse the implementation's reported count or cut point.
    want=[]
    for a,b in prefix:
        if len(b)<=n:
            want.append((a,b))
            n-=len(b)
            continue
        if n:
            rec=copy.deepcopy(a)
            b=b[:n]
            rec["limited_from"]=a["logical"]["length"]
            rec["logical"]["length"]=n
            rec["file"]=a["candidate_id"]+f'.at-{a["logical"]["offset"]:016x}.limit.part'
            rec["sha256"]=digest(b)
            want.append((rec,b))
        break
    return want


def inspect(full,cap,preview,direct,where):
    want=expected(full,cap)
    got=files(where,direct)
    assert want==got
    s=direct["summary"]
    total=sum(len(b) for _,b in full)
    bounded=min(total,cap)
    assert s["written"]==bounded
    if cap<total:assert s["status"]=="partial"
    shape=s["copy_limit"]
    assert shape==preview["summary"]["copy_limit"]
    assert shape["limit"]==cap and shape["eligible_files"]==len(full) and shape["eligible_bytes"]==total
    assert shape["planned_files"]==len(got) and shape["planned_bytes"]==bounded and shape["omitted_bytes"]==total-bounded
    pred=preview["summary"]["preview"]
    assert pred["bytes"]==bounded and pred["files"]==len(got)
    assert pred["fragments"]==sum(a["file"].endswith(".part") for a,_ in got)
    assert not preview.get("receipts") and not preview["summary"]["written"]
    assert preview.get("candidates")==direct.get("candidates")
    cuts=[a for a,_ in got if "limited_from" in a]
    if cuts:
        last,=cuts
        assert last==got[-1][0] and last["candidate_id"]==shape["cut_candidate"]
        assert last["limited_from"]==shape["cut_from"]>shape["cut_to"]==last["logical"]["length"]>0
        assert last["logical"]["offset"]==shape.get("cut_offset",0)
    else:
        assert not set(shape).intersection(("cut_candidate","cut_offset","cut_from","cut_to"))
    return got


def pair(j,opts,full,n,*,reuse=True):
    review=j.plan(*opts,*limit(n),"--report-only")
    preview=j.run(review)
    assert not (j.target/("job-"+review["id"])).exists()
    p=j.plan(*opts,*limit(n))
    folder=j.target/("job-"+p["id"])
    direct=j.run(p)
    got=inspect(full,n,preview,direct,folder)
    for grant in (review,p):
        stats,rows=audit(j.exe,j.ref(grant))
        assert stats["copy_limit"]==direct["summary"]["copy_limit"]
        if n<sum(len(b) for _,b in full):
            assert any(a.get("copy_limited") and not a["whole"] for a in rows)
    if reuse:
        before=snapshot(folder)
        assert j.run(p,"resume")["receipts"]==direct["receipts"]
        assert before==snapshot(folder)
        assert j.run(review,"resume")["summary"]["preview"]==preview["summary"]["preview"]
    return p,got


def baseline(j,opts):
    p=j.plan(*opts)
    r=j.run(p)
    assert "copy_limit" not in r["summary"]
    return p,r,files(j.target/("job-"+p["id"]),r)


def kernels(exe):
    with TemporaryDirectory() as t:
        root=Path(t)
        source=kernel_image("xfs")
        j=Pair(exe,root,source)
        opts=(*XFS,*HISTORY,PART)
        before,r,full=baseline(j,opts)
        assert sorted(b for _,b in full)==sorted(LOST+FRAGMENTS)
        n=sum(len(b) for _,b in full)
        default=j.plan(*opts,WRITE,str(MIB))
        j.run(default,fail=True)
        stopped=cli(exe,"query",*j.ref(default))
        assert stopped["summary"]["status"]=="budget_exhausted"
        size=stopped["summary"]["written"]
        assert 0<=size<MIB
        for cap in (1,MIB,n-1,n,n+11):
            p,got=pair(j,opts,full,cap)
            if cap==MIB:
                assert size+len(got[-1][1])==MIB
                print("CP02d XFS capped",size,"plus",len(got[-1][1]),"total",MIB,"of",n,flush=True)
                page=cli(exe,"query",*j.ref(p),"--compare",before["id"])
                assert page["counts"]["before"]["written"]==n and page["counts"]["after"]["written"]==MIB
                assert any(row.get("after",{}).get("copy_limited") for row in page["items"])
        share=next(c for c in r["candidates"] if c["grade"]=="partial")
        selected=(*opts,"--object",share["file"]["key"]["object"])
        _,_,spans=baseline(j,selected)
        assert [a["logical"]["offset"] for a,_ in spans]==[0,2*MIB]
        for cap in (MIB,MIB+17):
            p,got=pair(j,selected,spans,cap)
            if cap>MIB:
                assert got[-1][0]["logical"]=={"offset":2*MIB,"length":17}
        index=j.run(j.plan(*XFS,*HISTORY,"--list-only","--save-index"))["summary"]["index_id"]
        pair(j,(*selected,"--from-index",index),spans,MIB+93)
        for extra in ((),("--report-only",)):
            p=j.plan(*opts,*limit(31),"--save-index",*extra)
            idx=j.run(p)["summary"]["index_id"]
            _,_,actual=baseline(j,(*opts,"--from-index",idx))
            assert full==actual
            pair(j,(*opts,"--from-index",idx),full,47)
        assert j.src.read_bytes()==source
        print("CP02d XFS 10 preview pairs, offset 2 MiB and 3 index origins, fresh grants",flush=True)


def carves(exe):
    with TemporaryDirectory() as t:
        j=Pair(exe,Path(t),(BODY+bytes(11))*5)
        opts=(*GZIP,PART)
        before,r,full=baseline(j,opts)
        assert len(full)==5 and all(b==BODY for _,b in full)
        for cap in (1,len(BODY),2*len(BODY)+29,5*len(BODY),1<<40):
            p,got=pair(j,opts,full,cap)
            stats=cli(exe,"query",*j.ref(p),"--stats")
            assert stats["whole"]==min(5,cap//len(BODY))
            page=cli(exe,"query",*j.ref(p),"--compare",before["id"])
            assert page["counts"]["after"]["whole"]==stats["whole"]
        print("CP02d five raw caps, exact edge, file cut, partial and whole counts",flush=True)
    with TemporaryDirectory() as t:
        b=record()
        j=Pair(exe,Path(t),b)
        opts=(*LUCENE,PART,"--gap","151:7","--blocksize","512","--max-file-blocks","1")
        _,_,full=baseline(j,opts)
        assert [v for _,v in full]==[b[:151],b[158:512]]
        for cap in (151,170,505,506):
            _,got=pair(j,opts,full,cap)
            if cap==170:
                assert got[-1][1]==b[158:177]
                assert got[-1][0]["logical"]==dict(offset=158,length=19)
        print("CP02d four prefix limits with gap, original logical offsets preserved",flush=True)


def controls(exe):
    with TemporaryDirectory() as t:
        j=Pair(exe,Path(t),BODY*3)
        invalid=((PART,CUT),(CUT,WRITE,1),(PART,*limit(0)),(PART,*limit(-1)),
            (PART,*limit(1),"--trim"),(PART,*limit(1),"--list-only"),
            (PART,*limit(1),"--carve-raw-fragments"),
            (PART,*limit(1),"--match-sha256",digest(BODY)),(PART,WRITE,1,"--report-only"))
        for args in invalid:
            j.plan(*GZIP,*args,fail=True)
        args=(*GZIP,PART,*limit(17))
        p=j.plan(*args)
        changed=copy.deepcopy(p)
        changed["request"]["copy_to_limit"]=False
        j.run(changed,fail=True)
        changed=copy.deepcopy(p)
        changed["request"]["budget"]["write_bytes"]+=1
        j.run(changed,fail=True)
        j.run(p,grant=j.plan(*GZIP,PART,WRITE,17)["id"],fail=True)
        assert not list(j.target.iterdir()) and not list(j.work.iterdir())
        r=j.run(p)
        assert [b for _,b in files(j.target/("job-"+p["id"]),r)]==[BODY[:17]]
        # A pre-existing file does not become available as scratch
        # space just because a prefix has an explicit logical length.
        folder=j.target/("job-"+p["id"])
        path=folder/r["receipts"][0]["file"]
        path.write_bytes(b"other")
        j.run(p,"resume",fail=True)
        assert path.read_bytes()==b"other"
        print("CP02d 9 denied combinations, 3 grant changes and output conflict",flush=True)
    with TemporaryDirectory() as t:
        j=Pair(exe,Path(t),bytes(4096))
        _,_,full=baseline(j,(*GZIP,PART))
        assert not full
        pair(j,(*GZIP,PART),full,1)
        print("CP02d empty result, no phantom bytes",flush=True)


def altered(exe):
    with TemporaryDirectory() as t:
        j=Pair(exe,Path(t),record())
        p=j.plan(*LUCENE,PART,*limit(170),"--gap","151:7")
        r=j.run(p)
        folder=j.target/("job-"+p["id"])
        before=snapshot(folder)
        path=j.work/("job-"+p["id"])/"state.json"
        saved=path.read_bytes()
        for i in range(15):
            state=json.loads(saved)["body"]
            report=state["report"]
            s=report["summary"]
            shape=s["copy_limit"]
            rec=report["receipts"][-1]
            if i==0:shape["planned_bytes"]+=1
            if i==1:shape["eligible_bytes"]-=1
            if i==2:shape["planned_files"]-=1
            if i==3:shape["omitted_bytes"]=0
            if i==4:shape["cut_to"]+=1
            if i==5:shape["cut_offset"]-=1
            if i==6:shape["cut_candidate"]="unknown"
            if i==7:del s["copy_limit"]
            if i==8:s["status"]="completed"
            if i==9:rec["logical"]["offset"]-=1
            if i==10:rec["logical"]["length"]+=1
            if i==11:rec["file"]="ordinary.bin"
            if i==12:del rec["limited_from"]
            if i==13:report["receipts"].reverse()
            if i==14:state["plan"]["request"]["copy_to_limit"]=False
            blob=json.dumps(state,separators=(",",":")).encode()
            path.write_bytes(b'{"digest":"'+digest(blob).encode()+b'","body":'+blob+b'}')
            cli(exe,"query",*j.ref(p),"--stats",fail=True)
            j.run(p,"resume",fail=True)
            assert snapshot(folder)==before
        path.write_bytes(saved)
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        print("CP02d 15 inconsistent states denied on query and resume",flush=True)

def restart(exe,worker):
    from restart import compare
    with TemporaryDirectory() as td:
        root=Path(td)
        source=root/"source"
        source.write_bytes((BODY+bytes(17))*4)
        spec=dict(members=[dict(id="m",path=str(source))],target="m")
        args=(*GZIP,PART,*limit(len(BODY)+13))
        ref=None
        for at in ("direct","validated","copy-planned","reserved","writing","intent","published","receipt"):
            j=Job(exe,worker,root/at,spec,args)
            p=j.plan()
            if ref is None:
                j.call("run",p)
            else:
                j.stop(p,at,second=at in ("reserved","writing","intent","published","receipt"))
                cli(exe,"query","--work",j.work,"--job",p["id"],"--stats")
                if at in ("reserved","intent"):
                    path=j.work/("job-"+p["id"])/"state.json"
                    original=path.read_bytes()
                    state=json.loads(original)["body"]
                    if at=="reserved":
                        state["staging"]["file"]="unrelated.bin"
                    else:
                        state["pending"]["receipt"]["limited_from"]-=1
                    blob=json.dumps(state,separators=(",",":")).encode()
                    path.write_bytes(b'{"digest":"'+digest(blob).encode()+b'","body":'+blob+b'}')
                    before=snapshot(j.output(p))
                    j.call("resume",p,fail=True)
                    assert snapshot(j.output(p))==before
                    path.write_bytes(original)
                j.call("resume",p)
            r=j.report(p)
            assert j.files(p,r)==[BODY,BODY[:13]]
            if ref is None:ref=r
            compare(r,ref)
            state=snapshot(j.output(p))
            j.call("resume",p)
            assert snapshot(j.output(p))==state
            assert j.report(p)["summary"]["copy_limit"]==ref["summary"]["copy_limit"]
        print("CP02d seven process exits and two altered in-flight records, a repeated resume per case",flush=True)

def verify_driver(j,driver,checks):
    opts=(*checks,PART)
    full=j.plan(*opts)
    j.call("run",full)
    r=j.report(full)
    all_files=files(j.output(full),r)
    assert all_files
    from payload import verify_driver as verify_payload
    verify_payload(j,driver,opts,all_files,r)
    # End the budget exactly one byte before the first substantial part.
    amount=0
    for _,body in all_files:
        amount+=len(body)
        if len(body)>1:break
    assert amount>1
    cap=amount-1
    args=(*opts,*limit(cap))
    review=j.plan(*args,"--report-only")
    j.call("run",review)
    preview=j.report(review)
    assert not j.output(review).exists()
    p=j.plan(*args)
    j.call("run",p)
    direct=j.report(p)
    got=inspect(all_files,cap,preview,direct,j.output(p))
    assert direct["candidates"]==r["candidates"] and "limited_from" in got[-1][0]
    state=snapshot(j.output(p))
    j.call("resume",p)
    assert j.report(p)["receipts"]==direct["receipts"] and snapshot(j.output(p))==state
    s=direct["summary"]["copy_limit"]
    print("CP02d FS05",driver,len(all_files),s["eligible_bytes"],len(got),cap,s["omitted_bytes"],flush=True)

if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    controls(exe)
    altered(exe)
    if os.getenv("DRE_RESTART_TEST"):restart(exe,os.environ["DRE_RESTART_TEST"])
    carves(exe)
    kernels(exe)

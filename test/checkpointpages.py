"""PF01a. Durable publication pages on small synthetic jobs in the test lab."""
import copy
from hashlib import sha256
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from preview import Pair,GZIP,BODY,cli
from receiptcheck import review
from restart import snapshot
from queryreports import audit,output


def path_of(j,p):
    return j.work/("job-"+p["id"])/"state.json"


def stop(j,p,stage,number):
    env=dict(os.environ,DRE_VIEW_CHILD="1",DRE_VIEW_PLAN=json.dumps(p),DRE_VIEW_APPROVE=p["id"],
             DRE_VIEW_STAGE=stage,DRE_VIEW_AT=str(number))
    r=subprocess.run([env["DRE_RESTART_TEST"],"-test.run=^TestStopAtViewTransition$"],
                     capture_output=True,env=env,timeout=60)
    assert r.returncode==73,(stage,number,r.returncode,r.stdout[-250:],r.stderr[-250:])
    leaf=path_of(j,p)
    d=json.loads(leaf.read_bytes())
    assert "body" not in d and d["publication"]["version"]==1
    state=d["publication"]
    assert not state["tail"]["report"]["candidates"]
    for ref in (state["catalog"],*state.get("pages",[])):
        page=leaf.with_name("page-"+ref["digest"]+".json")
        data=page.read_bytes()
        assert len(data)==ref["size"] and sha256(data).hexdigest()==ref["digest"]
        assert json.loads(data)["job"]==p["id"]
    a=cli(j.exe,"query",*j.ref(p),"--stats")
    diag=cli(j.exe,"diagnose",*j.ref(p),"--snapshot",d["digest"])
    r=cli(j.exe,"query",*j.ref(p))
    count=len(r["receipts"] or [])
    assert len(state.get("pages",[]))*32+len(state["tail"]["report"]["receipts"] or [])==count
    assert a["snapshot"]==diag["snapshot"]==d["digest"] and a["receipts"]==count
    assert not diag["finished"] and diag["phase"]=="export" and diag["output_files"]==count+len(r.get("trimmed") or [])
    return r


def signed(v):
    b=json.dumps(v,separators=(",",":")).encode()
    return b'{"digest":"'+sha256(b).hexdigest().encode()+b'","publication":'+b+b'}'


def corrupt(j,p):
    leaf=path_of(j,p)
    saved=leaf.read_bytes()
    info=json.loads(saved)["publication"]
    assert len(info["pages"])==2
    protected=snapshot(j.target)
    count=0
    def rejected():
        nonlocal count
        output(j.exe,"query",*j.ref(p),fail=True)
        output(j.exe,"diagnose",*j.ref(p),fail=True)
        j.run(p,"resume",fail=True)
        assert snapshot(j.target)==protected
        count+=1
    for idx in range(14):
        v=copy.deepcopy(info)
        cat,pages=v["catalog"],v["pages"]
        if idx==0:v["version"]=0
        if idx==1:v["tail"]["phase"]="done"
        if idx==2:v["tail"]["report"]["candidates"]=[]
        if idx==3:v["tail"]["report"]["summary"]["candidates"]+=1
        if idx==4:v["tail"]["report"]["summary"]["delivered"]-=1
        if idx==5:v["tail"]["markers"]={"gaps":[{"offset":0,"length":1}]}
        if idx==6:pages.reverse()
        if idx==7:pages[0]=pages[1]
        if idx==8:cat["size"]-=1
        if idx==9:pages[0]["size"]=1<<24
        if idx==10:pages[0]["size"]=-1
        if idx==11:cat["digest"]="different"
        if idx==12:pages[0]=cat
        raw=signed(v)
        if idx==13:raw=b'{"body":null,'+raw[1:]
        leaf.write_bytes(raw)
        rejected()
    leaf.write_bytes(saved)
    holder=j.root/"private"
    for obj in [info["catalog"],*info["pages"]]:
        file=leaf.with_name("page-"+obj["digest"]+".json")
        file.rename(holder)
        original=holder.read_bytes()
        rejected()
        file.symlink_to(holder)
        rejected()
        file.unlink()
        file.write_bytes(original[:-1])
        rejected()
        file.write_bytes(original+b"x")
        rejected()
        file.write_bytes(bytes([original[0]^4])+original[1:])
        rejected()
        file.unlink()
        holder.rename(file)
    assert count==29
    print("PF01a rejected",count,"checkpoint or page discrepancies, preserving outputs",flush=True)


def complete(j,p,n,expected=None):
    r=j.run(p,"resume")
    assert r["summary"]["candidates"]==r["summary"]["delivered"]==n
    assert "body" in json.loads(path_of(j,p).read_bytes())
    a,_=audit(j.exe,j.ref(p),page=77)
    root=j.target/("job-"+p["id"])
    assert len(list(root.iterdir()))==n
    for rec in r["receipts"]:
        assert (root/rec["file"]).read_bytes()==BODY and rec["verified"]
    if expected:
        for k in ("candidates","receipts"):assert r[k]==expected[k]
    assert review(j,p)["all_verified"]
    data=snapshot(j.target)
    again=j.run(p,"resume")
    assert again["receipts"]==r["receipts"] and snapshot(j.target)==data
    return r


def jobs(exe):
    n=133
    data=(BODY+bytes(23))*n
    with TemporaryDirectory() as d:
        j=Pair(exe,Path(d),data)
        p=j.plan(*GZIP)
        expected=j.run(p)
    cuts=[(1,"reserved",33),(1,"writing",32),(1,"intent",65),(1,"published",33),
          (1,"receipt",31),(1,"receipt",32),(1,"receipt",65),(1,"receipt",n),
          (4,"batch-reserved",10),(4,"batch-writing",50),(4,"batch-ready",17),
          (4,"intent",68),(4,"published",70),(4,"receipt",64),(4,"receipt",n)]
    for width,stage,num in cuts:
        with TemporaryDirectory() as d:
            j=Pair(exe,Path(d),data)
            p=j.plan(*GZIP,"--jobs",width)
            stopped=stop(j,p,stage,num)
            if stage=="receipt":assert len(stopped["receipts"])==num
            if width==1 and stage=="receipt" and num==65:corrupt(j,p)
            complete(j,p,n,expected)
            assert j.src.read_bytes()==data
    print("PF01a restarts",len(cuts),n,len(BODY)*n,"all receipts and bytes repeated",flush=True)


def filesystem(exe):
    import squashfs
    n=137
    files={"docs/sample-%03d.gz"%i:BODY for i in range(n)}
    with TemporaryDirectory() as d:
        data=squashfs.make(files,alias=False)
        j=Pair(exe,Path(d),data)
        p=j.plan("--driver","squashfs","--include-live","--check-stream","gzip","--trim","--jobs",4)
        cut=stop(j,p,"receipt",n+5)
        assert len(cut["receipts"])==n and len(cut["trimmed"])==5
        r=j.run(p,"resume")
        assert len(r["receipts"])==n and len(r["trimmed"])==n and r["summary"]["stream_records"]==n
        out=j.target/("job-"+p["id"])
        for key,body in [("receipts",BODY),("trimmed",BODY.strip(bytes(1)))]:
            for rec in r[key]:
                assert rec["verified"] and (out/rec["file"]).read_bytes()==body
        assert j.src.read_bytes()==data and review(j,p)["all_verified"]
        print("PF01a squashfs",n,n*len(BODY),n*len(BODY.strip(bytes(1))),"compressed, streams and trim",flush=True)


def old_checkpoint(exe):
    # Construct the old, fully inline wire form from a saved export.
    # No output or receipt should be lost when the new writer takes over.
    with TemporaryDirectory() as d:
        j=Pair(exe,Path(d),BODY*137)
        p=j.plan(*GZIP)
        r=stop(j,p,"receipt",65)
        leaf=path_of(j,p)
        v=json.loads(leaf.read_bytes())["publication"]
        state=v["tail"]
        original=json.loads(leaf.with_name("page-"+v["catalog"]["digest"]+".json").read_bytes())
        state["markers"]=original["markers"]
        state["report"]=r
        raw=json.dumps(state,separators=(",",":")).encode()
        leaf.write_bytes(b'{"digest":"'+sha256(raw).hexdigest().encode()+b'","body":'+raw+b'}')
        for f in leaf.parent.glob("page-*.json"):f.unlink()
        assert cli(j.exe,"query",*j.ref(p))==r
        assert complete(j,p,137)["receipts"][:65]==r["receipts"]
        print("PF01a preexisting inline checkpoint, 65 receipts retained",flush=True)


def scope(exe):
    for n in (127,128,129):
        with TemporaryDirectory() as d:
            j=Pair(exe,Path(d),BODY*n)
            p=j.plan(*GZIP)
            r=j.run(p)
            base=path_of(j,p)
            assert len(list(base.parent.glob("page-*.json")))==(0 if n<128 else 1+n//32)
            assert len(r["receipts"])==n
            assert json.loads(base.read_bytes())["body"]["phase"]=="done"
            assert review(j,p)["all_verified"]
    with TemporaryDirectory() as d:
        j=Pair(exe,Path(d),BODY*135)
        p=j.plan(*GZIP,"--max-write",len(BODY)*65+3)
        j.run(p,fail=True)
        diag=cli(exe,"diagnose",*j.ref(p))
        assert diag["stop_code"]=="write_bytes" and diag["output_files"]==65
        stable=snapshot(j.target)
        j.run(p,"resume",fail=True)
        assert snapshot(j.target)==stable
    print("PF01a thresholds, budget and previous delivery ok",flush=True)


def main(exe):
    filesystem(exe)
    old_checkpoint(exe)
    scope(exe)
    jobs(exe)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or not os.getenv("DRE_RESTART_TEST"):
        raise SystemExit("Run on the isolated lab")
    main(Path(sys.argv[1]).resolve())

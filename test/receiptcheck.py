"""RU03b. Offline verification of published files on the private lab."""
import copy
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest,record
from copylimit import GZIP,PART,XFS,HISTORY,MIB,limit,kernel_image,require_lab
from preview import Pair,PREVIEW,LUCENE,BODY
from queryreports import output
from restart import Job,snapshot

SHOW="--details"
CAP="--max-bytes"


def review(j,p,*opts,code=0,approve=None,seal=None):
    if seal is None:
        seal=cli(j.exe,"query","--work",j.work,"--job",p["id"],"--stats")["snapshot"]
    path=j.root/"verify.json"
    path.write_text(json.dumps(p))
    cmd=[j.exe,"verify","--plan",path,"--approve",p["id"] if approve is None else approve,"--snapshot",seal,*opts]
    proc=subprocess.run(list(map(str,cmd)),timeout=45,capture_output=True)
    assert proc.returncode==code,(proc.returncode,code,proc.stderr[:300],proc.stdout[:300])
    if code==1:
        assert not proc.stdout
        return
    assert proc.stdout.endswith(b"\n")
    r=json.loads(proc.stdout)
    assert r["job_id"]==p["id"] and r["snapshot"]==seal
    assert sum(r["by_kind"].values())==r["checked"]==r["matched"]+sum(r["issues"].values())
    assert 0<=r["matched_bytes"]<=r["read_bytes"]<=r["checked_bytes"]<=r["total_bytes"]
    assert r["all_verified"]==(0<r["total"]==r["matched"])==(r["status"]=="verified")
    if SHOW in opts:assert r["checked"]==len(r.get("items",[]))
    return r


def entries(r):
    return (r.get("receipts") or [])+(r.get("raw_fragments",{}).get("receipts") or [])+(r.get("trimmed") or [])


def verify_all(j,p,r):
    initial=snapshot(j.work)
    out=j.target/("job-"+p["id"]) if hasattr(j,"target") else j.output(p)
    saved=snapshot(out)
    rows=entries(r)
    n=len(rows)
    assert n and n<=256
    a=review(j,p)
    b=review(j,p,SHOW)
    assert a["all_verified"] and not a.get("items") and not a["issues"]
    assert b["total_bytes"]==b["matched_bytes"]==b["read_bytes"]==r["summary"]["written"]
    for i,(item,row) in enumerate(zip(b.pop("items"),rows,strict=True)):
        assert item["index"]==i and item["status"]=="matched"
        for k in ("file","logical","candidate_id"):assert item[k]==row[k]
        assert item["read_bytes"]==row["logical"]["length"]
    assert a==b and saved==snapshot(out) and initial==snapshot(j.work)
    return a


def offline(exe):
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),(BODY+bytes(7))*11)
        p=j.plan(*GZIP,"--jobs",4)
        r=j.run(p)
        goal=j.target/("job-"+p["id"])
        original=snapshot(goal)
        work=snapshot(j.work)
        j.src.rename(j.root/"offline")
        a=verify_all(j,p,r)
        assert a["total"]==11 and a["by_kind"]==dict(ordinary=11)
        for bad in (("--offset",-1),("--offset",11),("--limit",257),("--limit",0),(CAP,0),(CAP,-1),("--offset",1<<64)):
            review(j,p,*bad,code=1)
        for bad in ("","1"*64):
            review(j,p,approve=bad,code=1)
            review(j,p,seal=bad,code=1)
        q=copy.deepcopy(p)
        q["request"]["output"]=str(j.work)
        review(j,q,seal=a["snapshot"],code=1)
        by=review(j,p,SHOW,CAP,len(BODY)*3+17,code=3)
        assert by["next_offset"]==3 and by["next_bytes"]==len(BODY) and by["stop"]=="budget"
        assert by["read_bytes"]==3*len(BODY)
        none=review(j,p,CAP,len(BODY)-1,code=3)
        assert not none["checked"] and not none["read_bytes"] and none["next_offset"]==0
        pages=[]
        pos=0
        while True:
            b=review(j,p,SHOW,"--limit",3,"--offset",pos)
            assert not b["all_verified"] and b["status"]=="page_verified"
            pages.extend(b["items"])
            if "next_offset" not in b:break
            pos=b["next_offset"]
        assert pages==review(j,p,SHOW)["items"]
        assert work==snapshot(j.work) and original==snapshot(goal) and not j.src.exists()
        print("RU03b offline 11 files, four pages, exact budget positions at zero and three, stale and modified plans denied",flush=True)


def changes(exe):
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),(BODY+bytes(7))*34)
        p=j.plan(*GZIP)
        r=j.run(p)
        j.src.rename(j.root/"offline")
        out=j.target/("job-"+p["id"])
        cur=[out/a["file"] for a in r["receipts"]]
        trusted=snapshot(j.work)
        outside=j.root/"outside"
        outside.write_bytes(b"MUST NOT BE OPENED")
        cur[0].unlink()
        cur[1].write_bytes(BODY[:-1])
        cur[2].write_bytes(BODY[:-1]+bytes([BODY[-1]^1]))
        cur[3].rename(j.root/"moved")
        cur[3].symlink_to(outside)
        cur[4].unlink()
        cur[4].mkdir()
        cur[5].unlink()
        os.mkfifo(cur[5])
        link=j.root/"second"
        os.link(cur[6],link)
        b=review(j,p,SHOW,code=2)
        assert b["issues"]==dict(missing=1,different_size=1,different_content=1,unsafe=4)
        assert b["checked"]==34 and b["matched"]==27 and b["read_bytes"]==28*len(BODY)
        assert [x["status"] for x in b["items"][:7]]==["missing","different_size","different_content"]+["unsafe"]*4
        for n in range(7,30):cur[n].unlink()
        brief=review(j,p,code=2)
        assert brief["matched"]==4 and len(brief["examples"])==16 and brief["omitted_issues"]==14
        assert [x["index"] for x in brief["examples"]]==list(range(16))
        assert "MUST NOT" not in json.dumps(brief) and outside.read_bytes()==b"MUST NOT BE OPENED"
        assert cur[3].is_symlink() and cur[4].is_dir() and cur[5].is_fifo() and os.path.samefile(link,cur[6])
        assert trusted==snapshot(j.work)
        cur[4].rmdir()
        link.unlink()
        for f in cur[:30]:
            f.unlink(missing_ok=True)
            f.write_bytes(BODY)
        check=verify_all(j,p,r)
        assert check["matched"]==34
        print("RU03b 34 files, 30 discrepancies, missing, size, content, unsafe types and links, bounded examples, restored bytes match",flush=True)


def kinds(exe):
    from rawgaps import sample,METHOD,ZERO
    data,body=sample(1024)
    raw=("--carve-raw-fragments","--blocksize",512)
    modes=(
        ("raw-and-trim",BODY+b"q"*2048,(*GZIP,*raw,PART,"--gap","800:5","--trim"),dict(ordinary=1,trimmed=1,raw=4)),
        ("fragments",record(),(*LUCENE,PART,"--gap","151:7"),dict(fragment=2)),
        ("limit",record(),(*LUCENE,PART,"--gap","151:7",*limit(170)),dict(fragment=1,limited=1)),
        ("hypothesis",data,(*METHOD,"--prior-block-size",1024,*ZERO),dict(hypothesis=1)),
        ("raw-zero",bytes(1536),raw,dict(raw=3)))
    for name,src,opts,k in modes:
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),src)
            p=j.plan(*opts)
            r=j.run(p)
            j.src.rename(j.root/"offline")
            result=verify_all(j,p,r)
            assert result["by_kind"]==k,(name,result)
            goal=j.target/("job-"+p["id"])
            for i,item in enumerate(entries(r)):
                path=goal/item["file"]
                aside=j.root/"absent"
                path.rename(aside)
                a=review(j,p,code=2)
                assert a["checked"]==result["checked"] and a["issues"]==dict(missing=1)
                assert a["examples"][0]["index"]==i and a["examples"][0]["file"]==item["file"]
                aside.rename(path)
            assert verify_all(j,p,r)==result
            if name=="hypothesis":assert (goal/r["receipts"][0]["file"]).read_bytes()==body
            print("RU03b kinds",name,result["total"],result["read_bytes"],flush=True)
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),bytes(1024))
        q=j.plan(*GZIP)
        j.run(q)
        a=review(j,q,code=3)
        assert a["status"]=="no_receipts" and not a["all_verified"] and a["total"]==0
        p=j.plan(*GZIP,PREVIEW)
        j.run(p)
        review(j,p,code=1)
        print("RU03b no receipts distinguished from successful verification, report-only denied",flush=True)


def refused(exe,worker):
    import fcntl
    with TemporaryDirectory() as td:
        root=Path(td)
        origin=root/"source"
        origin.write_bytes((BODY+bytes(3))*14)
        j=Job(exe,worker,root/"case",dict(members=[dict(id="m",path=str(origin))],target="m"),GZIP)
        p=j.plan("--jobs",4)
        j.stop(p,"batch-ready")
        left=j.preserve(p)
        review(j,p,code=1)
        assert left==j.preserve(p)
        j.call("resume",p)
        r=j.report(p)
        a=verify_all(j,p,r)
        folder=j.work/("job-"+p["id"])
        lock=folder/"job.lock"
        with lock.open("rb") as f:
            fcntl.flock(f.fileno(),fcntl.LOCK_EX|fcntl.LOCK_NB)
            review(j,p,code=1)
        lock.rename(root/"lock")
        review(j,p,code=1)
        assert not lock.exists()
        (root/"lock").rename(lock)
        prior=snapshot(j.output(p))
        folder=j.output(p)
        folder.rename(root/"moved")
        folder.symlink_to(root/"moved",target_is_directory=True)
        review(j,p,code=1)
        folder.unlink()
        (root/"moved").rename(folder)
        j.out.rename(root/"former")
        j.out.mkdir()
        review(j,p,code=1)
        j.out.rmdir()
        (root/"former").rename(j.out)
        assert prior==snapshot(folder) and a==verify_all(j,p,r)
        print("RU03b interrupted batch, held and missing lock, linked directory and changed output root refused",flush=True)


def inconsistent(exe):
    with TemporaryDirectory() as td:
        root=Path(td)
        j=Pair(exe,root,(BODY+bytes(5))*3)
        p=j.plan(*GZIP)
        r=j.run(p)
        state=j.work/("job-"+p["id"])/"state.json"
        saved=state.read_bytes()
        out=j.target/("job-"+p["id"])
        original=snapshot(out)
        for i in range(10):
            v=json.loads(saved)["body"]
            report=v["report"]
            rs=report["receipts"]
            if i==0:rs[1]["file"]="orphan.bin"
            if i==1:rs[1]["file"]="../outside"
            if i==2:rs[1]["verified"]=False
            if i==3:rs.reverse()
            if i==4:rs[0]["logical"]["offset"]=1
            if i==5:rs[0]["candidate_id"]=rs[1]["candidate_id"]
            if i==6:rs[2]["file"]=rs[1]["file"]
            if i==7:rs[2]["sha256"]="bad"
            if i==8:v["plan"]["request"]["output"]=str(root)
            if i==9:
                del rs[-1]
                report["summary"]["written"]-=len(BODY)
                report["summary"]["delivered"]-=1
            b=json.dumps(v,separators=(",",":")).encode()
            seal=digest(b)
            bad=b'{"digest":"'+seal.encode()+b'","body":'+b+b'}'
            state.write_bytes(bad)
            # Even an apparently unaffected first page requires the
            # entire stored receipt set to be consistent before any read.
            review(j,p,SHOW,"--limit",1,code=1,seal=seal)
            assert state.read_bytes()==bad and snapshot(out)==original
        state.write_bytes(saved)
        assert verify_all(j,p,r)["matched"]==3
        print("RU03b ten inconsistent receipt sets rejected before a first page, no changes",flush=True)

def verify_driver(j,p,r,driver):
    x=verify_all(j,p,r)
    assert x["matched"]==len(r["receipts"])
    print("RU03b FS05",driver,x["matched"],x["read_bytes"],flush=True)


def check_difference(j,p,driver):
    before=snapshot(j.work)
    b=review(j,p,SHOW,code=2)
    assert b["checked"]==1 and b["issues"]==dict(different_content=1) and b["matched"]==0
    assert before==snapshot(j.work)
    print("RU03b changed",driver,b["read_bytes"],flush=True)

if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    offline(exe)
    changes(exe)
    kinds(exe)
    inconsistent(exe)
    if os.getenv("DRE_RESTART_TEST"):refused(exe,os.environ["DRE_RESTART_TEST"])

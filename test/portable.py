"""OS02a. Labels are opt-in. Delivery, recovery quality and authority must not change."""
from copy import deepcopy
import json
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from copylimit import files,pair
from ntmixed import make,positions
from preview import Pair
from receiptcheck import review
from restart import Job,snapshot
from trimcopies import check_files

LABEL="--portable-names"
COMMON=("--driver","ntfs","--include-live")


def title(s,n):
    # Independent check for fixture names. The byte bound is on the
    # embedded label alone, not on the claimant's full on-disk path.
    out=re.sub("[^\\w.-]+","_",s).strip("._-")
    return out.encode()[:n].decode(errors="ignore").rstrip("._-")


def expected(x,scope=""):
    obj=x["file"]
    base=x["id"]+".bin"
    links=[a["path"] for a in obj.get("links",[]) if a["proven"] and a.get("reason")
           and not a.get("original") and a["visibility"] in ("visible","deleted")
           and (not scope or a["path"].startswith(scope+"/"))]
    if not links:return base
    key=obj["key"].get("stream","")
    tail="-stream-"+title(key,24) if key else ""
    leaf=title(min(links).split("/")[-1],80-len(tail))
    return "DRE-"+leaf+tail+"+"+base if leaf else base


def check(before,new,scope=""):
    assert before["candidates"]==new["candidates"]
    targets={x["id"]:x for x in new["candidates"]}
    count=0
    distinct=set()
    for old,t in zip(before["receipts"],new["receipts"],strict=True):
        x=targets[t["candidate_id"]]
        assert old["file"]==x["id"]+".bin" and x["disposition"]=="mapped"
        name=expected(x,scope)
        assert t==dict(old,file=name),(name,t["file"])
        count+=int(old["file"]!=name)
        assert len(name.encode())+8<=200 and name.casefold() not in distinct
        distinct.add(name.casefold())
    return count


def verify_driver(job,driver,checks,main,report):
    p=job.plan(*checks,LABEL,"--jobs",4,"--trim")
    job.call("run",p)
    r=job.report(p)
    n=check(report,r)
    original=job.files(main,report)
    inputs,copies=check_files(job.output(p),r)
    assert original==inputs
    assert review(job,p)["all_verified"]
    seen=snapshot(job.output(p))
    job.call("resume",p)
    assert seen==snapshot(job.output(p)) and job.report(p)["receipts"]==r["receipts"]
    print("OS02a FS05",driver,len(inputs),n,sum(map(len,inputs)),len(copies),flush=True)


def ext(exe,root):
    import subprocess
    root.mkdir()
    folder=root/"data"
    (folder/"aaa").mkdir(parents=True)
    (folder/"team").mkdir()
    body=b"one body, two hard links"
    (folder/"aaa/private.txt").write_bytes(body)
    os.link(folder/"aaa/private.txt",folder/"team/正常 报告.txt")
    cases={"CON.txt":b"con","Book":b"A","book":b"a","a?b":b"?","a*b":b"*",
           "x"*120+"A":b"long1","x"*120+"B":b"long2","...":b"punctuation"}
    for leaf,b in cases.items():(folder/"team"/leaf).write_bytes(b)
    path=root/"volume"
    with path.open("xb") as f:f.truncate(32<<20)
    subprocess.run(["mkfs.ext4","-F","-q","-b","4096","-d",folder,path],check=True,capture_output=True,timeout=45)
    j=Pair(exe,root,path.read_bytes())
    scope=("--driver","ext4","--include-live","--directory","team")
    old=j.plan(*scope)
    p=j.plan(*scope,LABEL,"--jobs",3)
    before,r=j.run(old),j.run(p)
    assert check(before,r,"team")==len(cases)
    out=j.target/("job-"+p["id"])
    bydata={b:a["file"] for a,b in files(out,r)}
    assert len(bydata)==len(cases)+1
    assert bydata[body].startswith("DRE-正常_报告.txt+")
    assert bydata[b"punctuation"].startswith("ext4-")
    assert bydata[b"con"].startswith("DRE-CON.txt+")
    assert all("private" not in name for name in bydata.values())
    assert bydata[b"?"].split("+")[0]==bydata[b"*"].split("+")[0]=="DRE-a_b"
    assert bydata[b"long1"].split("+")[0]==bydata[b"long2"].split("+")[0]=="DRE-"+"x"*80
    page=cli(exe,"query",*j.ref(p),"--tree","--directory","team","--limit",256)
    assert sum(t["receipts"] for t in page["targets"])==len(cases)+1
    assert review(j,p)["all_verified"]
    print("OS02a ext4 scoped alias, 9 files, 8 labels, 3 colliding title pairs",flush=True)


def test(exe,worker,root):
    ext(exe,root/"ext")
    raw,known,listing,mapping=make(4096)
    _,_,physical,_=positions(raw,known,listing,mapping)
    j=Pair(exe,root,raw)
    old=j.plan(*COMMON)
    p=j.plan(*COMMON,LABEL,"--jobs",4,"--max-checkpoint-bytes",16<<20)
    assert p["request"]["portable_names"] and "+portable-names/1" in p["algorithm"]
    assert "portable_names" not in old["request"] and "+portable-names" not in old["algorithm"]
    j.plan(*COMMON,LABEL,"--list-only",fail=True)
    j.plan("--driver","gzip",LABEL,fail=True)
    for plan,flag in ((old,True),(p,False)):
        changed=deepcopy(plan)
        changed["request"]["portable_names"]=flag
        j.run(changed,fail=True)
    j.run(p,grant=old["id"],fail=True)
    assert not list(j.target.iterdir())
    before,r=j.run(old),j.run(p)
    assert check(before,r)==len(known)
    out=j.target/("job-"+p["id"])
    full=files(out,r)
    for a,b in full:
        key,=[k for k,v in known.items() if b==v]
        stem="DRE-report"+("-stream-"+key if key else "")
        assert a["file"]==stem+"+"+a["candidate_id"]+".bin"
    stable=snapshot(out)
    comparison=cli(exe,"query",*j.ref(p),"--compare",old["id"])["counts"]
    assert comparison["bytes"]["added"]==comparison["bytes"]["removed"]==0
    assert review(j,p)["all_verified"]
    assert j.run(p,"resume")["receipts"]==r["receipts"] and snapshot(out)==stable
    for save,consume,want in ((["--list-only"],[LABEL],r["receipts"]),([LABEL],[],before["receipts"])):
        index=j.run(j.plan(*COMMON,"--save-index",*save))["summary"]["index_id"]
        current=j.run(j.plan(*COMMON,"--from-index",index,*consume))
        assert current["summary"]["reused_index"]==index and current["receipts"]==want
    for n in (3,len(full[0][1])+1,sum(len(b) for a,b in full)):
        pair(j,(*COMMON,LABEL,"--allow-partial","--jobs",3),full,n)
    gap=physical["s16"][0]+1
    parts=j.run(j.plan(*COMMON,LABEL,"--allow-partial","--join-fragments","--gap",f"{gap}:1"))
    gaps=[v for v in parts["receipts"] if v["file"].endswith(".part")]
    assert gaps and all(v["file"].startswith("ntfs-") for v in gaps)
    assert sum(v["file"].startswith("DRE-") for v in parts["receipts"])==len(known)-1
    print("OS02a ntfs 19 streams, 2 indexes, 3 limits, joined gaps unnamed",flush=True)
    state=j.work/("job-"+p["id"])/"state.json"
    saved=state.read_bytes()
    first=r["receipts"][0]
    for name in ("../misplaced",first["candidate_id"]+".bin","DRE-other+"+first["candidate_id"]+".bin",r["receipts"][1]["file"]):
        value=json.loads(saved)["body"]
        value["report"]["receipts"][0]["file"]=name
        b=json.dumps(value,separators=(",",":")).encode()
        seal=digest(b)
        bad=b'{"digest":"'+seal.encode()+b'","body":'+b+b'}'
        state.write_bytes(bad)
        review(j,p,"--details","--limit",1,code=1,seal=seal)
        j.run(p,"resume",fail=True)
        assert state.read_bytes()==bad and snapshot(out)==stable
    state.write_bytes(saved)
    assert review(j,p)["all_verified"] and j.src.read_bytes()==raw
    print("OS02a four substituted names rejected by verify and resume",flush=True)
    spec=dict(members=[dict(id="disk",path=str(j.src))],target="disk")
    for stage in ("reserved","writing","batch-reserved","batch-writing","batch-ready","intent","published","receipt"):
        opts=("--jobs",4) if stage.startswith("batch") else ()
        t=Job(exe,worker,root/stage,spec,(*COMMON,LABEL,*opts))
        g=t.plan()
        t.stop(g,stage)
        t.call("resume",g)
        fresh=t.report(g)
        assert fresh["receipts"]==r["receipts"]
        assert t.files(g,fresh)==[b for _,b in full]
        seen=snapshot(t.output(g))
        t.call("resume",g)
        assert snapshot(t.output(g))==seen
    print("OS02a exits 8, resumes 16, 19 exact deliveries each",flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use the test lab")
    with TemporaryDirectory() as d:test(Path(sys.argv[1]).resolve(),os.environ["DRE_RESTART_TEST"],Path(d))

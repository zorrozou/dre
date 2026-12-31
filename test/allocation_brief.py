"""IX02h. Read a historical allocation question without the media."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, run_job
import allocation
from allocation_profile_tokens import profile_rows
from restart import Job, encoded, snapshot
from storage import MIB, gpt_ext4_disk, striped
from xfsdevices import create, require_lab, spec

TAG = "IX02h"
BRIEF = "--allocation-brief"
NUM = ("free_bytes","occupied_bytes","unknown_bytes","conflict_bytes")


def deny(exe,ref,*args):
    p = subprocess.run([exe,"query",*map(str,ref),BRIEF,*map(str,args)],
                       capture_output=True,timeout=30)
    assert p.returncode and not p.stdout, (args,p.returncode,p.stdout[:240])


def compare(exe,ref,r):
    a = r["allocation"]
    b = cli(exe,"query",*ref,BRIEF)
    assert b["allocation_status"]==a["status"] and b["status"]==r["summary"]["status"]
    assert b["job_id"]==ref[-1] and len(b["snapshot"])==64 and b["checked_now"] is False
    assert b["driver"]==a["driver"]["name"] and b["driver_version"]==a["driver"]["version"]
    assert all(b[k]==a[k] for k in ("offset","length","member"))
    if a.get("profile"):
        p = a["profile"]
        expected = dict((k,a[k]) for k in NUM)
        expected.update(free_runs=p["free_runs"],largest_free=p.get("largest_free"))
        assert b["bin_count"]==len(p["bins"])
        ranked = sorted((v for v in p["bins"] if v["free_bytes"]),key=lambda x:(-x["free_bytes"],x["offset"]))
        for n in (1,3,16):
            page = cli(exe,"query",*ref,BRIEF,"--snapshot",b["snapshot"],"--limit",n)
            assert page.pop("most_free",[])==ranked[:n] and page==b
    else:
        expected = profile_rows(a["segments"],a["offset"],a["length"])
        assert b["bin_count"]==0
        deny(exe,ref,"--limit",1)
    assert all(b.get(k)==v for k,v in expected.items()),(b,expected)
    assert not set(b)&{"most_free","segments","probe","plans","evidence","version","volume_id","source","work","output","receipts"}
    assert b==cli(exe,"query",*ref,BRIEF,"--snapshot",b["snapshot"])
    return b


def bad_records(exe,ref,profile):
    work,job = ref[1],ref[3]
    path = work/("job-"+job)/"state.json"
    raw = path.read_bytes()
    assert json.loads(raw)["digest"]==digest(encoded(json.loads(raw)["body"]))
    common = ("driver","member","version","position","checkpoint","count","history","query","status","written","phase","read")
    extra = ("absent","bins","overlap","sum","reserved","free","runs","extent","observations","evidence","weak") if profile else (
             "missing","original","source","ref","allocate","order")
    for key in common+extra:
        env = json.loads(raw)
        body = env["body"]
        r = body["report"]
        a = r["allocation"]
        assert digest(encoded(a))==body["source_digest"]
        if key=="driver":a["driver"]["version"]="999999"
        if key=="member":a["member"]="disk"
        if key=="version":a["version"]="not-current"
        if key=="position":a["offset"]+=1
        if key=="checkpoint":body["source_digest"]="0"*64
        if key=="count":r["summary"]["candidates"]=1
        if key=="history":a["history"]=True
        if key=="query":body["plan"]["request"]["inspect_allocation"]["length"]-=1
        if key=="status":r["summary"]["status"]="partial"
        if key=="written":r["summary"]["written"]=1
        if key=="phase":body["phase"]="scan"
        if key=="read":r["summary"]["read_bytes"]=1<<50
        if profile:
            p = a["profile"]
            if key=="absent":del a["profile"]
            if key=="bins":p["bins"].pop()
            if key=="overlap":p["bins"][-1]["offset"]-=1
            if key=="sum":p["bins"][-1]["unknown_bytes"]=1<<62
            if key=="reserved":p["bins"][0]["reserved_bytes"]=1<<62
            if key=="free":a["free_bytes"]-=1
            if key=="runs":p["free_runs"]=0
            if key=="extent":p["largest_free"]["length"]+=10
            if key=="observations":p["observations"]=0
            if key=="evidence":p["evidence_sha256"]="x"
            if key=="weak":a["segments"]=[dict(offset=0,length=1,allocation="free")]
        else:
            if key=="missing":a["segments"].pop()
            if key=="original":a["evidence"].pop()
            if key=="source":a["evidence"][0]["source"]=""
            if key=="ref":a["segments"][0]["references"]=[98765431]
            if key=="allocate":a["segments"][0]["allocation"]="unknown"
            if key=="order":a["evidence"].reverse()
        # Also change the report checksum. Structural checks must still
        # catch contradictions even when the outer envelope is coherent.
        if key!="checkpoint":body["source_digest"]=digest(encoded(a))
        env["digest"] = digest(encoded(body))
        data = encoded(env)
        assert data!=raw,key
        path.write_bytes(data)
        deny(exe,ref)
        assert path.read_bytes()==data
        path.write_bytes(raw)
    return len(common+extra)


def direct(exe,prior,raw):
    total = 0
    for n in (0,31):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            args = ["--driver","ext4","--inspect-allocation",f"0:{len(raw)}","--max-read",8*MIB]
            if n:args.extend(("--allocation-bins",n))
            # Read a checkpoint written by the previous build if supplied.
            old = prior or exe
            s,_,_ = run_job(old,root,raw,args)
            ref = ("--work",root/"work","--job",s["job_id"])
            r = cli(old,"query",*ref)
            assert r["allocation"]["free_bytes"]>0 and r["allocation"]["occupied_bytes"]>0
            if prior:deny(prior,ref)
            mark = snapshot(root/"work")
            (root/"source").rename(root/"offline")
            (root/"out").rename(root/"detached")
            b = compare(exe,ref,r)
            options = (("--stats",),("--summary=false",),("--jsonl",),("--snapshot",""),("--snapshot","0"*64),
                       ("--snapshot","x"),("--offset",0),("--driver","ext4"),("--limit",0),("--limit",-1),("--limit",17),
                       ("--receipt-sha256","1"*64),("--tree",),("--compare",s["job_id"]),("--allocation-brief=false",))
            for extra in options:deny(exe,ref,*extra)
            assert mark==snapshot(root/"work")
            total+=bad_records(exe,ref,n)
            assert compare(exe,ref,r)==b and not list((root/"detached").iterdir())
            assert not (root/"source").exists() and not (root/"out").exists()
    print(TAG,"offline",2,len(options)*2,total,flush=True)


def layout(exe,worker,disk,body):
    start = disk.index(body)-MIB
    for n,cut in ((0,None),(17,"created"),(17,"done")):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            args = ["--driver","ext4","--partition",1,"--inspect-allocation",f"{start}:{len(body)}"]
            if n:args+=["--allocation-bins",n]
            if cut=="done":args+=["--member-sha256","data="+digest(disk[MIB:33*MIB])]
            j = Job(exe,worker,root,striped(root,disk,4096,2),args)
            p = j.plan()
            ref = ("--work",j.work,"--job",p["id"])
            if cut and worker:
                j.stop(p,cut)
                if cut=="created":
                    deny(exe,ref)
                    j.call("resume",p)
            else:j.call("run",p)
            a = compare(exe,ref,j.report(p))
            assert a["partition"]==1 and a["free_bytes"]==len(body)
            j.call("resume",p)
            deny(exe,ref,"--snapshot",a["snapshot"])
            b = compare(exe,ref,j.report(p))
            assert a.pop("snapshot")!=b.pop("snapshot") and a==b
            assert not list(j.out.iterdir())
    print(TAG,"partition",3,len(body),"expired",3,"restart",int(bool(worker))*2,flush=True)


def rejected(exe,raw):
    for flags in (("--inspect-allocation","0:8192","--allocation-history"),
                  ("--include-live",)):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            s,_,_ = run_job(exe,root,raw,["--driver","ext4",*flags])
            deny(exe,("--work",root/"work","--job",s["job_id"]))
    for flags in ((),("--allocation-bins",9)):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            s,_,_ = run_job(exe,root,bytes(32768),["--driver","ext4","--inspect-allocation","0:8192",*flags])
            ref = ("--work",root/"work","--job",s["job_id"])
            b = compare(exe,ref,cli(exe,"query",*ref))
            assert b["unknown_bytes"]==8192 and b["status"]=="partial" and b["allocation_status"]=="not_matched"
    print(TAG,"negative",2,"unknown",2,flush=True)


def realtime(exe):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        create(root,"both")
        doc = spec(root,rt="rt")
        with (root/"rt").open("rb") as f:
            sha = hashlib.file_digest(f,"sha256").hexdigest()
        for n in (0,9,13):
            opts = ["--driver","xfs","--inspect-allocation","0:4096","--allocation-member","fast"]
            if n:opts+=["--allocation-bins",n]
            if n==13:opts+=["--member-sha256","fast="+sha]
            j = Job(exe,None,root/str(n),doc,opts)
            p = j.plan()
            j.call("run",p)
            ref = ("--work",j.work,"--job",p["id"])
            r = j.report(p)
            b = compare(exe,ref,r)
            assert b["member"]=="fast" and b["free_bytes"]==4096
            if n==13:
                assert len(r["verified_members"])==1 and len(r["attachments"])==2
                for path in ("rt","image","log"):(root/path).rename(root/(path+".offline"))
                assert b==compare(exe,ref,r)
    print(TAG,"realtime",3,4096,"verified",1,flush=True)


def ordinary(exe):
    marks = []
    def inspect(exe,raw,name,start,length,*extra):
        results = []
        for n in (0,min(13,length)):
            with TemporaryDirectory() as tmp:
                root = Path(tmp)
                args = ["--driver",name,"--inspect-allocation",f"{start}:{length}",
                        "--max-read",8*MIB,*extra]
                if n:args+=["--allocation-bins",n]
                s,_,_ = run_job(exe,root,raw,args)
                ref = ("--work",root/"work","--job",s["job_id"])
                r = cli(exe,"query",*ref)
                if n==0:detail = allocation.checked(r,name,start,length)
                (root/"source").rename(root/"away")
                b = compare(exe,ref,r)
                results.append([b.get(k) for k in (*NUM,"largest_free","free_runs","status")])
                marks.append((name,b["status"]))
        assert results[0]==results[1]
        return detail
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        allocation.ext(exe,root,inspect)
        allocation.nt(exe,root,inspect)
        allocation.xfs(exe,root,inspect)
        allocation.layered(exe,inspect)
        allocation.removable(exe,inspect)
    print(TAG,"ordinary",len(set(name for name,_ in marks)),len(marks),sum(s=="partial" for _,s in marks),flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    worker = os.getenv("DRE_RESTART_TEST")
    disk,body = gpt_ext4_disk()
    raw = disk[MIB:33*MIB]
    direct(exe,prior,raw)
    layout(exe,worker,disk,body)
    rejected(exe,raw)
    realtime(exe)
    ordinary(exe)

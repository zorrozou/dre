"""IX02g. Compare byte bins with independent current-allocation oracles."""
from collections import Counter
import hashlib
import json
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, run_job
import allocation
from allocation_profile_tokens import profile_rows
from restart import Job
from storage import striped
from xfs_v4_ranges import free_extents, make_input
from xfsbackup import field
from xfsdevices import require_lab

TAG = "IX02g"
CASES = Counter()


def evidence(rows):
    h = hashlib.sha256(b"dre-allocation-evidence/1\x00")
    for r in rows:
        h.update(struct.pack(">QQ",r["offset"],r["length"]))
        for s in (r["kind"],r["source"],r.get("owner",""),r["at"].get("timeline","")):
            data = s.encode()
            h.update(struct.pack(">H",len(data))+data)
        h.update(struct.pack(">Q?",r["at"].get("order",0),r["confirmed"]))
    return h.hexdigest()


def shape(a,n):
    profile = a["profile"]
    assert not a.get("segments") and not a.get("evidence") and not a.get("history")
    assert len(profile["bins"])==n and len(profile["evidence_sha256"])==64
    size,extra = divmod(a["length"],n)
    where = a["offset"]
    sums = Counter()
    for i,r in enumerate(profile["bins"]):
        assert r["offset"]==where and r["length"]==size+int(i<extra)
        assert 0<=r["shared_bytes"]+r["reserved_bytes"]<=r["occupied_bytes"]
        keys = ("free_bytes","occupied_bytes","unknown_bytes","conflict_bytes")
        assert all(r[k]>=0 for k in keys) and sum(r[k] for k in keys)==r["length"]
        for k in keys:
            sums[k]+=r[k]
        where+=r["length"]
    assert all(a[k]==sums[k] for k in keys) and where==a["offset"]+a["length"]
    return profile


def verify(a,d,n):
    assert d["status"]==a["status"]
    p = shape(a,n)
    want = profile_rows(d["segments"],d["offset"],d["length"])
    for k,value in want.items():
        assert (a[k] if k in a else p.get(k))==value,(k,value,a)
    assert p["observations"]==len(d.get("evidence") or [])
    assert p["evidence_sha256"]==evidence(d.get("evidence") or [])
    for row in p["bins"]:
        counts = Counter()
        for w in d["segments"]:
            overlap = min(row["offset"]+row["length"],w["offset"]+w["length"])-max(row["offset"],w["offset"])
            if overlap>0:
                k = w["allocation"]
                if k=="free" and w.get("unconfirmed"):
                    k = "unknown"
                counts[k]+=overlap
        for k in ("free","shared","unknown","conflict","reserved"):
            assert counts[k]==row[k+"_bytes"]


def ordinary(exe,raw,name,start,length,*extra):
    detail = allocation.inspect(exe,raw,name,start,length,*extra)
    n = min(13,length)
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        args = ["--driver",name,"--inspect-allocation",f"{start}:{length}","--allocation-bins",n,
                "--max-read",8<<20,*extra]
        s,items,bodies = run_job(exe,root,raw,args)
        assert not items and not bodies and not list((root/"out").iterdir())
        r = cli(exe,"query","--work",root/"work","--job",s["job_id"])
        assert r["summary"]["read_bytes"]==2*s["read_bytes"]
        verify(r["allocation"],detail,n)
    CASES[name]+=1
    return detail


def current(exe,root,path,start,length,n,mode="v4-primary",extra=(),prior=None):
    with TemporaryDirectory(dir=root) as tmp:
        work,out = Path(tmp)/"w",Path(tmp)/"o"
        work.mkdir()
        out.mkdir()
        flags = ("--allocation-bins",n) if n else ()
        p = cli(exe,"plan","--source",path,"--work",work,"--output",out,"--driver","xfs","--method",mode,
                "--inspect-allocation",f"{start}:{length}","--max-read",8<<20,*flags,*extra)
        if n:
            assert p["request"]["allocation_bins"]==n and "+allocation-bins/1" in p["algorithm"]
        plan = Path(tmp)/"plan.json"
        plan.write_text(json.dumps(p))
        auth = ("--plan",plan,"--approve",p["id"])
        if prior:
            cli(prior,"run",*auth,fail=True)
        cli(exe,"run","--plan",plan,"--approve",p["id"]+"0",fail=True)
        assert not list(out.iterdir()) and not list(work.iterdir())
        s = cli(exe,"run",*auth)
        ref = ("--work",work,"--job",p["id"])
        r = cli(exe,"query",*ref)
        a = r["allocation"]
        assert s==r["summary"] and not r.get("receipts") and not r.get("candidates")
        assert not s["written"] and not s["delivered"] and not s["scanned"]
        if n:
            shape(a,n)
        after = cli(exe,"resume",*auth)
        assert after["read_bytes"]==2*s["read_bytes"] and cli(exe,"query",*ref)["allocation"]==a
        assert not list(out.iterdir())
        return a,s["read_bytes"]


def dense(exe,prior,worker,root):
    path,_,original = make_input(root)
    x = path.read_bytes()
    free = free_extents(x,path)
    total = sum(k for _,k in free)
    first,size = max(free,key=lambda v:v[1])
    a,io = current(exe,root,path,0,len(x),17,prior=prior)
    b,other = current(exe,root,path,0,len(x),17,"v4-owners")
    for result in (a,b):
        p = result["profile"]
        assert p["observations"]>65536 and p["free_runs"]==len(free)
        assert result["status"]=="completed" and result["free_bytes"]==total
        assert p["largest_free"]==dict(offset=first,length=size)
        for r in p["bins"]:
            want = sum(max(0,min(lo+n,r["offset"]+r["length"])-max(lo,r["offset"])) for lo,n in free)
            assert want==r["free_bytes"]
    assert a["profile"]["evidence_sha256"]!=b["profile"]["evidence_sha256"]
    assert io<other<4<<20
    print("V4 profile readings",io,other,a["profile"]["observations"],b["profile"]["observations"],len(free),total)
    print(TAG,"large",2,17,2)
    start,length = 8591,2917351
    detail,cost = current(exe,root,path,start,length,0)
    small,cost2 = current(exe,root,path,start,length,29)
    verify(small,detail,29)
    assert cost==cost2
    sec,step = field(x,102,2),field(x,4)*field(x,84)
    broken = field(x,step+sec+16)*field(x,4)+step
    for mode,unknown in (("v4-primary",step),("v4-owners",len(x))):
        gap,_ = current(exe,root,path,0,len(x),11,mode,extra=("--gap",f"{broken+9}:1"))
        assert gap["unknown_bytes"]==unknown and gap["status"]=="partial",gap
        assert gap["free_bytes"]==(0 if unknown==len(x) else sum(n for p,n in free if p<step or p>=step*2))
    prefix = ("--source",path,"--work",root/"w","--output",root/"o","--driver","xfs")
    (root/"w").mkdir()
    (root/"o").mkdir()
    req = ("--inspect-allocation","0:10")
    options = [("--allocation-bins",1),*(req+("--allocation-bins",v) for v in ("0","-1","257","11","xx","99999999999999"))]
    flags = (*req,"--allocation-bins",5)
    options.extend(flags+x for x in (("--allocation-bins",1),("--max-candidates",4),("--allocation-history",),
                                       ("--method","v4-free"),("--list-only",),("--inspect-directories",),("--include-live",)))
    for option in options:
        cli(exe,"plan",*prefix,*option,fail=True)
    assert not list((root/"w").iterdir()) and not list((root/"o").iterdir())
    print(TAG,"policies",len(options),"gaps",2,"unaligned",1)
    if worker:
        lead = 513
        raw = bytes(lead)+x+bytes(-(lead+len(x))%(4<<20))
        spec = striped(root,raw,1<<20,4)
        args = ("--driver","xfs","--method","v4-primary","--read",f"{lead}:{len(x)}",
                "--inspect-allocation",f"0:{len(x)}","--allocation-bins",17)
        for cut in ("created","done"):
            j = Job(exe,worker,root/cut,spec,args)
            p = j.plan()
            j.stop(p,cut)
            for _ in range(2):
                j.call("resume",p)
                got = j.report(p)
                assert got["allocation"]["profile"]==a["profile"] and not list(j.out.iterdir())
        print(TAG,"restart",4,lead,2,2)
    assert digest(path.read_bytes())==original


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True) if os.getenv("DRE_RESTART_TEST") else None
    with TemporaryDirectory() as tmp:
        dense(exe,prior,worker,Path(tmp))
    with TemporaryDirectory() as tmp:
        where = Path(tmp)
        allocation.ext(exe,where,ordinary)
        allocation.nt(exe,where,ordinary)
        allocation.xfs(exe,where,ordinary)
        allocation.layered(exe,ordinary)
        allocation.removable(exe,ordinary)
    print(TAG,"compared",len(CASES),sum(CASES.values()),sorted(CASES.items()))

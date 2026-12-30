"""FC07a.3. Check a full Linux XFS V4 carve across a dense allocation map."""
from pathlib import Path
from tempfile import TemporaryDirectory
import os
import subprocess
import sys

from acceptance import cli, digest
from ext4 import tool, kernel_image
from lucene import make
from restart import Job, compare
from xfsbackup import field
from xfsdevices import require_lab

MODE = ("--driver","xfs","--method","v4-free","--driver","lucene","--free-carves-only","--max-read",16<<30)
SAMPLE = "xfs-groups-v4-ranges-small"


def free_extents(x,path):
    b,ag,sec = field(x,4),field(x,84),field(x,102,2)
    assert b==1024
    reserved = set()
    for g in range(field(x,88)):
        off = g*ag*b
        first = field(x,off+sec+40)
        for i in range(field(x,off+sec+48)):
            p = off+3*sec+4*((first+i)%(sec//4))
            reserved.add(off+field(x,p)*b)
    free = []
    lines = tool("xfs_db","-f","-r","-c","freesp -d",path).decode().splitlines()
    assert lines[0].split()==["agno","agbno","len"]
    for line in lines[1:]:
        if line.lstrip().startswith("from"):
            break
        g,k,n = map(int,line.split())
        p = (g*ag+k)*b
        if p in reserved:
            assert n==1
            reserved.remove(p)
        else:
            free.append((p,n*b))
    else:
        raise AssertionError("truncated freesp")
    free.sort()
    assert not reserved and len(free)>33000
    assert all(a+l<=c for (a,l),(c,_) in zip(free,free[1:]))
    assert sum(l for a,l in free)==sum(field(x,g*ag*b+sec+52)*b for g in range(field(x,88)))
    return free


def make_input(root):
    m = {}
    x = bytearray(kernel_image(SAMPLE,m))
    b,sec = field(x,4),field(x,102,2)
    path = root/"image"
    path.write_bytes(x)
    free = free_extents(x,path)
    assert m["sparse"][1]==37000
    initial = m["initial"]
    mapping = {}
    for offset,physical,length in initial:
        assert offset==len(mapping)*b and length%b==physical%b==0
        for i in range(0,length,b):
            mapping[(offset+i)//b]=physical+i
    old = set(mapping.values())
    assert len(old)==74002
    cleared = {p for p,n in free if n==b}
    # One site still allocated, one site now free but covered by the
    # original file, and a later free region outside its initial mapping.
    gone = next(k for k in range(513,2048,2) if mapping[k] in cleared)
    used = mapping[gone-1]
    former = mapping[gone]
    assert not any(start<=used<start+length for start,length in free)
    last = next(p+4*b for p,n in reversed(free) if n>=12*b and p>max(old))
    size = sum(1 for p,n in free if former<p<last and n==b)
    assert size>=32769 and field(x,sec+28)>=3 and field(x,sec+32)>=3
    hits = {}
    for i,(p,state) in enumerate(((used,"used"),(former,"claimed"),(last,"free"))):
        data = make(b"Lucene90CompoundData",4,bytes([74+i])*55)
        assert not any(x[p:p+b]) and len(data)+79<b
        hits[p+79] = (data,state)
        x[p+79:p+79+len(data)] = data
    path.write_bytes(x)
    path.chmod(0o400)
    print("V4 allocation intervals",len(free),size,"three levels",len(initial))
    return path,hits,digest(x)


def check(exe,prior,worker,root):
    path,hits,original = make_input(root)
    doc = dict(members=[dict(id="data",path=str(path))],views=[],target="data")
    if prior:
        old = Job(prior,None,root/"prior",doc,MODE)
        plan = old.plan()
        proc = subprocess.run([prior,"run","--plan",old.root/(plan["id"]+".json"),"--approve",plan["id"]],
                              capture_output=True,timeout=95)
        assert proc.returncode!=0 and b"budget exhausted" in proc.stderr,proc.stderr[-300:]
        report = old.report(plan)
        assert report["summary"]["status"]=="budget_exhausted" and not report.get("receipts")
        assert not any(q.is_file() for q in old.out.rglob("*"))
        assert {c["region"]["offset"] for c in report["candidates"]}==set(hits)
        print("V4 intervals prior budget",len(hits),0)
    j = Job(exe,worker,root/"new",doc,MODE)
    p = j.plan()
    if prior:
        cli(prior,"run","--plan",j.root/(p["id"]+".json"),"--approve",p["id"],fail=True)
    j.call("run",p)
    r = j.report(p)
    assert r["summary"]["status"]=="completed" and len(r["candidates"])==3
    assert r["filesystems"][0]["objects"]==0
    for c in r["candidates"]:
        at = c["region"]["offset"]
        data,state = hits[at]
        assert len(data)==c["region"]["length"] and c["carve_space"]["state"]==state
        if state!="free":
            assert c["carve_space"]["blocker"]==c["region"] and c["disposition"]=="withheld"
            assert not any(a["candidate_id"]==c["id"] for a in r["receipts"])
    assert {c["region"]["offset"] for c in r["candidates"]}==set(hits)
    data, = [raw for raw,state in hits.values() if state=="free"]
    assert j.files(p,r)==[data]
    j.call("resume",p)
    compare(j.report(p),r)
    assert j.files(p,r)==[data]
    print("FC07a.3 disk",37000,3,"used claimed free",len(data))
    if worker:
        restart = Job(exe,worker,root/"resume",doc,MODE)
        plan = restart.plan()
        restart.stop(plan,"intent")
        for _ in range(2):
            restart.call("resume",plan)
            out = restart.report(plan)
            assert restart.files(plan,out)==[data]
            assert [(c["region"],c["carve_space"]) for c in out["candidates"]]==[(c["region"],c["carve_space"]) for c in r["candidates"]]
        print("FC07a.3 disk restart",1,2,1)
    assert digest(path.read_bytes())==original


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as td:
        check(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None,
              Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True) if os.environ.get("DRE_RESTART_TEST") else None,Path(td))

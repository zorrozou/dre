"""CP02c. Select XFS stages on temporary, kernel-generated images."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest, cli
from baseline import COMMON, SHARED, run_one
from ext4 import kernel_image
from preview import Pair
from restart import Job, snapshot
from xfs import MIB, REPORT, FRAGMENTS, LOST
from xfsdevices import require_lab
from xfscases import FROZEN

XFS=("--driver","xfs")
LIVE=("--include-live",)
HISTORY=("--method","journal")
CURRENT=("--method","current",*LIVE)
RAW=("--method","no-log",*LIVE)
FRAG=("--allow-partial",)
ACTIVE=[b"live",b"M"*MIB]


def bodies(j,p,r):
    out=j.target/("job-"+p["id"])
    rec=r.get("receipts") or []
    assert {a["file"] for a in rec}==set(snapshot(out))
    body=[]
    for a in rec:
        b=(out/a["file"]).read_bytes()
        assert a["verified"] and len(b)==a["logical"]["length"] and digest(b)==a["sha256"]
        body.append(b)
    assert sum(map(len,body))==r["summary"]["written"]
    return sorted(body)


def stage(j,opts,want):
    p=j.plan(*XFS,*opts)
    r=j.run(p)
    assert bodies(j,p,r)==sorted(want),(opts,r["summary"])
    return p,r


def log_area(data):
    block=int.from_bytes(data[4:8],"big")
    aglen=int.from_bytes(data[84:88],"big")
    raw=int.from_bytes(data[48:56],"big")
    ag,off=divmod(raw,1<<data[124])
    start=(ag*aglen+off)*block
    size=block*int.from_bytes(data[96:100],"big")
    assert 0<start<start+size<len(data) and data[start:start+4]==bytes.fromhex("feedbabe")
    return start,size


def check(exe,old):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        image=kernel_image("xfs")
        j=Pair(exe,root,image)
        start,size=log_area(image)
        gap=("--gap",str(start)+":"+str(size))
        l=j.plan(*XFS,"--list-only")
        table=j.run(l)
        assert not j.target.exists() and not table.get("receipts") and len(table["candidates"])==4
        assert all(a["grade"]=="listed" and a["readable"]==0 for a in table["candidates"])
        p,r=stage(j,(*HISTORY,*FRAG,*LIVE),LOST+FRAGMENTS)
        assert all(a["file"]["status"]=="deleted" for a in r["candidates"])
        assert {a["id"] for a in table["candidates"]}=={a["id"] for a in r["candidates"]}
        ino=next(a["file"]["key"]["object"] for a in r["candidates"] if a["readable"]==len(REPORT))
        shared=next(a["file"]["key"]["object"] for a in r["candidates"] if a["grade"]=="partial")
        c,live=stage(j,CURRENT,ACTIVE)
        assert all(a["file"]["status"]=="live" for a in live["candidates"])
        d,raw=stage(j,RAW,ACTIVE)
        assert raw["summary"]["status"]=="partial"
        assert r["summary"]["written"]==2228238 and live["summary"]["written"]==1048580
        assert {a["id"] for a in live["candidates"]}=={a["id"] for a in raw["candidates"]}
        for a in raw["candidates"]:
            assert any(e["check"]=="XFS log inspection" and e["result"]=="skipped" for e in a["evidence"])
            assert a["file"]["links"] and not any(x["proven"] for x in a["file"]["links"])
        j.run(d,"resume",grant=c["id"],fail=True)
        stage(j,(*RAW,"--directory","project"),[])
        stage(j,(*CURRENT,"--directory","project"),ACTIVE)
        stage(j,(*HISTORY,*gap,*FRAG),[])
        stage(j,(*CURRENT,*gap),[])
        stage(j,(*RAW,*gap),ACTIVE)
        reduced=[]
        for kind in (CURRENT,RAW):
            s=j.run(j.plan(*XFS,*kind,"--list-only"))
            assert len(s["candidates"])==2 and not s.get("receipts")
            reduced.append(s["summary"]["read_bytes"])
        limited=("--list-only","--max-read",str(MIB))
        quick=j.run(j.plan(*XFS,*RAW,*limited))
        assert quick["summary"]["read_bytes"]==reduced[1]
        for phase in (CURRENT,HISTORY):
            denied=j.plan(*XFS,*phase,*limited)
            j.run(denied,fail=True)
            result=cli(j.exe,"query",*j.ref(denied))
            assert not result.get("receipts") and result["summary"]["read_bytes"]<=MIB
        assert reduced[0]>=size and 0<reduced[1]<size//100
        print("CP02c 4 deleted, 2 live, 1 missing middle, current and log-skipping list reads",*reduced,"log",size,flush=True)
        for bad in (("no-log",),("current",),("no-log","current"),("current","standard"),("journal","standard"),("no-log","residue"),("journal","backup"),("no-log","journal"),("journal","journal")):
            j.plan(*XFS,*[a for m in bad for a in ("--method",m)],*(LIVE if len(bad)>1 else ()),fail=True)
        index=j.run(j.plan(*XFS,*HISTORY,"--save-index","--list-only"))["summary"]["index_id"]
        args=("--from-index",index)
        _,single=stage(j,(*HISTORY,*args,"--object",ino),[REPORT])
        assert single["summary"]["reused_index"]==index
        for kind in (CURRENT,RAW,()):
            bad=j.plan(*XFS,*kind,*args)
            j.run(bad,fail=True)
        _,two=stage(j,(*HISTORY,*args,*FRAG,"--object",shared),FRAGMENTS)
        assert sorted(a["logical"]["offset"] for a in two["receipts"])==[0,2*MIB]
        _,miss=stage(j,(*HISTORY,"--object","1111"),[])
        assert miss["summary"]["unmatched"]==["1111"]
        stage(j,(*HISTORY,*FRAG,"--max-write","2228238"),LOST+FRAGMENTS)
        low=j.plan(*XFS,*HISTORY,*FRAG,"--max-write",str(MIB))
        j.run(low,fail=True)
        cut=cli(exe,"query",*j.ref(low))
        assert 0<=cut["summary"]["written"]<=MIB
        before=snapshot(j.target/("job-"+low["id"]))
        bodies(j,low,cut)
        j.run(low,"resume",fail=True)
        assert before==snapshot(j.target/("job-"+low["id"]))
        assert j.src.read_bytes()==image
        print("CP02c 9 invalid requests, 3 incompatible indexes, 2 selected ranges, missing inode, exact and short caps",cut["summary"]["written"],flush=True)
        if old:
            legacy(j,ino,shared,old)
        if os.environ.get("DRE_RESTART_TEST"):
            restart(j,image)

def legacy(j,ino,shared,tools):
    for name,sha in FROZEN.items():
        assert digest((tools/name).read_bytes())==sha
    source=digest(j.src.read_bytes())
    target=COMMON|SHARED|{"live":b"live","used":b"M"*MIB}
    def case(key,args,expect=None,code=0):
        go=key.startswith("g")
        cmd=[tools/("xfsrecover-go" if go else "xfsrecover")]
        cmd.extend(["-out","$OUT"] if go else ["-q","-o","$OUT"])
        r=run_one(j.src,key,[*cmd,*args,"$INPUT"],target,
                  lambda rel:rel.startswith(("files/","partial/","raw/")))
        assert r["exit"]==code,(key,r["exit"],code)
        if expect is not None:
            assert set(r["confirmed"])==set(expect),(key,r["confirmed"])
        return [a for a in r["items"] if a.get("role")=="payload"]

    assert not case("g-list",["-list"],[])
    g=j.root/"g-list"/"out"
    report=[json.loads(line) for line in (g/"report.jsonl").read_text().splitlines()]
    assert len(report)==4 and {int(ino),int(shared)}<={r["ino"] for r in report}
    assert {s for r in report if r["ino"]==int(ino) for s in r["paths"]}=={
        "project/renamed","project/report-link","project/report.txt"}
    case("g-ino",["-ino",ino],["report"])
    case("g-index",["-index",g/"blocks.json","-ino",ino],["report"])
    frag,=case("g-partial",["-ino",shared,"-partial"],SHARED)
    assert frag["middle"]=="zero-filled"
    for i,arg in enumerate((["-raw"],["-no-parent"],["-jobs","1"],["-no-resume"],["-infer"])):
        case("g"+str(i),arg,COMMON)
    assert not (j.root/"g3/out/.resume").exists()
    case("g-many",["-jobs","32","-partial"],COMMON|SHARED)
    many=j.root/"g-many/out"
    def stable():return {b.relative_to(many):digest(b.read_bytes()) for d in ("files","partial") for b in (many/d).iterdir() if b.is_file()}
    before=stable()
    resume=subprocess.run([tools/"xfsrecover-go","-resume",many],cwd=j.root,capture_output=True,timeout=120)
    assert resume.returncode==0 and before and before==stable()
    assert digest(j.src.read_bytes())==source
    case("g-bad-jobs",["-jobs","33"],[],2)
    case("g-unmatched",["-ino","1111"],[],1)
    assert not case("g-list-direct",["-list","-no-parent"],[])
    d=j.root/"g-list-direct/out/report.jsonl"
    assert d.read_bytes()==(g/"report.jsonl").read_bytes()
    print("CP02c Go 14 runs, list, links, index, selected and missing inode, partial middle, 1/32/33 jobs, raw, infer, checkpoint modes",flush=True)
    a={"first","last","report","short"}
    for i,arg in enumerate(([],["-s"],["-A"],["-R"],["-P"],["-X"],["-N"],["--keep-padding"])):
        case("c"+str(i),arg,a|{"live","used"} if i==2 else a)
    physical=case("c-J",["-J"])
    assert all(not r.get("live_bytes") and "report" not in r.get("matches",[]) for r in physical)
    assert not case("c-skip",["-J","-R","-P","-X"],[])
    cap=case("c-cap",["-M","1"])
    live=case("c-live-cap",["-A","-M","1"])
    for k,records in [("c-cap",cap),("c-live-cap",live)]:
        # All original payloads in this experiment are nonzero. Holes
        # and padding do not contribute to the count of known bytes.
        used=0
        for rec in records:
            v=(j.root/k/"out"/rec["name"]).read_bytes()
            used+=len(v)-v.count(0)
            if rec.get("matches"):continue
            assert any(v==src[:n]+bytes(len(v)-n) for src in (SHARED["first"],target["used"]) for n in [len(v)-v.count(0)])
        assert used==MIB
    print("CP02c C 12 runs, journal disabled",len(physical),"files; 1 MiB cap apparent bytes",sum(a["length"] for a in cap),sum(a["length"] for a in live),flush=True)

def restart(pair,data):
    worker=os.environ["DRE_RESTART_TEST"]
    spec=dict(members=[dict(id="m",path=str(pair.src))],target="m")
    for phase,want in ((HISTORY,LOST+FRAGMENTS),(CURRENT,ACTIVE),(RAW,ACTIVE)):
        label=phase[1]
        base=None
        for when in ("complete","filesystem-batch","validated","intent","published"):
            j=Job(pair.exe,worker,pair.root/label/when,spec,(*XFS,*phase,*FRAG))
            p=j.plan()
            if when=="complete":j.call("run",p)
            else:
                j.stop(p,when)
                j.call("resume",p)
            r=j.report(p)
            key=[r["filesystems"],r["candidates"],r["receipts"]]
            if base is None:base=key
            assert key==base
            assert sorted(j.files(p,r))==sorted(want)
            after=snapshot(j.output(p))
            j.call("resume",p)
            assert after==snapshot(j.output(p))
        print("CP02c",label,"4 forced exits, stable receipts and repeated resume",flush=True)
    assert pair.src.read_bytes()==data


def external(exe):
    from xfsdevices import create, listing, spec, trial, validate
    with TemporaryDirectory() as td:
        root=Path(td)
        create(root,"log")
        doc=spec(root)
        r,b=trial(exe,root,doc,*HISTORY)
        validate(r,b,"log")
        for src in (doc,spec(root,missing=True)):
            current=listing(exe,root,src,*CURRENT)
            assert not current.get("candidates")
            assert current["summary"]["status"]=="partial"
        print("CP02c pending retirements remain historical, active and missing logs do not certify current files",flush=True)

if __name__=="__main__":
    require_lab()
    check(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None)
    external(Path(sys.argv[1]).resolve())

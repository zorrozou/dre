"""IO01b. Compare actual simulated read errors with declared missing sectors."""
from collections import Counter
from hashlib import sha256
import struct
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from capabilities import profiles
from driverfixtures import fixtures
from fsquality import body_sample,CASES,masked,sources,target
from fsranges import fingerprint
from restart import Job,snapshot


def build(root):
    repo=Path(__file__).resolve().parents[1]
    src=repo/"internal/source/set.go"
    original=src.read_text()
    assert original.count("\treturn f\n}")==1
    patch=original.replace("\treturn f\n}","\treturn readfault.Member(f,id)\n}")
    patch=patch.replace("import (",'import (\n "github.com/zorrozou/dre/test/readfault"')
    replacement=root/"set.go"
    replacement.write_text(patch)
    overlay=root/"inject.json"
    overlay.write_text(json.dumps({"Replace":{str(src):str(replacement)}}))
    exe=root/"simulate"
    env=dict(os.environ,CGO_ENABLED="0",GOPROXY="off")
    subprocess.run(["go","build","-overlay",overlay,"-trimpath","-o",exe,"./cmd/dre"],
                   cwd=repo,check=True,env=env,timeout=240)
    assert original==src.read_text()
    return exe


def sectors(spec,points):
    answer={}
    for member in spec["members"]:
        if member["id"] not in points:continue
        size=Path(member["path"]).stat().st_size
        ranges=[]
        for start,n in points[member["id"]]:
            assert 0<=start<start+n<=size
            first=start//512*512
            end=min(size,((start+n+511)//512)*512)
            ranges.append((first,end-first))
        answer[member["id"]]=ranges
    assert answer.keys()==points.keys()
    return answer


def independent(spec,losses,report):
    """Compute the expected media digest and gaps from ordinary files."""
    members={m["id"]:Path(m["path"]) for m in spec["members"]}
    ids=["data",*[a["id"] for a in spec.get("attachments",[])]]
    assert set(ids)==set(members)
    gaps={"data":report["summary"].get("gaps") or []}
    gaps.update({r["id"]:r.get("gaps") or [] for r in report.get("attachments",[])})
    seals=[]
    for ident in ids:
        raw,gone=sha256(),sha256()
        spans=losses.get(ident,[])
        assert [(row["offset"],row["length"]) for row in gaps[ident]]==spans
        with members[ident].open("rb") as src:
            cursor=0
            for start,n in [*spans,(members[ident].stat().st_size,0)]:
                assert cursor<=start
                while cursor<start:
                    data=src.read(min(1<<20,start-cursor))
                    assert data
                    raw.update(data)
                    cursor+=len(data)
                if n:
                    gone.update(struct.pack(">QQ",start,n))
                    cursor+=n
                    src.seek(cursor)
        seals.append(sha256(raw.digest()+gone.digest()).hexdigest())
    return seals[0] if len(seals)==1 else sha256("".join(seals).encode()).hexdigest()


def key(x):
    f=x["file"]
    k=f["key"]
    return (k["object"],k.get("generation",""),k.get("stream",""),f["status"],
            tuple(sorted(l["path"] for l in f.get("links",[]) if l["proven"])))


def delivery(job,p,report):
    index={x["id"]:key(x) for x in report.get("candidates") or []}
    data=job.files(p,report)
    return Counter((index[r["candidate_id"]],r["logical"]["offset"],len(part),digest(part))
                   for r,part in zip(report.get("receipts") or [],data,strict=True))


def candidates(report):
    def intervals(x):
        for y in x["content"] or []:
            state=y["state"]
            if state in ("missing","unreadable"):state="loss"
            yield y["offset"],y["length"],state
    return Counter((key(x),x["grade"],x["disposition"],x["readable"],x["region"]["length"],tuple(intervals(x)))
                   for x in report.get("candidates") or [])


def run(exe,here,driver,spec,mode,inject=None):
    job=Job(exe,None,here,spec,["--driver",driver,"--include-live","--allow-partial"])
    p=job.plan()
    raw=job.root/(p["id"]+".json")
    env=dict(os.environ)
    if inject is not None:env["DRE_LAB_UNREADABLE"]=json.dumps(inject)
    result=subprocess.run([exe,"run","--plan",raw,"--approve",p["id"]],env=env,capture_output=True,timeout=150)
    hit={row.split()[2].decode() for row in result.stderr.splitlines() if row.startswith(b"IO01b member ")}
    if inject is not None:assert hit==inject.keys(),(driver,mode,hit,inject,result.stderr[-140:])
    else:assert not hit
    if mode=="metadata" and driver=="overlay":
        assert result.returncode==1 and b"incomplete overlay layer manifest" in result.stderr
        state=json.loads(result.stdout)
        assert state["status"]=="interrupted" and state["written"]==state["delivered"]==0 and not state.get("candidates"),state
        assert job.report(p)["summary"]==state
        assert not snapshot(job.out)
        return None
    assert result.returncode==0,result.stderr[-150:]
    report=job.report(p)
    assert json.loads(result.stdout)==report["summary"]
    state=json.loads((job.work/("job-"+p["id"])/"state.json").read_bytes())["body"]
    return report,state["source_digest"],delivery(job,p,report)


def exercise(exe,sim,root,driver,truth):
    spec=sources(root/driver)
    before=fingerprint(spec)
    base=root/("job-"+driver)
    clean,_,_=run(exe,base/"whole",driver,spec,"whole")
    sample=body_sample(spec,driver,clean,truth)
    metadata={m["id"]:CASES[driver][2] for m in spec["members"] if m["id"]=="data" or driver=="btrfs"}
    for mode,points in (("body",sample[2]),("metadata",metadata)):
        missing=sectors(spec,points)
        expected=run(exe,base/(mode+"-map"),driver,masked(spec,missing),mode)
        actual=run(sim,base/(mode+"-io"),driver,spec,mode,missing)
        if expected is None:
            assert actual is None
            print("IO01b refused",driver,mode,flush=True)
            continue
        a,seal,want=expected
        b,check,got=actual
        assert seal==check==independent(spec,missing,b),(driver,mode,"fingerprint",a["summary"]["read_bytes"],b["summary"]["read_bytes"])
        assert got==want,(driver,mode,"delivery",len(got),len(want))
        assert candidates(a)==candidates(b),(driver,mode,"candidates")
        for field in ("status","written","delivered","candidates","withheld","gaps"):
            assert a["summary"].get(field)==b["summary"].get(field),(driver,mode,field)
        assert a["summary"]["status"]!="completed"
        if mode=="metadata":
            assert not got and b["filesystems"][0]["status"] in ("not_matched","partial","unsupported")
        if mode=="body":
            label=key(target(clean,sample[0]))
            data=sample[1]
            for (item,start,n,chk),count in got.items():
                if item==label:
                    assert 0<=start<start+n<=len(data) and n<len(data)
                    assert count==1 and digest(data[start:start+n])==chk
        print("IO01b matched",driver,mode,b["summary"]["delivered"],b["summary"]["written"],
              sum(x["length"] for x in (b["summary"].get("gaps") or [])),len(missing),flush=True)
    assert fingerprint(spec)==before


def main(exe):
    deps=subprocess.check_output(["go","list","-deps","./cmd/dre"],text=True).splitlines()
    assert not any(d.endswith("/test/readfault") for d in deps)
    active={x["name"] for x in profiles(exe,"--details")["profiles"] if x["kind"]=="filesystem"}
    with TemporaryDirectory() as td:
        root=Path(td).resolve()
        sim=build(root)
        samples=root/"samples"
        samples.mkdir()
        truth=fixtures(samples)
        assert active==CASES.keys()==truth.keys()
        errors=[]
        for driver in sorted(active):
            try:exercise(exe,sim,samples,driver,truth[driver])
            except Exception as e:
                e.add_note("IO01b "+driver)
                errors.append(e)
                print("IO01b failed",driver,type(e).__name__,str(e)[:100],flush=True)
        if errors:raise ExceptionGroup("sector failure checks",errors)
        print("IO01b all",len(active),2*len(active),flush=True)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("DRE_PRIVATE_MOUNT")=="1"
    main(Path(sys.argv[1]).resolve(strict=True))

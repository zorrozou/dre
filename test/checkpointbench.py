"""Optional matched binary measurements on Linux. Use only disposable storage."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from preview import Pair,GZIP,BODY,cli


def measure(exe,meter,folder,data,n,estimate):
    folder.mkdir()
    j=Pair(exe,folder,data)
    p=j.plan(*GZIP,"--max-candidates",65536,*(["--report-only"] if estimate else []))
    f=folder/"plan.json"
    f.write_text(json.dumps(p))
    args=json.dumps(["run","--plan",str(f),"--approve",p["id"]])
    env={**os.environ,"DRE_LAB_MEASURE":args}
    with open(folder/"summary","wb") as out:
        proc=subprocess.Popen([meter,"-test.run=^TestMeasureCheckpoint$","-test.timeout=180s"],env=env,stdout=out)
        _,status,usage=os.wait4(proc.pid,0)
        proc.returncode=os.waitstatus_to_exitcode(status)
        assert proc.returncode==0
    first,last,elapsed=json.loads((folder/"summary").read_bytes().splitlines()[0])
    def values(raw):return {k:int(v) for k,v in (x.split(": ") for x in raw.splitlines())}
    io={k:v-values(first)[k] for k,v in values(last).items()}
    doc=cli(exe,"query",*j.ref(p),"--summary")
    assert doc["status"]=="completed" and doc["candidates"]==n
    delivered=0 if estimate else n
    assert doc["delivered"]==delivered
    out=j.target/("job-"+p["id"])
    work=j.work/("job-"+p["id"])
    if estimate:
        assert not j.target.exists() and doc["preview"]["files"]==n and doc["preview"]["bytes"]==n*len(BODY)
    else:
        assert len(list(out.iterdir()))==n and all(x.read_bytes()==BODY for x in out.iterdir())
    ref=j.ref(p)
    d=cli(exe,"diagnose",*ref)
    assert d["finished"] and d["output_files"]==delivered and d["candidates"]==n and (estimate or d["whole"]==n) and not d.get("signals")
    report=cli(exe,"query",*ref)
    assert all(v["verified"] for v in (report["receipts"] or []))
    truth=(doc["read_bytes"],doc["written"],report["candidates"],report["receipts"],doc.get("preview"))
    assert j.src.read_bytes()==data
    files=list(work.iterdir())
    stats=(io["wchar"],io["syscw"],sum(x.stat().st_size for x in files),
           usage.ru_maxrss,doc["read_bytes"],doc["written"],round(elapsed,2),
           round((usage.ru_utime+usage.ru_stime)*1000,2))
    return stats,truth


def main(exe,old,new,estimate=False):
    prefix="PF01b" if estimate else "PF01a"
    for n in ((2047,2048,8192,20480) if estimate else (127,128,256,1024)):
        for round in range(3):
            results={}
            for label in (["before","after"] if round%2==0 else ["after","before"]):
                with TemporaryDirectory() as d:
                    meter=old if label=="before" else new
                    stats,truth=measure(exe,meter,Path(d)/"job",(BODY+bytes(17))*n,n,estimate)
                    results[label]=truth
                    print(prefix,"sample",n,round,label,*stats,flush=True)
            assert results["before"]==results["after"]
            print(prefix,"equal",n,round,flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or sys.platform!="linux" or os.geteuid()==0:
        raise SystemExit("Use the test lab")
    main(*(Path(s).resolve() for s in sys.argv[1:4]),estimate=sys.argv[4:]==["--estimate"])

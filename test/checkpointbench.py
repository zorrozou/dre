"""Optional matched binary measurements on Linux. Use only disposable storage."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from preview import Pair,GZIP,BODY,cli


def measure(exe,meter,folder,data,n):
    folder.mkdir()
    j=Pair(exe,folder,data)
    p=j.plan(*GZIP,"--max-candidates",65536)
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
    assert doc["status"]=="completed" and doc["candidates"]==doc["delivered"]==n
    out=j.target/("job-"+p["id"])
    work=j.work/("job-"+p["id"])
    assert len(list(out.iterdir()))==n and all(x.read_bytes()==BODY for x in out.iterdir())
    ref=j.ref(p)
    d=cli(exe,"diagnose",*ref)
    assert d["finished"] and d["output_files"]==n and d["whole"]==n and not d.get("signals")
    report=cli(exe,"query",*ref)
    assert all(v["verified"] for v in report["receipts"])
    truth=(doc["read_bytes"],doc["written"],report["candidates"],report["receipts"])
    assert j.src.read_bytes()==data
    files=list(work.iterdir())
    stats=(io["wchar"],io["syscw"],sum(x.stat().st_size for x in files),
           usage.ru_maxrss,doc["read_bytes"],doc["written"],round(elapsed,2),
           round((usage.ru_utime+usage.ru_stime)*1000,2))
    return stats,truth


def main(exe,old,new):
    for n in (127,128,256,1024):
        for round in range(3):
            results={}
            for label in (["before","after"] if round%2==0 else ["after","before"]):
                with TemporaryDirectory() as d:
                    meter=old if label=="before" else new
                    stats,truth=measure(exe,meter,Path(d)/"job",(BODY+bytes(17))*n,n)
                    results[label]=truth
                    print("PF01a sample",n,round,label,*stats,flush=True)
            assert results["before"]==results["after"]
            print("PF01a equal",n,round,flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or sys.platform!="linux" or os.geteuid()==0:
        raise SystemExit("Use the test lab")
    main(*(Path(s).resolve() for s in sys.argv[1:]))

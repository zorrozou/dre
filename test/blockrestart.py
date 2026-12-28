"""OS01g. Stop the client with a live block handle, then reattach identical bytes."""
import gzip
import json
import os
from pathlib import Path
from random import Random
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from restart import Job,compare,snapshot

STAGES=("created","batch","validated","reserved","writing","intent","published","receipt",
        "batch-reserved","batch-writing","batch-ready","done")
CHUNK=4096


def bodies():
    rng=Random(2013)
    return [gzip.compress(rng.randbytes(n),mtime=0) for n in (4107,9706,24137,31917)]


def emit(config,index):
    data=b"x"*513+b"".join(bodies())
    n=config["members"]
    data+=bytes(-len(data)%(n*CHUNK))
    raw=b"".join(data[i:i+CHUNK] for i in range(int(index)*CHUNK,len(data),CHUNK*n))
    sys.stdout.buffer.write(raw)


def storage(d,n):
    if n==1:
        return None
    return dict(members=[dict(id=f"d{i}",path=str(d/f"node{i}"),device=True) for i in range(n)],
                views=[dict(id="joined",kind="stripe",inputs=["d0","d1"],chunk=CHUNK)],target="joined")


def plan_job(exe,config,d,name,workers=0):
    spec=storage(d,config["members"])
    job=Job(exe,config["worker"],Path(config["root"])/name,spec,("--driver","gzip"))
    opts=("--jobs",workers) if workers else ()
    if spec:
        return job,job.plan(*opts)
    p=cli(exe,"plan","--device",d/"node0","--work",job.work,"--output",job.out,*job.args,*opts)
    (job.root/(p["id"]+".json")).write_text(json.dumps(p))
    return job,p


def exercise(exe,config,d,sector):
    os.environ["DRE_REMOTE_LAB"]="1"
    n=config["members"]
    ref,p=plan_job(exe,config,d,"completed")
    ref.call("run",p)
    baseline=ref.report(p)
    assert ref.files(p,baseline)==bodies()
    for stage in STAGES:
        job,trial=plan_job(exe,config,d,stage,3 if stage.startswith("batch-") else 0)
        job.stop(trial,stage)
        # os.Exit bypassed Go defers. The kernel must release every claim.
        for i in range(n):
            fd=os.open(d/f"node{i}",os.O_RDONLY|os.O_EXCL)
            os.close(fd)
        job.call("resume",trial)
        report=job.report(trial)
        compare(report,baseline)
        assert job.files(trial,report)==bodies()
        before=snapshot(job.output(trial))
        job.call("resume",trial)
        assert snapshot(job.output(trial))==before
        compare(job.report(trial),baseline)
    pending,old=plan_job(exe,config,d,"interrupted")
    pending.stop(old,"published")
    untouched,unused=plan_job(exe,config,d,"unused")
    assert not any(untouched.work.iterdir()) and not any(untouched.out.iterdir())
    old_state={name:plan for name,plan in [("completed",p),("interrupted",old),("unused",unused)]}
    (Path(config["root"])/"prior.json").write_text(json.dumps(old_state))
    print("OS01g exits",sector,n,len(STAGES),len(STAGES)*2,flush=True)


def rebound(exe,config,d,sector):
    root=Path(config["root"])
    plans=json.loads((root/"prior.json").read_text())
    n=config["members"]
    old=plans["completed"]
    # Rebuild the same request in the same directories after replacement.
    use=("--storage",root/"completed"/"storage.json") if n==2 else ("--device",d/"node0")
    p=cli(exe,"plan",*use,"--work",root/"completed"/"work","--output",root/"completed"/"out",
          "--driver","gzip")
    assert p["request"]==old["request"] and p["id"]!=old["id"]
    def origins(plan):
        return plan["origins"] if n==2 else [plan["origin"]]
    prev,now=origins(old),origins(p)
    assert prev[:-1]==now[:-1]
    a,b=prev[-1]["block"],now[-1]["block"]
    assert a["session"]!=b["session"] and a["sequence"]!=b["sequence"]
    assert a["logical"]==b["logical"]==int(sector)
    for name,prior in plans.items():
        home=root/name
        path=home/(prior["id"]+".json")
        approved=("--plan",path,"--approve",prior["id"])
        before=snapshot(home)
        cli(exe,"run" if name=="unused" else "resume",*approved,fail=True)
        if name=="completed":
            seal=cli(exe,"query","--work",home/"work","--job",prior["id"],"--stats")["snapshot"]
            result=cli(exe,"verify",*approved,"--snapshot",seal)
            assert result["all_verified"] and result["matched"]==4
        assert snapshot(home)==before
    home=root/"completed"
    path=home/(p["id"]+".json")
    path.write_text(json.dumps(p))
    cli(exe,"run","--plan",path,"--approve",p["id"])
    r=cli(exe,"query","--work",home/"work","--job",p["id"])
    assert [(home/"out"/("job-"+p["id"])/x["file"]).read_bytes() for x in r["receipts"]]==bodies()
    print("OS01g rebound",sector,n,3,"denied, original verified, fresh plan delivered, reused number",int(a["number"]==b["number"]),flush=True)


def suite(exe,worker):
    script=Path(__file__).resolve()
    for n in (1,2):
        for size in (512,4096):
            with TemporaryDirectory(dir="/dev/shm") as tmp:
                path=Path(tmp)/"config"
                path.write_text(json.dumps(dict(root=tmp,worker=str(Path(worker).resolve()),members=n)))
                subprocess.run(["sh",script.with_name("blockmount.sh"),script,Path(exe).resolve(),path,
                                str(n),str(size),"rebind"],timeout=240,check=True)


if __name__=="__main__":
    if not __debug__ or os.getuid()==0:
        raise SystemExit("private non-root lab only")
    mode,*args=sys.argv[1:]
    if mode=="suite" and os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("DRE_PRIVATE_MOUNT")=="1":
        suite(*args)
    elif mode=="emit":
        emit(json.loads(Path(args[0]).read_text()),args[1])
    elif mode in ("exercise","rebound"):
        exe,cfg,lab,block=args
        d=Path(lab)
        assert d.parent==Path("/dev/shm") and d.name.startswith("dre-volume-")
        (exercise if mode=="exercise" else rebound)(exe,json.loads(Path(cfg).read_text()),d,block)
    else:
        raise SystemExit("isolated fixture required")

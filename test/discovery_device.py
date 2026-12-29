"""FC09i and FC09j. Read-only synthetic loop devices, including a fresh disk session."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from blockrestart import storage
from picture_index import bundle
from restart import Job,compare,encoded,snapshot


def stream(n):
    raw=bytes((n<<20)+513)+(bundle("<",5)+b"!")*17+bytes(n<<20)
    return raw+bytes(-len(raw)%(4096*n))


def emit(n,i,source):
    raw=source.read_bytes() if source else stream(n)
    for off in range(i*4096,len(raw),4096*n):
        sys.stdout.buffer.write(raw[off:off+4096])


def exercise(exe,root,d,n,sector,rebound,mixed):
    name="repeat" if rebound else "original"
    spec=storage(d,n)
    if not spec:
        spec=dict(members=[dict(id="m",path=str(d/"node0"),device=True)],target="m")
    if mixed:
        from carve_thin import DRIVERS,LENGTH,record,picture
        args=[*DRIVERS,"--free-carves-only"]
        want=[record("later"),picture("unchanged"),picture("old")]
        length=LENGTH
        label="FC09j"
    else:
        args=["--driver","jpeg","--outer-only"]
        want=[bundle("<",5)]*17
        length=len(stream(n))
        label="FC09i"
    job=Job(exe,None,root/name,spec,args)
    def plan(*opts):
        if n==2:
            p=job.plan(*opts)
        else:
            target=[] if "--report-only" in opts else ["--output",job.out]
            p=cli(exe,"plan","--device",d/"node0","--work",job.work,*target,*args,*opts)
            (job.root/(p["id"]+".json")).write_text(json.dumps(p))
        assert p.get("placement")
        return p
    saved=root/"history"
    if rebound:
        p,selected,key,before=json.loads(saved.read_text())
        wd=root/"original"
        job.work=wd/"work"
        for old in (p,selected):
            cli(exe,"resume","--plan",wd/(old["id"]+".json"),"--approve",old["id"],fail=True)
        denied=plan("--from-index",key)
        job.call("run",denied,fail=True)
        assert not job.output(denied).exists()
        assert json.loads(json.dumps(snapshot(wd/"out")))==before
        trial=plan()
        job.call("run",trial)
        assert sorted(job.files(trial,job.report(trial)))==sorted(want)
        print(label,"rebound",sector,n,3,len(want),flush=True)
        return
    producer=plan("--report-only","--save-index")
    job.call("run",producer)
    old=job.report(producer)
    # Verify the sealed marker evidence offline, with no device queries.
    # Rewrite the ordinary document checksum after each synthetic change.
    history=job.work/("job-"+producer["id"])/"state.json"
    raw=history.read_bytes()
    for case in ("scope","position","job","unset"):
        env=json.loads(raw)
        b=env["body"]
        assert env["digest"]==digest(encoded(b)) and len(b["discovery_scope"])==64
        if case=="scope": b["discovery_scope"]="f"*64
        if case=="unset": del b["discovery_scope"]
        if case=="position": b["markers"]["groups"][0]["headers"][0]+=1
        if case=="job": b["report"]["summary"]["index_id"]=producer["id"]+"."+"3"*64
        env["digest"]=digest(encoded(b))
        changed=encoded(env)
        assert changed!=raw
        history.write_bytes(changed)
        cli(exe,"query","--work",job.work,"--job",producer["id"],fail=True)
        job.call("resume",producer,fail=True)
        assert history.read_bytes()==changed
        history.write_bytes(raw)
    assert job.report(producer)==old
    print(label,"device-seal",sector,n,4,flush=True)
    key=old["summary"]["index_id"]
    q=plan("--from-index",key)
    job.call("run",q)
    r=job.report(q)
    assert sorted(job.files(q,r))==sorted(want)
    assert r["summary"]["reused_discovery_bytes"]==length
    assert r["summary"]["reused_index"]==key
    job.call("resume",q)
    compare(job.report(q),r)
    saved.write_text(json.dumps([producer,q,key,snapshot(job.out)]))
    print(label,"device",sector,n,length,r["summary"]["reused_markers"],flush=True)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0
    mode,*args=sys.argv[1:]
    if mode in ("suite","mixed"):
        assert os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("DRE_PRIVATE_MOUNT")=="1"
        script=Path(__file__).resolve()
        for n in (1,2):
            for size in (512,4096):
                with TemporaryDirectory(dir="/dev/shm") as td:
                    config=Path(td)/"config"
                    config.write_text(json.dumps([n,mode=="mixed"]))
                    if mode=="mixed":
                        from carve_thin import fixture
                        views,_,_,_=fixture(config.parent)
                        image=config.parent/"source"
                        image.write_bytes(views["later"])
                        image.chmod(0o400)
                    subprocess.run(["sh",script.with_name("blockmount.sh"),script,Path(args[0]).resolve(),
                                    config,str(n),str(size),"rebind"],timeout=180,check=True)
    elif mode=="emit":
        config=Path(args[0])
        n,mixed=json.loads(config.read_text())
        emit(n,int(args[1]),config.parent/"source" if mixed else None)
    elif mode in ("exercise","rebound"):
        exe,config,lab,size=args
        d=Path(lab)
        assert d.parent==Path("/dev/shm") and d.name.startswith("dre-volume-")
        n,mixed=json.loads(Path(config).read_text())
        exercise(exe,Path(config).parent,d,n,size,mode=="rebound",mixed)
    else:
        raise SystemExit("private lab only")

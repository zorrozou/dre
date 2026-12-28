"""PF01e. Per-process file limits, never fill a real volume."""
import gzip
import json
import os
from pathlib import Path
import resource
import signal
import subprocess
import sys
from tempfile import TemporaryDirectory

from diagnose import diagnosis
from preview import Pair,GZIP,BODY,cli
from receiptcheck import review
from checkpointpages import path_of
from restart import snapshot

LARGE=gzip.compress(bytes(range(251))*1400,compresslevel=0,mtime=0)


def limited(j,p,size,op="run"):
    path=j.root/"limited.json"
    path.write_text(json.dumps(p))

    def cap():
        signal.signal(signal.SIGXFSZ,signal.SIG_IGN)
        resource.setrlimit(resource.RLIMIT_FSIZE,(size,size))
    r=subprocess.run([j.exe,op,"--plan",path,"--approve",p["id"]],
                     capture_output=True,preexec_fn=cap,timeout=35)
    assert r.returncode==1 and r.stderr==b"dre: file_size_limit\n",(r.returncode,r.stderr[:128],r.stdout[:128])
    s=json.loads(r.stdout)
    assert s["status"]=="interrupted" and s["stop_code"]=="file_size_limit"
    assert str(j.root) not in json.dumps(s) and s["job_id"]==p["id"]
    return s


def finished(j,p,raw,n,op):
    r=j.run(p,op)
    a=diagnosis(j,p)[0]
    assert a["finished"] and not a.get("stop_code") and not a.get("stop_phase")
    assert not r["summary"].get("stop_save_failed") and a["output_files"]==n+1
    assert review(j,p)["all_verified"]
    out=j.target/("job-"+p["id"])
    assert len(list(out.iterdir()))==n+1 and len(r["receipts"])==n+1
    for i,item in enumerate(r["receipts"]):
        assert (out/item["file"]).read_bytes()==(BODY if i<n else LARGE)
    saved=snapshot(out)
    assert j.run(p,"resume")["receipts"]==r["receipts"] and snapshot(out)==saved
    assert j.src.read_bytes()==raw


def test(exe,workers,size,stage):
    n=45
    raw=(BODY+bytes(13))*n+LARGE
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),raw)
        p=j.plan(*GZIP,"--jobs",workers)
        prior=limited(j,p,size)
        leaf=path_of(j,p)
        assert prior["stop_phase"]==("validate" if stage=="unrecorded" else stage),prior
        assert bool(prior.get("stop_save_failed"))==(stage in ("scan","unrecorded"))
        if stage=="scan":
            assert not leaf.exists() and not list(j.target.iterdir())
            finished(j,p,raw,n,"run")
            print("PF01e before first checkpoint",flush=True)
            return
        assert leaf.exists()
        checkpoint=leaf.stat().st_size
        d=diagnosis(j,p)[0]
        ref=j.ref(p)
        assert not d["finished"]
        if stage=="unrecorded":
            assert "stop_code" not in d and d["phase"]=="scan"
            assert d["output_files"]==0 and not list(j.target.iterdir())
        else:
            assert d["stop_code"]=="file_size_limit" and d["next"]=="check_file_size_limit"
            assert prior==cli(exe,"query",*ref,"--summary")
            assert d["output_files"]==prior["delivered"]
        preserved={}
        if stage=="export":
            known=45 if workers==1 else 44
            assert d["output_files"]==known and d["pending_files"]==n+1-known
            out=j.target/("job-"+p["id"])
            for item in cli(exe,"query",*ref)["receipts"]:
                f=out/item["file"]
                assert f.read_bytes()==BODY
                preserved[f]=f.stat().st_ino
            again=limited(j,p,size,"resume")
            assert again["delivered"]==known and again["stop_phase"]=="export"
            assert diagnosis(j,p)[0]["output_files"]==known
        else:
            assert d["output_files"]==0 and not list(j.target.iterdir())
        finished(j,p,raw,n,"resume")
        assert all(f.stat().st_ino==ino for f,ino in preserved.items())
        print("PF01e",stage,workers,"retained",len(preserved),"delivered",n+1,flush=True)
        return checkpoint


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or sys.platform!="linux" or os.geteuid()==0:
        raise SystemExit("Use the test lab")
    exe=Path(sys.argv[1]).resolve()
    test(exe,1,1,"scan")
    length=test(exe,1,5000,"validate")
    # Fit the earlier scan state, not the same record plus stop details.
    test(exe,1,length-12,"unrecorded")
    test(exe,1,131072,"export")
    test(exe,4,131072,"export")

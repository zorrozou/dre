"""PF01f. Real kernel limits on a disposable, bounded, private tmpfs."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from storagestop import BODY, GZIP, LARGE, Pair, cli, diagnosis, finished, path_of

MIB=1<<20
MODES=("bytes","files","quota","nodes")


def pressure(volume,mode,leave):
    fs=os.statvfs(volume)
    assert volume.is_mount() and volume.stat().st_uid==os.geteuid()
    assert fs.f_frsize==4096 and fs.f_blocks*fs.f_frsize==8*MIB and fs.f_files==128
    p=volume/"reserve"
    if mode in ("bytes","quota"):
        # Never occupy more than this isolated mount's explicit budget.
        cap=8*MIB if mode=="bytes" else 4*MIB
        with p.open("xb") as stream:
            n=cap-leave*fs.f_frsize
            assert 0<n<=8*MIB
            assert stream.write(bytes(n))==n
        return [p]
    cap=fs.f_favail if mode=="files" else 64-len(list(volume.iterdir()))
    files=[]
    for i in range(cap-leave):
        f=volume/f"reserve-{i}"
        f.touch(exist_ok=False)
        files.append(f)
    return files


def limited(j,p,mode,op):
    path=j.root/"request.json"
    path.write_text(json.dumps(p))
    run=subprocess.run([j.exe,op,"--plan",path,"--approve",p["id"]],
                       capture_output=True,timeout=90)
    code="storage_full" if mode in ("bytes","files") else "storage_quota"
    assert run.returncode==1 and run.stderr==("dre: "+code+"\n").encode(),(mode,op,run.returncode,run.stderr[:128])
    s=json.loads(run.stdout)
    assert s["job_id"]==p["id"] and s["status"]=="interrupted" and s["stop_code"]==code
    assert str(j.root) not in run.stdout.decode()
    return s


def check_start(j,p,previous,mode,leave):
    # An unapproved request or an unbound resume must not assert fresh progress.
    path=j.root/"initial.json"
    path.write_text(json.dumps(p))
    def invoke(exe,op,approval):
        return subprocess.run([exe,op,"--plan",path,"--approve",approval],
                              capture_output=True,timeout=45)
    r=invoke(j.exe,"run","0"*64)
    assert r.returncode!=0 and not r.stdout and not list(j.work.iterdir())
    if previous:
        before=invoke(previous,"run",p["id"])
        code="storage_full" if mode=="files" else "storage_quota"
        assert before.returncode==1 and not before.stdout and before.stderr==("dre: "+code+"\n").encode()
        assert not path_of(j,p).exists() and not list(j.target.iterdir())
        print("PF01f prior",mode,leave,"no_summary",flush=True)
    r=invoke(j.exe,"resume",p["id"])
    assert r.returncode!=0 and not r.stdout and not path_of(j,p).exists()


def case(exe,mount,mode,jobs,work,leave=0,previous=None):
    n=45
    raw=(BODY+bytes(13))*n+LARGE
    assert not list(mount.iterdir())
    with TemporaryDirectory() as t, TemporaryDirectory(dir=mount) as private:
        j=Pair(exe,Path(t),raw)
        if work:
            j.work=Path(private)
        else:
            j.target=Path(private)
        assert j.src.stat().st_dev!=mount.stat().st_dev
        p=j.plan(*GZIP,"--jobs",jobs)
        files=pressure(mount,mode,leave if work else (50 if mode in ("bytes","quota") else 23))
        count=mode in ("files","nodes")
        if work and count and leave==4:
            finished(j,p,raw,n,"run")
            assert os.statvfs(mount).f_bavail>0
            for f in files:
                f.unlink()
            print("PF01f",mode,"exact",leave,n+1,flush=True)
            return
        if work and count and leave<2:
            check_start(j,p,previous,mode,leave)
        s=limited(j,p,mode,"run")
        preserved={}
        if work:
            phase=("workspace" if leave<2 else "scan") if count else ("scan" if leave<2 else "validate")
            exists=(leave==3 if count else leave>=1)
            durable=not count and leave==2
            assert s["stop_phase"]==phase and bool(s.get("stop_save_failed"))!=durable,(mode,leave,s)
            assert s["unscanned"]==(0 if durable else len(raw)) and not s["delivered"]
            if phase=="workspace":
                assert not s["read_bytes"] and len(list(j.work.rglob("*")))==leave
            assert path_of(j,p).exists()==exists and not list(j.target.iterdir())
            if exists:
                d=diagnosis(j,p)[0]
                assert d["phase"]=="scan" and not d["finished"] and not d["output_files"]
                assert d.get("stop_code")==(s["stop_code"] if durable else None)
                assert not cli(j.exe,"query",*j.ref(p),"--summary").get("stop_save_failed")
            elif phase=="workspace":
                retry=limited(j,p,mode,"run")
                assert retry==s and not path_of(j,p).exists()
        else:
            assert not s.get("stop_save_failed") and s["stop_phase"]=="export"
            d=diagnosis(j,p)[0]
            assert d["next"]==("check_storage_space" if mode in ("bytes","files") else "check_storage_quota")
            assert d["stop_code"]==s["stop_code"] and not d["finished"]
            r=cli(j.exe,"query",*j.ref(p))
            assert r["summary"]==s
            out=j.target/("job-"+p["id"])
            for rec in r["receipts"]:
                f=out/rec["file"]
                assert f.read_bytes()==BODY
                preserved[f]=f.stat().st_ino
            assert 0<len(preserved)<n+1 and d["output_files"]==len(preserved)
            retry=limited(j,p,mode,"resume")
            assert retry["delivered"]==len(preserved)
        for f in files:
            f.unlink()
        finished(j,p,raw,n,"resume" if path_of(j,p).exists() else "run")
        assert all(f.stat().st_ino==v for f,v in preserved.items())
        print("PF01f",mode,"work" if work else "out",leave if work else jobs,s["stop_phase"],len(preserved),n+1,flush=True)


def main(exe,previous):
    script=Path(__file__).with_name("limited-volume.sh")
    ns=os.readlink("/proc/self/ns/mnt")
    for mode in MODES:
        with TemporaryDirectory() as temp:
            subprocess.run(["sudo","-n","unshare","--mount","--propagation","private",
                            "/bin/bash","-s","--",ns,mode,Path(__file__).resolve(),exe,temp,previous or "-"],
                           input=script.read_bytes(),check=True,timeout=300)
        assert os.readlink("/proc/self/ns/mnt")==ns


if __name__=="__main__":
    if (not __debug__ or sys.platform!="linux" or os.geteuid()==0 or
            os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1"):
        raise SystemExit("Use the isolated test lab")
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    parser.add_argument("--inside",nargs=2)
    args=parser.parse_args()
    exe=args.exe.resolve(strict=True)
    previous=args.previous and args.previous.resolve(strict=True)
    if not args.inside:
        main(exe,previous)
    else:
        volume,mode=Path(args.inside[0]),args.inside[1]
        assert mode in MODES and volume.parent==Path("/dev/shm") and volume.name.startswith("dre-limits.")
        assert subprocess.check_output(["findmnt","-n","-o","SOURCE","--target",volume]).strip()==b"dre-limits"
        for jobs in (1,4):
            case(exe,volume,mode,jobs,False)
        for leave in range(5 if mode in ("files","nodes") else 3):
            case(exe,volume,mode,1,True,leave,previous)

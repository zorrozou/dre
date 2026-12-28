"""OS01i. A saved catalog may outlive the destination, never its input identity."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from ext4 import kernel_image
from restart import encoded,seal,snapshot

PAD=(1<<20)+513


def emit(cfg,index):
    assert index=="0"
    raw=Path(cfg["image"]).read_bytes()
    assert digest(raw)==cfg["sha"]
    sys.stdout.buffer.write(bytes(PAD)+raw+bytes((1<<20)+(-(PAD+len(raw))%4096)))


def context(exe,cfg,d):
    driver=cfg["driver"]
    home=Path(cfg["root"])/"case"
    home.mkdir(exist_ok=True)
    work=home/"work"
    work.mkdir(exist_ok=True)
    args=("--driver",driver,"--include-live")
    device=d/"node0"
    if driver=="ext4":
        use=("--device",device,"--read",f'{PAD}:{cfg["size"]}')
    else:
        path=home/"storage.json"
        spec=dict(members=[dict(id="base",device=True,path=str(device),read=dict(offset=PAD,length=cfg["size"]))],target="base")
        if path.exists():assert json.loads(path.read_bytes())==spec
        else:path.write_text(json.dumps(spec))
        use=("--storage",path)
    def plan(*more,out=None):
        dest=("--output",out) if out else ()
        p=cli(exe,"plan",*use,"--work",work,*dest,*args,*more)
        (home/(p["id"]+".json")).write_text(json.dumps(p))
        return p
    def run(p,op="run",fail=False):
        cli(exe,op,"--plan",home/(p["id"]+".json"),"--approve",p["id"],fail=fail)
        if not fail:return cli(exe,"query","--work",work,"--job",p["id"])
    return home,plan,run


def exercise(exe,cfg,d,sector):
    os.environ["DRE_REMOTE_LAB"]="1"
    home,plan,run=context(exe,cfg,d)
    first=Path(cfg["destination"])/"first"
    first.mkdir()
    assert first.stat().st_dev!=home.stat().st_dev
    dest=home/"handoff"
    dest.mkdir()
    p=plan("--save-index",out=first)
    r=run(p)
    idx=r["summary"]["index_id"]
    assert len(r["receipts"])==4 and r["summary"]["written"]==131090
    folder=first/("job-"+p["id"])
    known=[(folder/a["file"]).read_bytes() for a in r["receipts"]]
    assert sorted(known)==sorted([b"live",b"abc",b"",b"DRE-kernel-data\n"*8192+b"EndOfRecord"])
    # Keep one exact old producer copy. Independently serialize the
    # v1 index as well as the v2 token. Only v2 can cross output devices.
    state=home/"work"/("job-"+p["id"])/"state.json"
    saved=state.read_bytes()
    wrapper=json.loads(saved)
    st=wrapper["body"]
    assert digest(encoded(st))==wrapper["digest"]
    legacy=seal(st)
    def replace(token):
        st["report"]["summary"]["index_id"]=token
        wrapper["digest"]=digest(encoded(st))
        state.write_bytes(encoded(wrapper))
    replace(legacy)
    assert run(p,"resume")["summary"]["index_id"]==legacy
    local=first.with_name("local")
    local.mkdir()
    same=plan("--from-index",legacy,out=local)
    assert same["placement"]==p["placement"]
    assert run(same)["receipts"]==r["receipts"]
    stale=plan("--from-index",legacy,out=dest)
    run(stale,fail=True)
    assert not list(dest.iterdir())
    state.write_bytes(saved)
    # A fresh grant may omit the old target altogether. Renaming it
    # also verifies that the producer's output is never reopened.
    moved=first.with_name("old")
    first.rename(moved)
    initial=snapshot(moved)
    q=plan("--from-index",idx,out=dest)
    assert len(q["placement"])==64 and q["placement"]!=p["placement"]
    formula=b"dre/block-index/2\0"+legacy.encode()+b"\0"+q["placement"].encode()
    assert idx==p["id"]+"."+digest(formula)
    wrong=p["id"]+"."+digest(formula[:-64]+p["placement"].encode())
    replace(wrong)
    cross=plan("--from-index",wrong,out=dest)
    run(cross,fail=True)
    assert not list(dest.iterdir())
    state.write_bytes(saved)
    got=run(q)
    assert got["summary"]["reused_index"]==idx and got["receipts"]==r["receipts"]
    folder=dest/("job-"+q["id"])
    assert [(folder/a["file"]).read_bytes() for a in got["receipts"]]==known
    stable=snapshot(folder)
    assert run(q,"resume")["receipts"]==r["receipts"] and snapshot(folder)==stable
    prev=plan("--report-only","--from-index",idx)
    report=run(prev)
    assert not report.get("receipts") and report["summary"]["reused_index"]==idx
    assert report["summary"]["preview"]["files"]==4 and report["summary"]["preview"]["bytes"]==131090
    options=("--directory","project","--portable-names","--jobs",3)
    select=plan("--from-index",idx,*options,out=dest)
    limited=run(select)
    item,=limited["receipts"]
    assert item["file"].startswith("DRE-") and (dest/("job-"+select["id"])/item["file"]).read_bytes()==b"live"
    listing=plan("--list-only","--save-index")
    listed=run(listing)["summary"]["index_id"]
    indexed=plan("--from-index",listed,*options,out=local)
    assert run(indexed)["receipts"]==[item]
    assert snapshot(moved)==initial and not first.exists() and state.read_bytes()==saved
    # Terminate at each side of the hand-off. All four invocations
    # operate on the same approved device and work roots.
    def stop(request,stage):
        env=dict(os.environ,DRE_VIEW_CHILD="1",DRE_VIEW_PLAN=json.dumps(request),
                 DRE_VIEW_APPROVE=request["id"],DRE_VIEW_STAGE=stage,DRE_VIEW_SECOND="0")
        proc=subprocess.run([cfg["worker"],"-test.run=^TestStopAtViewTransition$"],
                            env=env,capture_output=True,timeout=60)
        assert proc.returncode==73,(stage,proc.returncode,proc.stdout[-340:],proc.stderr[-240:])
        r=cli(exe,"query","--work",home/"work","--job",request["id"])
        assert not r["summary"].get("index_id")
    p2=plan("--save-index","--jobs",2,out=local)
    stop(p2,"index-ready")
    saved2=run(p2,"resume")
    assert saved2["receipts"]==r["receipts"]
    next_id=saved2["summary"]["index_id"]
    assert run(p2,"resume")["summary"]["index_id"]==next_id
    q2=plan("--from-index",next_id,"--jobs",2,out=dest)
    stop(q2,"index-loaded")
    assert not (dest/("job-"+q2["id"])).exists()
    again=run(q2,"resume")
    assert again["receipts"]==r["receipts"] and again["summary"]["reused_index"]==next_id
    assert snapshot(folder)==stable and snapshot(moved)==initial and not first.exists()
    print("OS01i exits",cfg["driver"],sector,2,3,flush=True)
    (home/"old.json").write_text(json.dumps(dict(token=idx,listed=listed,placement=q["placement"])))
    print("OS01i moved",cfg["driver"],sector,len(known),sum(map(len,known)),len(stable),flush=True)


def rebound(exe,cfg,d,sector):
    home,plan,run=context(exe,cfg,d)
    stale=json.loads((home/"old.json").read_text())
    dest=home/"reconnected"
    dest.mkdir()
    original=home/"handoff"
    before=snapshot(original)
    for key in ("token","listed"):
        p=plan("--from-index",stale[key],out=dest)
        assert p["placement"]!=stale["placement"]
        run(p,fail=True)
        assert not list(dest.iterdir())
    fresh=plan("--save-index",out=dest)
    result=run(fresh)
    assert result["summary"]["index_id"]!=stale["token"]
    assert result["summary"]["written"]==131090 and len(result["receipts"])==4
    assert snapshot(original)==before
    print("OS01i rebound",cfg["driver"],sector,2,"denied, fresh delivered",flush=True)


def suite(exe):
    script=Path(__file__).resolve()
    for driver in ("ext4","ntfs"):
        raw=kernel_image(driver)
        for size in (512,4096):
            with TemporaryDirectory(dir="/dev/shm") as tmp, TemporaryDirectory(dir="/tmp") as dest:
                root=Path(tmp)
                image=root/"source"
                image.write_bytes(raw)
                path=root/"config"
                path.write_text(json.dumps(dict(root=tmp,worker=str(Path(os.environ["DRE_RESTART_TEST"]).resolve()),destination=dest,driver=driver,image=str(image),size=len(raw),sha=digest(raw))))
                subprocess.run(["sh",script.with_name("blockmount.sh"),script,Path(exe).resolve(),path,
                                "1",str(size),"rebind"],timeout=240,check=True)
                assert image.read_bytes()==raw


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

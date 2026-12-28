"""OS01h. Re-run layered reference jobs using only temporary block sources."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from restart import Job

# Keep the synthetic PV/MD payload inside a neutral temporary container.
PAD=(1<<20)+513


def results(r):
    # Job and view identities depend on the approved paths. Compare the
    # storage evidence and the actual per-file decisions across those views.
    out={k:r.get(k) for k in ("assemblies","lvm_assemblies","attachments","coverage")}
    out["summary"]={k:r["summary"].get(k) for k in
                    ("status","delivered","written","withheld","candidates","gaps","unscanned")}
    fields=("driver","file","disposition","grade","readable","storage_version",
            "region","provenance","content")
    out["files"]=[{k:x.get(k) for k in fields} for x in (r.get("candidates") or [])]
    out["receipts"]=[(x["logical"],x["sha256"]) for x in (r.get("receipts") or [])]
    return out


def attachment_versions(report,plan):
    views={v["id"]:v["version"] for v in plan["views"]}
    for a in report["attachments"]:
        assert a["version"]==views[a["view"]],(a,views)


def verify(exe,label,spec,opts,report,plan=None):
    if report.get("attachments"):
        attachment_versions(report,plan)
    if os.getuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise RuntimeError("private non-root lab required")
    script=Path(__file__).resolve()
    with TemporaryDirectory() as tmp:
        control=Path(tmp)/"expected"
        nodes=spec["members"]
        assert 1<=len(nodes)<=2 and all("path" in m for m in nodes)
        for m in nodes:
            p=Path(m["path"])
            assert p.is_absolute() and not p.is_symlink() and p.is_file()
            assert 0<p.stat().st_size<=509<<20 and p.stat().st_size%4096==0,(label,p.stat().st_size)
        control.write_text(json.dumps(dict(label=label,spec=spec,opts=opts,expected=results(report))))
        for size in (512,4096):
            subprocess.run(["sh",script.with_name("blockmount.sh"),script,Path(exe).resolve(),control,
                            str(len(nodes)),str(size)],timeout=240,check=True)


def emit(cfg,i):
    member=cfg["spec"]["members"][int(i)]
    path=Path(member["path"])
    with path.open("rb") as f:
        out=sys.stdout.buffer
        out.write(bytes(PAD))
        shutil.copyfileobj(f,out,1<<20)
        out.write(bytes((1<<20)+(-(PAD+path.stat().st_size)%4096)))


def unpad(obj,known):
    if isinstance(obj,list):
        return [unpad(x,known) for x in obj]
    if isinstance(obj,dict):
        row={k:unpad(v,known) for k,v in obj.items()}
        if row.get("source_id") in known and "physical" in row:
            # Only a physical reference to a leaf includes the container.
            # Do not move LV, file, snapshot or virtual stripe coordinates.
            pos=row["physical"]-PAD
            assert 0<=pos<known[row["source_id"]],(row["source_id"],row)
            row["physical"]=pos
        return row
    return obj


def exercise(exe,cfg,d,size):
    assert d.parent==Path("/dev/shm") and d.name.startswith("dre-volume-")
    label=cfg["label"]
    spec=cfg["spec"]
    lengths={m["id"]:Path(m["path"]).stat().st_size for m in spec["members"]}
    for i,m in enumerate(spec["members"]):
        path=Path(m["path"])
        node=d/f"node{i}"
        win=m.setdefault("read",{})
        at=win.get("offset",0)
        length=win.get("length",0) or path.stat().st_size-at
        win.update(offset=PAD+at,length=length)
        for gap in m.get("gaps",[]):
            gap["offset"]+=PAD
        m.update(device=True,path=str(node))
    with TemporaryDirectory(dir="/dev/shm") as tmp:
        job=Job(exe,None,Path(tmp)/"case",spec,cfg["opts"])
        p=job.plan()
        assert len(p["placement"])==64 and "+linux-block/1" in p["algorithm"]
        assert len(p["origins"])==len(spec["members"])
        assert all(o["block"]["read_only"] and o["block"]["logical"]==int(size) for o in p["origins"])
        job.call("run",p)
        r=job.report(p)
        observed=results(r)
        for k,want in cfg["expected"].items():
            got=unpad(observed[k],lengths)
            if k=="attachments" and want:
                attachment_versions(r,p)
                for a,b in zip(got,want,strict=True):
                    assert a.pop("version")!=b.pop("version")
            if k=="receipts":
                got=[list(entry) for entry in got]
            if got!=want:
                x,y=[json.dumps(v,sort_keys=True) for v in (got,want)]
                at=next((i for i,(a,b) in enumerate(zip(x,y)) if a!=b),min(len(x),len(y)))
                raise AssertionError((label,k,at,x[max(0,at-28):at+85],y[max(0,at-28):at+85]))
        bodies=job.files(p,r)
        assert [digest(x) for x in bodies]==[x[1] for x in cfg["expected"]["receipts"]]
        job.call("resume",p)
        after=job.report(p)
        assert results(after)==observed and after["receipts"]==r["receipts"]
        if bodies:
            seal=cli(exe,"query","--work",job.work,"--job",p["id"],"--stats")["snapshot"]
            verified=cli(exe,"verify","--plan",job.root/(p["id"]+".json"),"--approve",p["id"],"--snapshot",seal)
            assert verified["all_verified"] and verified["matched_bytes"]==sum(map(len,bodies))
        else:
            assert not job.output(p).exists()
        print("OS01h stack",size,label,len(spec["members"]),len(bodies),sum(map(len,bodies)),flush=True)


if __name__=="__main__":
    if not __debug__ or os.getuid()==0:
        raise SystemExit("unprivileged lab only")
    mode,*args=sys.argv[1:]
    if mode=="emit":
        emit(json.loads(Path(args[0]).read_text()),args[1])
    elif mode=="exercise":
        exe,config,path,size=args
        exercise(exe,json.loads(Path(config).read_text()),Path(path),size)
    else:
        raise SystemExit("requires temporary mapped fixture")

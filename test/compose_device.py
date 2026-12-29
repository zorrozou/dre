"""MP01e. Two padded, disposable read-only MD members. No host array."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,record
from blockstack import PAD,emit
from compose_direct import unchanged
from compose_md import inspect
from member_disks import payload
from md import DEVICE,UUID
from restart import Job,snapshot


def exercise(exe,root,d,sector,rebound):
    members=[dict(id=f"disk{i}",path=str(d/f"node{i}"),device=True,
                  read=dict(offset=PAD,length=DEVICE)) for i in range(2)]
    storage=dict(members=members)
    history=root/"history"
    if rebound:
        old,p,plan=json.loads(history.read_text())
        path=root/"first"
        original=snapshot(path/"out")
        for file,key in ((path/(p["id"]+".json"),p["id"]),(root/"plan.json",old["id"])):
            cli(exe,"resume","--plan",file,"--approve",key,fail=True)
        assert snapshot(path/"out")==original and len(original)==1
        # A new device session requires a fresh inspection and grant.
        root=root/"again"
        root.mkdir()
    path,info,r=inspect(exe,root,storage,"--inspect-md")
    assert r["summary"]["status"]=="completed"
    assert len(info["origins"])==2 and info.get("placement")
    listing=cli(exe,"compose","--plan",path,"--list")
    assert listing["total"]==1
    chosen=cli(exe,"compose","--plan",path,"--array",UUID.hex())
    unchanged(info,chosen,members)
    job=Job(exe,None,root/"first",chosen,["--driver","lucene"])
    fresh=job.plan()
    assert len(fresh["origins"])==2
    assert all(o["block"]["read_only"] and o["block"]["logical"]==sector for o in fresh["origins"])
    if rebound:
        assert info["id"]!=old["id"] and fresh["id"]!=p["id"] and chosen==plan
    job.call("run",fresh)
    for _ in range(2):
        assert job.files(fresh,job.report(fresh))==[record()]
        job.call("resume",fresh)
    if not rebound:
        history.write_text(json.dumps([info,fresh,chosen]))
    print("MP01e devices",sector,int(rebound),2,len(record()),flush=True)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0
    mode,*args=sys.argv[1:]
    if mode=="suite":
        assert os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("DRE_PRIVATE_MOUNT")=="1"
        script=Path(__file__).resolve()
        for sector in (512,4096):
            with TemporaryDirectory(dir="/dev/shm") as td:
                root=Path(td)
                paths=[]
                for i in range(2):
                    path=root/f"member{i}"
                    path.write_bytes(payload(1-i))
                    paths.append(dict(path=str(path)))
                cfg=root/"inputs"
                cfg.write_text(json.dumps(dict(spec=dict(members=paths))))
                subprocess.run(["sh",script.with_name("blockmount.sh"),script,Path(args[0]).resolve(),
                                cfg,"2",str(sector),"rebind"],timeout=180,check=True)
    elif mode=="emit":
        emit(json.loads(Path(args[0]).read_text()),args[1])
    elif mode in ("exercise","rebound"):
        exe,cfg,lab,size=args
        d=Path(lab)
        assert d.parent==Path("/dev/shm") and d.name.startswith("dre-volume-")
        exercise(exe,Path(cfg).parent,d,int(size),mode=="rebound")
    else:
        raise SystemExit("private lab only")

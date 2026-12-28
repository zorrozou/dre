"""OS01f. Compare all FS05 originals with delivery from kernel block nodes."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from restart import Job

PREFIX=513


def emit(spec,index):
    member=json.loads(Path(spec).read_text())["storage"]["members"][int(index)]
    path=Path(member["path"])
    assert not path.is_symlink() and path.is_file() and path.stat().st_size==member["read"]["length"]
    dst=sys.stdout.buffer
    dst.write(b"x"*PREFIX)
    with path.open("rb") as src:
        shutil.copyfileobj(src,dst,1<<20)
    dst.write(b"y"*(-(PREFIX+member["read"]["length"])%4096))


def inventory(r,prefix=0,volume=None):
    # Candidate IDs can be scoped to a view. Compare by object identity,
    # content states and independent delivery digests instead. Physical
    # offsets of direct reads must differ by exactly our added prefix.
    delivered={x["candidate_id"]:x["sha256"] for x in r["receipts"]}
    rows=[]
    for item in r["candidates"]:
        f=item["file"]
        links=sorted([[x.get("path",""),x.get("visibility",""),bool(x.get("proven"))]
                      for x in f.get("links",[])])
        spans=[]
        for x in item["content"] or []:
            region=[x["offset"],x["length"],x["state"]]
            if x["state"]=="data":
                region.extend([x["source_id"],x["physical"]-prefix])
            spans.append(region)
        key=f["key"].copy()
        if volume is not None:
            assert key["volume"]==volume,(key["volume"],volume)
            key["volume"]="checked view-specific JFFS2 identity"
        rows.append(dict(key=key,status=f["status"],links=links,region=item["region"],
                         readable=item["readable"],grade=item["grade"],provenance=item["provenance"],
                         decision=item["disposition"],sha=delivered.get(item["id"]),spans=spans))
    return sorted(rows,key=lambda x:json.dumps(x,sort_keys=True))


def compare(r,expected,cfg,p):
    driver=cfg["driver"]
    volume=None
    if driver=="jffs2":
        view=p["view"]
        stamp=f'{view["id"]}/{view["version"]}/{cfg["jffs2"]}'
        volume="jffs2-"+digest(stamp.encode())
        assert volume!=cfg["baseline"]
    current=inventory(r,PREFIX,volume)
    assert len(current)==len(expected),(driver,len(current),len(expected))
    for a,b in zip(current,expected,strict=True):
        for field in a:
            assert a[field]==b[field],(driver,field,str(a[field])[:150],str(b[field])[:150])


def exercise(exe,spec,lab,block):
    from fsquality import full
    d=Path(lab)
    assert d.parent==Path("/dev/shm") and d.name.startswith("dre-volume-")
    cfg=json.loads(Path(spec).read_text())
    driver=cfg["driver"]
    storage=cfg["storage"]
    originals={(path,stream):s for path,stream,s in cfg["originals"]}
    checks=[]
    for i,m in enumerate(storage["members"]):
        m.update(device=True,path=str(d/("node"+str(i))))
        checks.extend(("--member-sha256",m["id"]+"="+cfg["digests"][m["id"]]))
    with TemporaryDirectory(dir="/dev/shm") as tmp:
        job=Job(exe,None,Path(tmp)/"trial",storage,("--driver",driver,"--include-live"))
        p=job.plan(*checks,"--jobs",4)
        assert len(p["placement"])==64
        assert len(p["origins"])==len(storage["members"])
        assert all(o["block"]["logical"]==int(block) and o["block"]["read_only"] for o in p["origins"])
        job.call("run",p)
        r=job.report(p)
        assert {x["id"]:x["sha256"] for x in r["verified_members"]}==cfg["digests"]
        compare(r,cfg["inventory"],cfg,p)
        n,k,bodies=full(job,p,r,driver,originals)
        files={f.name:f.stat().st_ino for f in job.output(p).iterdir()}
        job.call("resume",p)
        assert job.report(p)["receipts"]==r["receipts"]
        assert files=={f.name:f.stat().st_ino for f in job.output(p).iterdir()}
        snap=cli(exe,"query","--work",job.work,"--job",p["id"],"--stats")["snapshot"]
        check=cli(exe,"verify","--plan",job.root/(p["id"]+".json"),"--approve",p["id"],"--snapshot",snap)
        assert check["all_verified"] and check["matched"]==k and check["matched_bytes"]==sum(map(len,bodies))
        print("OS01f device",block,driver,n,k,sum(map(len,bodies)),len(storage["members"]),len(r["candidates"]),flush=True)


def check_driver(exe,root,driver,originals,report,plan,blocks=(512,4096)):
    from fsquality import sources
    if driver=="jffs2":
        # This fixture starts with exactly one 12-byte clean marker. The
        # first dirent's header and the granted view jointly name the volume.
        raw=(root/driver/"data.data").read_bytes()
        assert raw[2:4]==bytes.fromhex("0320") and raw[14:16]==bytes.fromhex("01e0")
        view=plan["view"]
        stamp=f'{view["id"]}/{view["version"]}/{len(raw)}/{raw[12:24].hex()}'
        baseline="jffs2-"+digest(stamp.encode())
        keys={x["file"]["key"]["volume"] for x in report["candidates"]}
        assert keys=={baseline},(keys,baseline,view)
    else:
        baseline=None
    script=Path(__file__).resolve()
    with TemporaryDirectory() as scope:
        spec=Path(scope)/"device.json"
        storage=sources(root/driver)
        refs=[]
        for name,val in originals.items():
            path,stream=name if isinstance(name,tuple) else (name,"")
            refs.append((path,stream,val if isinstance(val,str) else digest(val)))
        hashes={}
        for m in storage["members"]:
            path=Path(m["path"])
            m["read"]=dict(offset=PREFIX,length=path.stat().st_size)
            hashes[m["id"]]=digest(path.read_bytes())
        spec.write_text(json.dumps(dict(driver=driver,storage=storage,originals=refs,
                                       digests=hashes,inventory=inventory(report,volume=baseline),
                                       baseline=baseline,jffs2=(str(len(raw))+"/"+raw[12:24].hex()) if baseline else None)))
        for size in blocks:
            subprocess.run(["sh",script.with_name("blockmount.sh"),script,Path(exe).resolve(),
                            spec,str(len(storage["members"])),str(size)],check=True,timeout=180)
        assert {m["id"]:digest(Path(m["path"]).read_bytes()) for m in storage["members"]}==hashes


def run(exe,root,known):
    from fsquality import sources
    for driver in sorted(known):
        job=Job(exe,None,root/("check-"+driver),sources(root/driver),("--driver",driver,"--include-live"))
        p=job.plan()
        job.call("run",p)
        check_driver(exe,root,driver,known[driver],job.report(p),p)


if __name__=="__main__":
    if not __debug__ or os.getuid()==0:
        raise SystemExit("unprivileged lab account with assertions required")
    mode,*args=sys.argv[1:]
    if mode=="emit":
        emit(*args)
    elif mode=="exercise":
        exercise(*args)
    elif mode=="suite" and os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("DRE_PRIVATE_MOUNT")=="1":
        from driverfixtures import fixtures
        with TemporaryDirectory() as tmp:
            root=Path(tmp).resolve()
            known=fixtures(root)
            if len(args)>1:
                known={d:known[d] for d in args[1:]}
            run(args[0],root,known)
    else:
        raise SystemExit("unsupported mode")

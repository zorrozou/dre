"""MP01e. Compose direct physical member views from completed inspections."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest,record
from compose_md import inspect,geometries,snapshots
from compose_lvm import select
from md import UUID,START
from mdread import rejected
from member_disks import grant,payload
from restart import Job,compare,encoded,snapshot
from storage import storage_job
from storage_choices import verify


def unchanged(policy,proposed,grants):
    inputs=policy["request"]["storage"]["members"]
    selected=sorted(proposed["members"],key=lambda m:m["id"])
    assert len(selected)==len(grants)
    for m,g in zip(selected,grants,strict=True):
        assert m in inputs and all(m[k]==v for k,v in g.items()),(m,g)
        assert m.get("gaps",[])==g.get("gaps",[])


def integrity(exe,root,plan,p):
    from assembly_records import edits
    job=root/"work"/("job-"+p["id"])
    path=job/"state.json"
    saved=path.read_bytes()
    args=["compose","--plan",plan]
    choose=["--array",UUID.hex()]
    more=lambda v:v+1
    row=["inputs",0]
    probe=row+["probes",1]
    hdr=probe+["record"]
    arr=["arrays",0]
    changes=edits(lambda r:r["md"],[
        (["inputs"],lambda x:x[::-1]),(row+["id"],lambda x:"unknown"),
        (row+["size"],more),(row+["status"],lambda x:"unavailable"),
        (probe+["length"],more),(probe+["offset"],more),
        (hdr+["count"],more),(hdr+["events"],more),(hdr+["slot"],more),
        (arr+["members"],lambda x:x[::-1]),(arr+["component"],more),
        (arr+["clean"],lambda x:False),(arr+["events"],more),
        (["status"],lambda x:"partial")])
    changes+=edits(lambda r:r["summary"],[
        (["status"],lambda x:"partial"),(["written"],more),
        (["candidates"],more),(["delivered"],more),(["scanned"],more)])
    for i,modify in enumerate([*changes,None]):
        wrapper=json.loads(saved)
        body=wrapper["body"]
        report=body["report"]
        assert digest(encoded(report["md"]))==body["source_digest"]
        if modify:
            modify(report)
            body["source_digest"]=digest(encoded(report["md"]))
        else:
            body["source_digest"]="0"*64
        wrapper["digest"]=digest(encoded(body))
        data=encoded(wrapper)
        assert data!=saved
        path.write_bytes(data)
        for option in (choose,["--list"]):
            cli(exe,*args,*option,fail=True)
        assert path.read_bytes()==data and not list((root/"out").iterdir())
    path.write_bytes(saved)
    assert cli(exe,*args,*choose)["views"]
    print("MP01e records",len(changes)+1,2,flush=True)


def restart(exe,worker,root):
    members=[grant(root,i,payload(i)) for i in range(2)]
    spec=dict(members=members)
    for stage in ("created","done"):
        check=Job(exe,worker,root/stage,spec,["--inspect-md"])
        p=check.plan()
        check.stop(p,stage)
        cmd=["compose","--plan",check.root/(p["id"]+".json")]
        for flags in (["--list"],["--array",UUID.hex()]):
            cli(exe,*cmd,*flags,fail=stage=="created")
        check.call("resume",p)
        ready=cli(exe,*cmd,"--array",UUID.hex())
        unchanged(p,ready,members)
        assert not list(check.out.iterdir())
    for stage in ("created","writing","intent","published","receipt","done"):
        job=Job(exe,worker,root/("bytes-"+stage),ready,["--driver","lucene"])
        p=job.plan()
        job.stop(p,stage)
        job.call("resume",p)
        assert job.files(p,job.report(p))==[record()]
        first=job.preserve(p)
        job.call("resume",p)
        assert job.files(p,job.report(p))==[record()]
        again=job.preserve(p)
        compare(first[0],again[0])
        assert first[2]==again[2],stage
        # Reopening the devices consumes read budget. No other field may change.
        before=first[0]["summary"].pop("read_bytes")
        after=again[0]["summary"].pop("read_bytes")
        assert after>before>0 and first[0]==again[0]
    print("MP01e restart",2,6,flush=True)


def mirror(exe,root,version,prior):
    members=[grant(root,i,payload(1-i,version)) for i in range(2)]
    plan,p,r=inspect(exe,root,dict(members=members),"--inspect-md")
    inv=r["md"]
    assert not inv.get("disks") and inv["status"]=="consistent"
    cmd=["compose","--plan",plan]
    flags=["--array",UUID.hex()]
    if prior:
        cli(prior,*cmd,*flags,fail=True)
        cli(prior,*cmd,"--list",fail=True)
    before=snapshot(root/"work"/("job-"+p["id"]))
    for m in members:
        Path(m["path"]).rename(root/("earlier-"+m["id"]))
    listing,n=verify(exe,plan,inv,"md",[1,2,0,128])
    assert n==listing["total"]==1
    out=cli(exe,*cmd,*flags)
    assert len(out["views"])==1 and out["target"]==out["views"][0]["id"]
    layer=out["views"][0]
    assert layer["inputs"]==["disk1","disk0"]==inv["arrays"][0]["members"]
    assert layer["md"]["inputs_sha256"]==digest(encoded(inv["inputs"]))
    unchanged(p,out,members)
    if version=="1.2":integrity(exe,root,plan,p)
    assert snapshot(root/"work"/("job-"+p["id"]))==before
    for m in members:
        (root/("earlier-"+m["id"])).rename(m["path"])
    with TemporaryDirectory(dir=root) as td:
        report,b=storage_job(exe,Path(td),out,["--driver","lucene"])
        assert b==[record()]
    print("MP01e mirror",version,len(members),len(b[0]),int(bool(prior)),flush=True)


def controls(exe,root,case):
    members=[grant(root,i,payload(i)) for i in range(2)]
    opts=["--inspect-md"]
    spec=dict(members=members)
    if case=="missing":
        members.pop()
    if case in ("duplicate","stale","dirty"):
        members[1]=grant(root,2,payload(0 if case=="duplicate" else 1,
                         clean=case!="dirty",events=36 if case=="stale" else 37))
    if case in ("cut","top-gap","layer"):
        spec.update(target="disk0",attachments=[dict(id="next",role="component",view="disk1")])
        if case=="cut":opts+=["--read","0:"+str(members[0]["read"]["length"]-512)]
        if case=="top-gap":opts+=["--gap","0:1"]
        if case=="layer":
            spec.update(target="front",views=[dict(id="front",kind="slice",inputs=["disk0"],
                              length=members[0]["read"]["length"])])
    if case in ("super","body"):
        pos=4096 if case=="super" else START+1000
        members[0]["gaps"]=[dict(offset=members[0]["read"]["offset"]+pos,length=1)]
    if case=="extra":members.append(grant(root,2,bytes(1<<20)))
    if case=="collision":members[1]["id"]="md-"+UUID.hex()
    plan,p,r=inspect(exe,root,spec,*opts)
    decision,ok=verify(exe,plan,r["md"],"md",[2])
    accepted=case in ("extra","body","substitute")
    assert ok==int(accepted),(case,decision)
    flags=["compose","--plan",plan,"--array",UUID.hex()]
    g=cli(exe,*flags,fail=not accepted)
    if not accepted:
        print("MP01e denied",case,flush=True)
        return
    assert len(g["members"])==2 and "disk2" not in str(g)
    if case=="substitute":
        changed=grant(root,9,payload(0,dev_id=21))
        changed["id"]="disk0"
        g["members"]=[changed if v["id"]=="disk0" else v for v in g["members"]]
        with TemporaryDirectory(dir=root) as td:rejected(exe,Path(td),g)
        print("MP01e substituted",1,flush=True)
        return
    unchanged(p,g,members[:2])
    with TemporaryDirectory(dir=root) as td:
        answer,b=storage_job(exe,Path(td),g,["--driver","lucene"])
        assert b==[record()]
        if case=="body":
            assert answer["coverage"]["fallback"]>=1
        print("MP01e accepted",case,len(b[0]),flush=True)


if __name__=="__main__":
    exe=Path(sys.argv[1]).resolve()
    prior=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    for version in ("0.90","1.0","1.1","1.2"):
        with TemporaryDirectory() as tmp:mirror(exe,Path(tmp),version,prior)
    for case in ("missing","duplicate","stale","dirty","cut","top-gap","layer","super","collision","body","extra","substitute"):
        with TemporaryDirectory() as tmp:controls(exe,Path(tmp),case)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        with TemporaryDirectory() as tmp:restart(exe,worker,Path(tmp))
    geometries(exe,direct=True)
    snapshots(exe,select,"MP01e",direct=True)

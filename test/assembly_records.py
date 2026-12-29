"""MP02a. Offline assembly records must agree with the approved graph."""
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record
from compose_lvm import select
from compose_md import stacked
from lvmbranch import fixture
from lvmsnapshot import basecase, image
from mdread import graph
from restart import encoded, snapshot
from storage import storage_job


def run_checks(exe,job,report,changes,prior=None):
    key=report["summary"]["job_id"]
    work,plan=job/"work",job/"plan.json"
    path=work/("job-"+key)/"state.json"
    data=path.read_bytes()
    wrapper=json.loads(data)
    body=wrapper["body"]
    assert wrapper["digest"]==digest(encoded(body))
    current=cli(exe,"query","--work",work,"--job",key)
    for field in ("assemblies","lvm_assemblies","candidates","receipts"):
        assert report.get(field)==body["report"].get(field)==current.get(field),field
    report=current
    before=snapshot(job/"out")
    args=["--work",work,"--job",key]
    auth=["--plan",plan,"--approve",key]
    checks=[["query",*args],["query",*args,"--stats"],["resume",*auth]]
    accepted=0
    for i,modify in enumerate(changes):
        envelope=json.loads(data)
        state=envelope["body"]
        modify(state["report"])
        assert state!=body,i
        envelope["digest"]=digest(encoded(state))
        altered=encoded(envelope)
        path.write_bytes(altered)
        if prior:
            prev=subprocess.run([prior,"query",*map(str,args)],capture_output=True,timeout=45)
            if prev.returncode==0:
                assert json.loads(prev.stdout)["assemblies"]==state["report"]["assemblies"]
                accepted+=1
        for cmd in checks:
            p=subprocess.run([exe,*map(str,cmd)],capture_output=True,timeout=35)
            assert p.returncode!=0 and not p.stdout,(i,cmd[0],p.returncode,p.stderr[:120])
        assert path.read_bytes()==altered and before==snapshot(job/"out")
    if prior:
        print("MP02a comparison",len(changes),accepted,0,flush=True)
    path.write_bytes(data)
    assert cli(exe,"query",*args)==report
    cli(exe,"resume",*auth)
    again=cli(exe,"query",*args)
    for field in ("assemblies","lvm_assemblies","receipts","candidates"):
        assert again.get(field)==report.get(field)
    assert before==snapshot(job/"out")


def edits(root,steps):
    def alter(path,fn):
        def perform(r):
            leaf=root(r)
            for key in path[:-1]:
                leaf=leaf[key]
            leaf[path[-1]]=fn(leaf[path[-1]])
        return perform
    return [alter(p,f) for p,f in steps]


def array_changes():
    more=lambda x:x+1
    swap=lambda x:x[::-1]
    zero=lambda x:"0"*64
    inv=["inventory"]
    row=inv+["inputs",0]
    own=inv+["arrays",0]
    probes=row+["probes",1]
    hdr=probes+["record"]
    return edits(lambda r:r,[(["assemblies"],swap),(["assemblies"],lambda x:x[:1]),
                             (["assemblies"],lambda x:x+[x[0]])])+edits(lambda r:r["assemblies"][0],[
        (["view"],lambda x:"other"),(["level"],more),(["length"],more),(["array"],lambda x:"0"*32),
        (row+["id"],lambda x:"unknown"),(row+["size"],more),(row+["status"],lambda x:"unavailable"),
        (probes+["offset"],more),(probes+["length"],more),(probes+["digest"],zero),
        (hdr+["count"],more),(hdr+["events"],more),(hdr+["slot"],more),(hdr+["role_map"],zero),
        (hdr+["data","offset"],more),(own+["members"],swap),(own+["component"],more),
        (own+["clean"],lambda x:False),(inv+["status"],lambda x:"partial")])


def volume_changes():
    more=lambda x:x+1
    zero=lambda x:"0"*64
    g=["group"]
    pv=g+["physical_volumes",0]
    return edits(lambda r:r,[(["lvm_assemblies"],lambda x:[]),(["lvm_assemblies"],lambda x:x+x)])+edits(
        lambda r:r["lvm_assemblies"][0],[
        (["view"],lambda x:"other"),(["length"],more),(["lv"],lambda x:"other"),
        (["storage_version"],zero),(["inventory_digest"],zero),
        (g+["sequence"],more),(g+["digest"],zero),(g+["extent_bytes"],more),
        (g+["physical_volumes"],lambda x:x[::-1]),(pv+["id"],lambda x:"wrong"),
        (pv+["input"],lambda x:"elsewhere"),(pv+["extents"],more),
        (g+["logical_volumes",0,"size"],more)])


def volumes(exe):
    for case in ("classic","thin"):
        with TemporaryDirectory() as temp:
            root=Path(temp)
            if case=="classic":
                now,old,content,cow,_=basecase()
                paths=image(root,now,cow)
                opts=["--driver","lucene"]
                name="prior"
                fields=["snapshot","chunk","tables","exceptions"]
            else:
                paths,_,_,_,_,content,_=fixture(root)
                opts=["--driver","ext4","--include-live","--directory","docs"]
                name="next"
                fields=["thin","device_id","transaction_id","chunk","data_blocks","metadata_pages"]
            choose=stacked(exe,root,paths,select)
            job,r,parts=choose(name,opts)
            assert parts==[content] and len(r["assemblies"])==2
            changes=array_changes()+volume_changes()+edits(lambda r:r["lvm_assemblies"][0],
                [([fields[0],key],lambda x:x+1) for key in fields[1:]])
            run_checks(exe,job,r,changes)
            print("MP02a",case,len(changes),len(content),flush=True)


def arrays(exe,prior):
    from mdtransition import reshape
    from mdten import compare
    unit=1024
    with TemporaryDirectory() as td:
        job=Path(td)
        body=record()
        order=[0,1,2]*5+[2,1,2,1,2]
        ref=(b"#"*(15*unit-151)+body).ljust(len(order)*unit,b"Z")
        blocks=[bytearray() for _ in range(3)]
        for i,x in enumerate(order):
            blocks[x]+=ref[i*unit:(i+1)*unit]
        spec=graph(job,blocks,len(ref),level=0,layout=1,unit=unit,
                   component=min(map(len,blocks)),flags=4096)
        r,out=storage_job(exe,job,spec,["--driver","lucene"])
        assert out==[body]
        compare(job,r,ref,[])
        row=["zones",1]
        more=lambda x:x+1
        changes=edits(lambda r:r["assemblies"][0],[
          (["zones"],lambda x:x[::-1]),(["zones"],lambda x:x[:-1]),
          (row+["offset"],more),(row+["length"],more),
          (row+["shift"],more),(row+["member_start"],more),(row+["slots"],lambda x:x[::-1]),
          (["inventory","arrays",0,"members"],lambda x:x[::-1]),
          (["inventory","inputs",0,"probes",1,"record","data","length"],lambda x:x+unit),
          (["inventory","inputs",0,"probes",1,"record","slot"],more)])
        run_checks(exe,job,r,changes,prior)
        print("MP02a zones",len(changes),len(ref),len(body),flush=True)

    def stages(job,r):
        layer=r["assemblies"][0]
        steps=layer["reshape_regions"]
        assert len(steps)==3 and steps[1]["mapping"]=="uncertain"
        regions=["reshape_regions"]
        hdr=["inventory","inputs",0,"probes",1,"record","reshape"]
        changes=edits(lambda rep:rep["assemblies"][0],[
          (regions,lambda x:x[::-1]),(regions,lambda x:x[:1]+x[2:]),
          (regions+[1,"mapping"],lambda x:"new"),(regions+[0,"length"],more),
          (regions+[1,"offset"],more),(regions+[2,"length"],more),
          (hdr+["chunk"],more),(hdr+["layout"],more),
          (hdr+["position"],lambda x:x-32768),
          (hdr+["delta_disks"],more)])
        run_checks(exe,job,r,changes,prior)
        print("MP02a reshape",layer["level"],len(changes),steps[1]["length"],flush=True)
    for level in (5,6):
        reshape(exe,"uncertain",level,stages)

if __name__=="__main__":
    exe=Path(sys.argv[1]).resolve()
    prior=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    arrays(exe,prior)
    volumes(exe)

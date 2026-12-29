"""MP01f. Opt in to exact missing MD slots using independent layouts."""
from itertools import combinations
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest,record
from compose_md import inspect
from md import UUID
from mdread import graph
import mdten
from member_disks import grant,table,OPTION
import parity
from restart import Job,compare,encoded,snapshot
from storage import storage_job
from storage_choices import page


def opt(missing):
    return [item for i in missing for item in ("--missing-slot",i)]


def prepare(exe,root,blocks,ref,level,layout,unit,absent,parts,version="1.2",**extras):
    spec=graph(root,blocks,len(ref),level=level,layout=layout,unit=unit,
               component=min(map(len,blocks)),absent=absent,version=version,**extras)
    members=[]
    for i,m in enumerate(spec["members"][::-1]):
        if not parts:
            members.append(m)
        else:
            raw,_=table(512,"gpt",[Path(m["path"]).read_bytes()])
            members.append(grant(root,i,raw))
    return inspect(exe,root,dict(members=members),"--inspect-md",*([OPTION] if parts else []))


def test(exe,root,prior,blocks,ref,body,level,layout,unit,absent,eligible,
         *,parts=False,rebuilt=0,version="1.2",tag="ok",**extras):
    plan,p,r=prepare(exe,root,blocks,ref,level,layout,unit,absent,parts,version,**extras)
    inv=r["md"]
    a,=inv["arrays"]
    assert a["array"]==UUID.hex()
    base=["compose","--plan",plan]
    cmd=[*base,"--array",a["array"]]
    before=snapshot(root/"work")
    listing=page(exe,plan)
    row,=listing["arrays"]
    assert not row["can_compose"] and "bytes" not in row
    cli(exe,*cmd,fail=True)
    if prior:
        old=page(prior,plan)
        assert old["snapshot"]==listing["snapshot"] and "missing_slots" not in old["arrays"][0]
        cli(prior,*cmd,*opt(absent),fail=True)
    if not eligible:
        assert "missing_slots" not in row,row
        cli(exe,*cmd,*opt(absent),fail=True)
        assert snapshot(root/"work")==before
        print("MP01f denied",level,layout,len(absent),tag,flush=True)
        return
    assert row["missing_slots"]==list(absent) and row["clean"] and row["status"]=="degraded",row
    assert row["slots"]==len(blocks) and row["present"]==len(blocks)-len(absent)
    assert [i for i,x in enumerate(a["members"]) if not x]==list(absent)
    selected=cli(exe,*cmd,*opt(absent))
    if len(absent)>1:
        assert cli(exe,*cmd,*opt(absent[::-1]))==selected
    wrong=next(i for i,x in enumerate(a["members"]) if x)
    cli(exe,*cmd,*opt([wrong,*absent[1:]]),fail=True)
    cli(exe,*cmd,*opt([*absent,absent[0]]),fail=True)
    cli(exe,*cmd,*opt(absent[:-1]),fail=True)
    assert snapshot(root/"work")==before
    layer=selected["views"][-1]
    assert layer["inputs"]==[x for x in a["members"] if x] and layer["length"]==len(ref)
    assert layer["md"]["inputs_sha256"]==digest(encoded(inv["inputs"]))
    assert len(selected["members"])==len(blocks)-len(absent)
    assert all(m in p["request"]["storage"]["members"] for m in selected["members"])
    d=root/"delivery"
    d.mkdir()
    report,data=storage_job(exe,d,selected,["--driver","lucene","--window",257])
    assert data==[body]
    mdten.compare(d,report,ref,[],rebuilt=rebuilt)
    assert report["assemblies"][0]["inventory"]["arrays"]==inv["arrays"]
    assert report["summary"]["status"]=="completed"
    print("MP01f ready",level,layout,len(absent),int(parts),len(ref),rebuilt,len(body),version,int(bool(prior)),flush=True)
    return selected,report


def cases(exe,prior):
    def run(*args,**kw):
        with TemporaryDirectory() as td:test(exe,Path(td),prior,*args,**kw)
    body=record()
    ref=(b"prefix"+body).ljust(8192,b".")
    for version in ("0.90","1.0","1.1","1.2"):
        for idx in (0,1):
            run([ref]*2,ref,body,1,0,0,(idx,),True,version=version,parts=bool(idx))
    run([ref]*3,ref,body,1,0,0,(0,2),True)
    for n,level,layout in ((4,5,2),(5,6,2),(5,6,10),(5,6,18)):
        unit=512
        ref,body=parity.payload(n,unit,level)
        blocks=parity.encode(ref,level,layout,n,unit)
        for lost in range(1,level-2):
            for i,absent in enumerate(combinations(range(n),lost)):
                good=lost<=level-4
                if not good and i>0:break
                rebuilt=sum(len(set(parity.positions(level,layout,n,row)[0]).intersection(absent))*unit for row in range(12))
                run(blocks,ref,body,level,layout,unit,absent,good,parts=i==0,rebuilt=rebuilt,tag="too-many")
    for n,near,far,offset,groups in ((4,2,1,False,[4]),(3,2,1,False,[3]),(4,1,2,False,[4]),
                                     (4,1,2,True,[4]),(6,1,2,True,[2,2,2])):
        blocks,owners,ref,body,_=mdten.encode(n,near,far,offset,groups)
        layout=near+(far<<8)+(int(offset)<<16)+(int(len(groups)>1)<<18)
        for lost in (1,2):
            for i,absent in enumerate(combinations(range(n),lost)):
                good=all(group-set(absent) for group in owners)
                run(blocks,ref,body,10,layout,mdten.UNIT,absent,good,parts=i==0,tag="all-copies")


def boundaries(exe,prior):
    body=record()
    ref=(b"prefix"+body).ljust(8192,b".")
    for case in ("stale","dirty","duplicate","metadata-gap","foreign","unidentified","layout-conflict",
                 "unusable","top-gap","unrelated-disk"):
        with TemporaryDirectory() as td:
            root=Path(td)
            holes={0:[(4096-(1<<20),1)]} if case=="metadata-gap" else None
            per={}
            if case=="stale":per[1]=dict(events=36)
            if case=="dirty":per[0]=dict(clean=False)
            if case=="duplicate":per[1]=dict(dev_id=2)
            if case=="foreign":per[1]=dict(ident=bytes([88])+UUID[1:])
            if case=="layout-conflict":per[1]=dict(layout=1)
            if case=="unusable":per[0]=dict(flags=1<<25)
            spec=graph(root,[ref]*3,len(ref),level=1,layout=0,unit=0,params=per,
                       absent=[2],holes=holes)
            members=spec["members"]
            opts=["--inspect-md"]
            inputs=dict(members=members)
            if case=="unidentified":
                members.append(grant(root,2,bytes(1<<20)))
            if case=="unrelated-disk":
                disks=[]
                for i,m in enumerate(members):
                    raw,_=table(512,"gpt",[Path(m["path"]).read_bytes()])
                    disks.append(grant(root,i,raw))
                inputs=dict(members=[*disks,grant(root,2,bytes(1<<20))])
                opts.append(OPTION)
            if case=="top-gap":
                inputs.update(target="leaf0",attachments=[dict(id="next",role="component",view="leaf1")])
                opts+=["--gap","0:1"]
            path,p,r=inspect(exe,root,inputs,*opts)
            items=page(exe,path).get("arrays",[])
            assert items,case
            for item in items:
                assert not item["can_compose"] and "missing_slots" not in item,(case,item)
                array,=[v for v in r["md"]["arrays"] if v["array"]==item["array"]]
                slots=[i for i,k in enumerate(array["members"]) if not k]
                cli(exe,"compose","--plan",path,"--array",item["array"],*opt(slots),fail=True)
            print("MP01f blocked",case,len(items),flush=True)
    with TemporaryDirectory() as td:
        # A partial stripe cannot infer the absent member's zone length.
        test(exe,Path(td),prior,[ref]*3,ref*3,body,0,1,1024,(1,),False,flags=4096,tag="raid0")
    with TemporaryDirectory() as td:
        root=Path(td)
        plan,p,r=prepare(exe,root,[ref]*2,ref,1,0,0,[1],False)
        base=["compose","--plan",plan]
        flags=["--array",UUID.hex()]
        force=opt([1])
        choices=[[*flags,*opt([i])] for i in ("-1","01","+1","256","-0","1.0","","1,2","9999999999999999999999")]
        choices.extend([force,["--list",*force],[*flags,*force,*flags],
                        [*flags,*force,"--limit",1],[*flags,*force,"--offset",0],
                        ["--vg-digest","0"*64,"--lv","data",*force],[*flags,*opt([1]*256)]])
        for args in choices:
            cli(exe,*base,*args,fail=True)
        assert not list((root/"out").iterdir())
        print("MP01f args",len(choices),flush=True)
    with TemporaryDirectory() as td:
        path,p,r=prepare(exe,Path(td),[ref]*2,ref,1,0,0,[],False)
        assert page(exe,path)["arrays"][0]["can_compose"]
        cli(exe,"compose","--plan",path,*flags,*force,fail=True)


def restart(exe,worker,root):
    ref,body=parity.payload(5,512,6)
    blocks=parity.encode(ref,6,2,5,512)
    plan,p,r=prepare(exe,root,blocks,ref,6,2,512,[0,3],True)
    base=["compose","--plan",plan,"--array",UUID.hex(),*opt([3,0])]
    for m in p["request"]["storage"]["members"]:
        Path(m["path"]).rename(root/("saved-"+m["id"]))
    spec=cli(exe,*base)
    assert page(exe,plan)["arrays"][0]["missing_slots"]==[0,3]
    for m in p["request"]["storage"]["members"]:
        (root/("saved-"+m["id"])).rename(m["path"])
    stages=("created","writing","intent","published","receipt","done")
    for stage in stages:
        job=Job(exe,worker,root/stage,spec,["--driver","lucene","--window",257])
        plan=job.plan()
        job.stop(plan,stage)
        job.call("resume",plan)
        got=job.report(plan)
        assert job.files(plan,got)==[body]
        rebuilt=sum(len(set(parity.positions(6,2,5,i)[0])&{0,3})*512 for i in range(12))
        mdten.compare(job.root,got,ref,[],rebuilt=rebuilt)
        before=snapshot(job.out)
        job.call("resume",plan)
        compare(got,job.report(plan))
        assert snapshot(job.out)==before
    print("MP01f restart",len(stages),rebuilt,len(body),flush=True)


def layered(exe,root,level):
    from compose_lvm import select
    from lvm import START,PE,pv,group,change
    from mdread import rejected
    n=level-2
    unit=4096
    dev=4<<20
    path=pv(root,"pv",0,group(count=1,dev=dev),dev=dev)
    logical=(b"o"*(unit-13)+record()).ljust(3*PE,b"x")
    change(path,START,logical)
    raw=path.read_bytes()
    blocks=parity.encode(raw,level,2,n,unit)
    absent=tuple(range(n-2))
    plan,_,_=prepare(exe,root,blocks,raw,level,2,unit,absent,False)
    selected=cli(exe,"compose","--plan",plan,"--array",UUID.hex(),*opt(absent))
    d=root/"pv-inspection"
    d.mkdir()
    later,_,r=inspect(exe,d,selected,"--inspect-lvm")
    target=select(exe,later,r["lvm"],"home")
    assert target["views"][:-1]==selected["views"]
    out=root/"delivery"
    out.mkdir()
    report,data=storage_job(exe,out,target,["--driver","lucene"])
    assert data==[record()] and len(report["assemblies"])==len(report["lvm_assemblies"])==1
    counts=0
    for offset in range(START,START+len(logical),unit):
        row,col=divmod(offset//unit,2)
        if parity.positions(level,2,n,row)[0][col] in absent:counts+=unit
    mdten.compare(out,report,logical,[],rebuilt=counts)
    # Keep the member count and array UUID, but swap the missing slot.
    new=root/"swap"
    new.mkdir()
    other=graph(new,blocks,len(raw),level=level,layout=2,unit=unit,component=len(blocks[0]),
                absent=tuple(range(1,n-1)))
    selected["members"][0]["path"]=next(m["path"] for m in other["members"] if m["id"]=="leaf0")
    rejected(exe,new,selected)
    print("MP01f PV",level,len(logical),counts,len(data[0]),flush=True)


if __name__=="__main__":
    exe=Path(sys.argv[1]).resolve()
    prior=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    for level in (5,6):
        with TemporaryDirectory() as td:layered(exe,Path(td),level)
    boundaries(exe,prior)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        with TemporaryDirectory() as td:restart(exe,worker,Path(td))
    cases(exe,prior)

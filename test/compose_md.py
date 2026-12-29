"""MP01c. Prepare the next grant from a completed inspection, offline."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import sys

from acceptance import cli, digest, record
from member_disks import grant, payload, table, OPTION, AT
from md import UUID, START, header
from partitions import MIB, make_table
from lvmsnapshot import basecase, image
from lvmbranch import fixture, fragments
from mdten import compare
from lvm import PE
from restart import encoded
from storage import storage_job


def inspect(exe,root,spec,*options):
    work,out,plan=root/"work",root/"out",root/"plan.json"
    work.mkdir()
    out.mkdir()
    plan.write_text(json.dumps(spec))
    p=cli(exe,"plan","--storage",plan,"--work",work,"--output",out,*options)
    plan.write_text(json.dumps(p))
    cli(exe,"run","--plan",plan,"--approve",p["id"])
    report=cli(exe,"query","--work",work,"--job",p["id"])
    assert not list(out.iterdir())
    return plan,p,report


def example(exe,scheme="gpt",sector=4096,version="1.2",logical=False):
    with TemporaryDirectory() as td:
        root=Path(td)
        members=[]
        for i in range(2):
            raw,(start,)=table(sector,scheme,[payload(1-i,version)],logical=logical)
            members.append(grant(root,i,raw))
        opts=["--inspect-md",OPTION]+(["--sector-size",sector] if scheme=="dos" else [])
        plan,p,rep=inspect(exe,root,dict(members=members),*opts)
        assert rep["summary"]["status"]=="completed"
        g=cli(exe,"compose","--plan",plan,"--array",UUID.hex())
        assert g["views"][-1]["inputs"]==rep["md"]["arrays"][0]["members"]
        with TemporaryDirectory(dir=root) as nxt:
            r,out=storage_job(exe,Path(nxt),g,["--driver","lucene"])
            assert out==[record()]
            print("MP01c recovered",scheme,sector,version,int(logical),len(out[0]))
def stacked(exe,root,paths,compose=None,*,direct=False):
    members=[]
    arrays=[]
    for index,path in sorted(paths.items()):
        uid=bytes([index+77])+UUID[1:]
        arrays.extend(("--array",uid.hex()))
        raw=path.read_bytes()
        n=len(raw)
        for i in range(2):
            span=n+2*MIB
            data=bytearray(span)
            pos,b=header(1-i,"1.2",level=1,count=2,layout=0,unit=0,data=n,
                         ident=uid,span=span,dev_id=index*2+1-i)
            data[pos:pos+len(b)]=b
            data[START:START+n]=raw
            if direct:
                members.append(grant(root,index*2+i,data))
                continue
            full,parts=make_table(4096,"gpt",f"start=512,size={span//4096},type=linux\n",size=span+4*MIB)
            start=parts[0]["start"]*4096
            full[start:start+span]=data
            members.append(grant(root,index*2+i,full))
            del full,data
    first=root/"first"
    first.mkdir()
    plan,_,rep=inspect(exe,first,dict(members=members),"--inspect-md",*(() if direct else (OPTION,)))
    assert rep["summary"]["status"]=="completed",rep["md"]["arrays"]
    spec=cli(exe,"compose","--plan",plan,*arrays)
    assert len(spec["views"])==(1 if direct else 3)*len(paths)
    assert len(spec.get("attachments",[]))==len(paths)-1
    assert cli(exe,"compose","--plan",plan,*sum([arrays[i:i+2] for i in range(len(arrays)-2,-1,-2)],[]))==spec
    second=root/"second"
    second.mkdir()
    later,p,rep=inspect(exe,second,spec,"--inspect-lvm")
    assert rep["summary"]["status"]=="completed",rep["lvm"]
    inv=rep["lvm"]
    g,=inv["groups"]
    def select(name,opts):
        use=dict(lv=name,vg=g["id"],sequence=g["sequence"],digest=g["digest"])
        lv=dict(id="selected",kind="lvm2",inputs=[v["input"] for v in g["physical_volumes"]],lvm=use)
        job=root/("selected-"+name)
        job.mkdir()
        manifest=dict(members=spec["members"],views=[lv,*spec["views"]],target="selected")
        if compose is not None:
            manifest=compose(exe,later,inv,name)
        r,parts=storage_job(exe,job,manifest,opts)
        return job,r,parts
    return select

def snapshots(exe,compose=None,tag="MP01c",*,direct=False):
    with TemporaryDirectory() as td:
        root=Path(td)
        now,old,record_data,cow,lookup=basecase()
        partitions=stacked(exe,root,image(root,now,cow),compose,direct=direct)
        for lv,target in (("base",now),("prior",old)):
            job,r,parts=partitions(lv,["--driver","lucene"])
            compare(job,r,target,[])
            asm,=r["lvm_assemblies"]
            if lv=="base":
                assert not parts and "snapshot" not in asm
            else:
                assert parts==[record_data] and asm["snapshot"]["exceptions"]==len(lookup)
            print(tag,"classic",lv,len(target),sum(map(len,parts)),flush=True)
    with TemporaryDirectory() as td:
        root=Path(td)
        paths,images,_,start,earlier,later,_=fixture(root)
        partitions=stacked(exe,root,paths,compose,direct=direct)
        versions=set()
        for i,name in enumerate(("home","prior","next","retained")):
            opts=["--driver","ext4","--allow-partial"]
            if name in ("prior","next"):
                opts+=["--include-live","--directory","docs"]
            job,r,parts=partitions(name,opts)
            compare(job,r,images[i],[],zero=PE if name=="home" else 0)
            item,=r["candidates"]
            asm,=r["lvm_assemblies"]
            assert asm["thin"]["device_id"]==i+1
            assert asm["storage_version"]==item["storage_version"]==item["file"]["key"]["storage_version"]
            versions.add(item["storage_version"])
            if name=="home":
                fragments(r,parts,earlier,start,"thin-zero")
            else:
                assert parts==[later if name=="next" else earlier]
                assert item["file"]["status"]==("deleted" if name=="retained" else "live")
                assert item["grade"]=="mapped"
            print(tag,"thin",name,len(images[i]),sum(map(len,parts)),item["grade"],flush=True)
        assert len(versions)==4


def geometries(exe,*,direct=False):
    import mdten
    import parity
    from mdread import graph
    for level in (0,5,6,10):
        if level==0:
            unit,layout=1024,1
            order=[0,1,2]*5+[2,1,2,1,2]
            body=record()
            ref=(b"_"*(15*unit-151)+body).ljust(len(order)*unit,b"Z")
            blocks=[bytearray() for _ in range(3)]
            for k,i in enumerate(order):
                blocks[i]+=ref[k*unit:k*unit+unit]
        elif level==10:
            unit,layout=4096,258
            blocks,_,ref,body,_=mdten.encode(4,2,1,False,[4])
        else:
            unit,layout=512,2
            ref,body=parity.payload(level-1,unit,level)
            blocks=parity.encode(ref,level,layout,level-1,unit)
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            spec=graph(root,blocks,len(ref),level=level,layout=layout,unit=unit,
                       component=min(map(len,blocks)),flags=4096 if level==0 else 0)
            members=[]
            for i,m in enumerate(spec["members"][::-1]):
                if direct:
                    members.append(m)
                    continue
                data=Path(m["path"]).read_bytes()
                raw,_=table(512,"gpt",[data])
                members.append(grant(root,i,raw))
            plan,p,r=inspect(exe,root,dict(members=members),"--inspect-md",*(() if direct else (OPTION,)))
            a,=r["md"]["arrays"]
            assert a["clean"] and a["status"]=="consistent",a
            graph_spec=cli(exe,"compose","--plan",plan,"--array",UUID.hex())
            layer=graph_spec["views"][-1]
            assert layer["length"]==len(ref) and layer["inputs"]==a["members"]
            assert layer["md"]["inputs_sha256"]==digest(encoded(r["md"]["inputs"]))
            with TemporaryDirectory(dir=root) as td:
                run=Path(td)
                report,parts=storage_job(exe,run,graph_spec,["--driver","lucene"])
                assert parts==[body]
                compare(run,report,ref,[])
            print("MP01e geometry" if direct else "MP01c geometry",level,len(blocks),len(ref),len(body),flush=True)

def boundaries(exe):
    # Adjust only our synthetic images. Never open a block device.
    from mdread import rejected
    for case in ("absent","duplicate","stale","dirty","backup-only","same",
                 "gap","top-gap","cut","name","window","extra","unavailable","controls"):
        with TemporaryDirectory() as td:
            root=Path(td)
            left,(at,)=table(512,"gpt",[payload(0)])
            other=payload(0 if case=="duplicate" else 1,events=36 if case=="stale" else 37,
                          clean=case!="dirty")
            right,_=table(512,"gpt",[other])
            if case=="same":
                left,_=table(512,"gpt",[payload(1),payload(0)])
            if case=="backup-only":
                right[528]^=1
            if case=="extra":
                right,_=table(512,"gpt",[other,bytes(len(other))])
            members=[grant(root,0,left)]
            if case not in ("absent","same"):
                members.append(grant(root,1,right))
            if case=="extra":
                third,_=table(512,"gpt",[bytes(len(other))])
                members.append(grant(root,2,third))
            if case=="name":
                members[0]["id"]="d000p00001"
            if case in ("gap","window","unavailable"):
                pos={"gap":4096,"window":START+1000,"unavailable":0}[case]
                m=members[0]
                m["gaps"]=[dict(offset=m["read"]["offset"]+at+pos,length=1)]
            flags=["--inspect-md",OPTION]
            if case in ("cut","top-gap"):
                spec=dict(members=members,target="disk0",
                          attachments=[dict(id="other",role="component",view="disk1")])
                if case=="top-gap":
                    flags+=["--gap","0:1"]
                else:
                    flags+=["--read",f"0:{len(left)-512}"]
            else:
                spec=dict(members=members)
            plan,p,rep=inspect(exe,root,spec,*flags)
            cmd=["compose","--plan",plan,"--array",UUID.hex()]
            if case not in ("window","extra","controls"):
                cli(exe,*cmd,fail=True)
                print("MP01c rejected",case,flush=True)
                continue
            proposed=cli(exe,*cmd)
            assert len(proposed["members"])==2 and len(proposed["views"])==3
            assert proposed["views"][-1]["inputs"]==rep["md"]["arrays"][0]["members"]
            if case=="extra":
                assert "disk2" not in str(proposed)
                with TemporaryDirectory(dir=root) as run:
                    _,out=storage_job(exe,Path(run),proposed,["--driver","lucene"])
                    assert out==[record()]
                print("MP01c extra",len(rep["md"]["inputs"]),2,len(out[0]))
                continue
            if case=="window":
                disk,=[m for m in proposed["members"] if m["id"]=="disk0"]
                assert disk["gaps"]==members[0]["gaps"]
                with TemporaryDirectory(dir=root) as run:
                    r,out=storage_job(exe,Path(run),proposed,["--driver","lucene"])
                    assert out==[record()] and r["coverage"]["fallback"]>=1
                print("MP01c window",len(out[0]),r["coverage"]["fallback"])
                continue

            for options in ([],["--array","bad"],["--array",UUID.hex().upper()],
                            ["--array","0"*32],["--array",UUID.hex()]*2,
                            ["--array",UUID.hex(),"--array","0"*32]):
                cli(exe,"compose","--plan",plan,*options,fail=True)
            fake={**p,"id":"d"*64}
            plan.write_text(json.dumps(fake))
            cli(exe,*cmd,fail=True)
            plan.write_text(json.dumps(p))
            source=Path(members[0]["path"])
            away=source.with_suffix(".offline")
            source.rename(away)
            try:
                assert cli(exe,*cmd)==proposed
            finally:
                away.rename(source)
            # With UUID, geometry, slot order and events unchanged, a
            # replacement member must not satisfy the earlier observation.
            swapped,_=table(512,"gpt",[payload(0,dev_id=19)])
            override=grant(root,9,swapped)
            override["id"]="disk0"
            changed={**proposed,"members":[override if x["id"]=="disk0" else x
                                           for x in proposed["members"]]}
            with TemporaryDirectory(dir=root) as run:
                rejected(exe,Path(run),changed)
            unsealed=json.loads(json.dumps(changed))
            del unsealed["views"][-1]["md"]["inputs_sha256"]
            with TemporaryDirectory(dir=root) as run:
                _,out=storage_job(exe,Path(run),unsealed,["--driver","lucene"])
                assert out==[record()]
            print("MP01c selection",7,1,1,1,flush=True)

if __name__=="__main__":
    exe=Path(sys.argv[1]).resolve()
    boundaries(exe)
    geometries(exe)
    for i,version in enumerate(("0.90","1.0","1.1","1.2")):
        example(exe,"gpt",512 if i%2==0 else 4096,version)
    example(exe,"dos",512,"1.2")
    example(exe,"dos",4096,"1.0")
    example(exe,"dos",512,"1.1",True)
    snapshots(exe)

"""MP01d. Select a committed logical volume from an offline report."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import sys

from acceptance import cli, digest, record
from compose_md import inspect, snapshots
from member_disks import OPTION
from mdten import compare
from pv_disks import prepared, REF, OFFSET
from restart import encoded
from storage import storage_job


def select(exe,plan,inv,name):
    g,=inv["groups"]
    target,=[v for v in g["logical_volumes"] if v["name"]==name]
    spec=cli(exe,"compose","--plan",plan,"--vg-digest",g["digest"],"--lv",name)
    layer=spec["views"][-1]
    assert layer["id"]==spec["target"] and not spec.get("attachments")
    assert layer["kind"]=="lvm2"
    assert layer["inputs"]==[v["input"] for v in g["physical_volumes"]]
    expected=digest(encoded({k:v for k,v in inv.items() if k!="disks"}))
    assert layer["lvm"]==dict(vg=g["id"],sequence=g["sequence"],digest=g["digest"],
                              lv=name,lv_id=target["id"],inventory_digest=expected,mapping_digest=digest(encoded(g)))
    if inv.get("disks"):
        assert all(x["kind"]=="slice" for x in spec["views"][:-1])
    return spec


def paired(exe,sector,scheme,logical=False):
    with TemporaryDirectory() as td:
        root=Path(td)
        disks,pvs,pieces=prepared(root,sector,scheme,logical)
        flags=[OPTION]+(["--sector-size",sector] if scheme=="dos" else [])
        results=[]
        for i,(members,args) in enumerate(((pvs,[]),(disks,flags))):
            job=root/str(i)
            job.mkdir()
            plan,p,r=inspect(exe,job,dict(members=members),"--inspect-lvm",*args)
            inv=r["lvm"]
            assert inv["status"]=="consistent"
            spec=select(exe,plan,inv,"home")
            assert len(spec["members"])==2 and len(spec["views"])==2*i+1
            assert spec["views"][-1]["length"]==len(REF)
            # A missing source cannot force an implicit scan or fallback.
            old=Path(members[0]["path"])
            away=old.with_suffix(".offline")
            old.rename(away)
            try:
                assert spec==select(exe,plan,inv,"home")
            finally:
                away.rename(old)
            run=job/"checked"
            run.mkdir()
            report,out=storage_job(exe,run,spec,["--driver","lucene"])
            compare(run,report,REF,[])
            assert out==[record()]
            asm,=report["lvm_assemblies"]
            assert asm["inventory_digest"]==spec["views"][-1]["lvm"]["inventory_digest"]
            entries=report["candidates"][0]["content"]
            assert len(entries)==3
            for item in entries:
                pos=OFFSET+item["offset"]
                start,j,lo,body=next(x for x in pieces if x[0]<=pos<x[0]+len(x[3]))
                assert item["source_id"]==disks[j]["id"]
                assert item["physical"]==pvs[j]["read"]["offset"]+lo+pos-start
                assert pos+item["length"]<=start+len(body)
            results.append((asm["storage_version"],asm["group"]["digest"]))
        assert results[0]==results[1]
        print("MP01d paired",sector,scheme,int(logical),len(REF),len(out[0]),len(entries),flush=True)


def source_cases(exe):
    from lvm import START, DEV, PE, group, pv, change
    from member_disks import grant, table
    for case in ("single","partition","linear","shared","neighbor","wrapped"):
        with TemporaryDirectory() as td:
            root=Path(td)
            body=record()
            data=group(count=1)
            kw={}
            if case=="wrapped":
                from lvm import MDA
                kw["areas"]=[(MDA,START-MDA,[(START-MDA-512,data,0)])]
            path=pv(root,"raw",0,data,**kw)
            change(path,START+917,body)
            content=path.read_bytes()
            flags=[]
            if case=="partition":
                content=table(4096,"gpt",[content])[0]
                flags.append(OPTION)
            if case=="linear":
                a=grant(root,0,content[:DEV//2])
                b=grant(root,1,content[DEV//2:])
                layer=dict(id="joined",kind="linear",inputs=["disk0","disk1"])
                spec=dict(members=[a,b],views=[layer],target="joined")
                plan,_,rep=inspect(exe,root,spec,"--inspect-lvm")
            elif case in ("shared","neighbor"):
                # An unrelated PV can be present. Only one group enters the
                # proposed graph, even if the LV names coincide.
                second=group(count=1,ident="beta",name="other")
                b=pv(root,"raw-b",0,second,ident="beta")
                if case=="shared":
                    items=[grant(root,0,table(512,"gpt",[content,b.read_bytes()])[0])]
                else:
                    items=[grant(root,0,table(512,"gpt",[content])[0]),
                           grant(root,1,table(512,"gpt",[b.read_bytes()])[0])]
                plan,_,rep=inspect(exe,root,dict(members=items),"--inspect-lvm",OPTION)
                assert len(rep["lvm"]["groups"])==2
            else:
                member=grant(root,0,content)
                plan=root/"src-plan"
                work,out=root/"work",root/"out"
                work.mkdir()
                out.mkdir()
                off=member["read"]["offset"]
                p=cli(exe,"plan","--source",member["path"],"--read",f"{off}:{len(content)}",
                      "--work",work,"--output",out,"--inspect-lvm",*flags)
                plan.write_text(json.dumps(p))
                cli(exe,"run","--plan",plan,"--approve",p["id"])
                rep=cli(exe,"query","--work",work,"--job",p["id"])
            inv=rep["lvm"]
            if case in ("shared","neighbor"):
                g,=[v for v in inv["groups"] if v["name"]=="labvg"]
                proposed=cli(exe,"compose","--plan",plan,"--lv","home","--vg-digest",g["digest"])
                assert len(proposed["members"])==1 and len(proposed["views"])==2
            else:
                proposed=select(exe,plan,inv,"home")
            trial=root/"read"
            trial.mkdir()
            r,parts=storage_job(exe,trial,proposed,["--driver","lucene"])
            assert parts==[body]
            compare(trial,r,path.read_bytes()[START:START+3*PE],[])
            print("MP01d source",case,len(parts[0]),len(proposed["members"]),flush=True)


def alternatives(exe):
    from lvm import MDA, START, group, volume, stripe, pv, change
    from member_disks import grant, table
    for case in ("missing","stale","clone","same","history","external","staged",
                 "private","cropped","gap","top-gap","collide"):
        with TemporaryDirectory() as td:
            root=Path(td)
            data=group() if case!="private" else group(lvs=[volume("home",[stripe(0,1,[("pv0",2)])],False)])
            kw={}
            if case=="external":
                kw["areas"]=[]
            if case in ("history","staged"):
                kw["areas"]=[(MDA,START-MDA,[(512,data,0),(4096,group(seq=8),0)])]
            a=pv(root,"a",0,data,**kw)
            b=pv(root,"b",1,group(seq=9) if case=="stale" else data,**kw)
            if case=="history":
                change(a,MDA+8192,group(seq=6))
            left,right=a.read_bytes(),b.read_bytes()
            opts=["--inspect-lvm",OPTION]
            disks=[grant(root,0,table(512,"gpt",[left,right] if case=="same" else [left])[0])]
            if case not in ("same","missing"):
                raw,(at,)=table(512,"gpt",[left if case=="clone" else right])
                disks.append(grant(root,1,raw))
                if case=="gap":
                    m=disks[-1]
                    m["gaps"]=[dict(offset=m["read"]["offset"]+at+521,length=1)]
            if case=="external":
                backup=root/"meta"
                backup.write_bytes(data.rstrip(b"\0"))
                backup.chmod(0o400)
                disks.append(dict(id="backup",path=str(backup)))
                opts+=["--lvm-backup","backup"]
            if case=="history":
                opts+=["--lvm-history"]
            if case=="cropped":
                opts+=["--read",f"0:{disks[0]['read']['length']-512}"]
            if case=="top-gap":
                opts+=["--gap","0:1"]
            if case=="collide":
                disks[0]["id"]="logical"
            spec=dict(members=disks)
            if case in ("top-gap","cropped"):
                spec.update(target="disk0",attachments=[dict(id="other",role="component",view="disk1")])
            plan,p,r=inspect(exe,root,spec,*opts)
            choices=r["lvm"]["groups"]
            assert choices
            for g in choices:
                cli(exe,"compose","--plan",plan,"--lv","home","--vg-digest",g["digest"],fail=True)
            print("MP01d refused",case,len(choices),flush=True)


def controls(exe):
    from lvm import START, group, pv, change
    from mdread import rejected
    with TemporaryDirectory() as td:
        root=Path(td)
        data=group()
        a,b=(pv(root,letter,i,data) for i,letter in enumerate("ab"))
        change(a,START+17,record())
        spec=dict(members=[dict(id=k,path=str(root/k)) for k in "ab"])
        plan,p,r=inspect(exe,root,spec,"--inspect-lvm")
        g,=r["lvm"]["groups"]
        key=g["digest"]
        vg=["--vg-digest",key]
        lv=["--lv","home"]
        command=["compose","--plan",plan]
        bad=[[],vg,lv,[*vg,*lv,*vg],[*vg,*lv,*lv],[*vg,*lv,"--array","0"*32],
             [*vg,"--lv","unknown"],[*lv,"--vg-digest","0"*64],
             [*lv,"--vg-digest",key.upper()],[*vg,*lv,"--plan",plan],
             ["--lv","","--vg-digest",key],["--array","3"*32]]
        for flags in bad:
            cli(exe,*command,*flags,fail=True)
        proof=select(exe,plan,r["lvm"],"home")
        # Same committed VG text with the actual label in a different
        # sector. A matching group digest alone cannot detect the move.
        shifted=pv(root,"c",0,data,sector=2)
        change(shifted,START+17,record())
        changed=json.loads(json.dumps(proof))
        next(m for m in changed["members"] if m["id"]=="a")["path"]=str(shifted)
        with TemporaryDirectory(dir=root) as run:
            rejected(exe,Path(run),changed)
        del changed["views"][-1]["lvm"]["mapping_digest"]
        del changed["views"][-1]["lvm"]["inventory_digest"]
        with TemporaryDirectory(dir=root) as run:
            case=Path(run)
            report,parts=storage_job(exe,case,changed,["--driver","lucene"])
            assert parts==[record()] and report["lvm_assemblies"][0]["group"]["digest"]==key
            assert report["lvm_assemblies"][0]["inventory_digest"]!=proof["views"][-1]["lvm"]["inventory_digest"]
        statefile=root/"work"/("job-"+p["id"])/"state.json"
        original=statefile.read_bytes()
        for i in range(17):
            wrapper=json.loads(original)
            state=wrapper["body"]
            inv=state["report"]["lvm"]
            assert digest(encoded(inv))==state["source_digest"]
            assert digest(encoded(state))==wrapper["digest"]
            g,=inv["groups"]
            first,second=g["physical_volumes"]
            x=inv["inputs"][0]
            area,=x["metadata_areas"]
            cp,=area["copies"]
            v,=g["logical_volumes"]
            if i==0: x["size"]-=512
            if i==1: cp["sequence"]+=1
            if i==2: cp["digest"]="0"*64
            if i==3: g["sequence"]+=1
            if i==4: g["committed_by"].reverse()
            if i==5: first["input"]=second["input"]
            if i==6: first["extents"]=2**63-1
            if i==7: second["id"]=first["id"]
            if i==8: v["size"]+=1
            if i==9: x["label_sector"]=4
            if i==10: inv["inputs"].reverse()
            if i==11: area["length"]+=512
            if i==12: state["report"]["summary"]["lvm_versions"]=2
            if i==13: g["extent_bytes"]=0
            if i==14: state["report"]["summary"]["status"]="partial"
            if i==15: v["segments"][0]["columns"][0]["pv"]="unknown"
            if i==16: x["label_digest"]="1"*64
            if i!=16:
                state["source_digest"]=digest(encoded(inv))
            wrapper["digest"]=digest(encoded(state))
            mutated=encoded(wrapper)
            statefile.write_bytes(mutated)
            cli(exe,*command,*vg,*lv,fail=True)
            assert statefile.read_bytes()==mutated
        statefile.write_bytes(original)
        assert select(exe,plan,r["lvm"],"home")==proof
        print("MP01d controls",len(bad),1,17,flush=True)


if __name__=="__main__":
    exe=Path(sys.argv[1]).resolve()
    controls(exe)
    source_cases(exe)
    alternatives(exe)
    for sector in (512,4096):
        for scheme in ("gpt","dos"):
            paired(exe,sector,scheme)
    paired(exe,512,"dos",True)
    snapshots(exe,select,"MP01d")

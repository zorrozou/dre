"""MP01b. Discover LVM PVs inside disk grants without activating them."""
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record
from lvm import DEV, PE, START, MDA, change, group, inspect, pv, uuid, volume
from lvmread import install, logical, metadata
from mdten import compare
from member_disks import OPTION, decode, grant, sub_grant, table
from partitions import make_table, MIB, patch_array
from lvmsnapshot import basecase, image
from lvmbranch import fixture, fragments
from restart import encoded
from storage import storage_job

# Create a real two-PV logical map. A single record crosses a segment
# transition as well as a stripe boundary. The reference precedes the split.
LAYOUT = [(0,1,PE,[(1,4)]), (1,2,4096,[(0,7),(1,3)])]
REF = bytearray(b"!"*(3*PE))
OFFSET = PE-115
REF[OFFSET:OFFSET+len(record())] = record()


def prepared(root, sector, scheme, logical_part=False):
    text = group(lvs=[volume("home",metadata(LAYOUT))])
    paths = {i:pv(root,"pv"+str(i),i,text,sector=3*i) for i in range(2)}
    pieces = logical(REF,LAYOUT)
    install(paths,pieces)
    members, plain = [], []
    for i in range(2):
        raw, (at,) = table(sector,scheme,[paths[i].read_bytes()],logical=logical_part)
        m = grant(root,i,raw)
        members.append(m)
        plain.append(sub_grant(m,at,DEV))
    return members,plain,pieces



def controls(exe,work,auth,query,key):
    statefile=work/("job-"+key)/"state.json"
    original=statefile.read_bytes()
    for i in range(27):
        wrapper=json.loads(original)
        state=wrapper["body"]
        inv=state["report"]["lvm"]
        assert digest(encoded(inv))==state["source_digest"]
        assert digest(encoded(state))==wrapper["digest"]
        d=inv["disks"][0]
        part=d["partitions"][0]
        g,=inv["groups"]
        pv0,pv1=g["physical_volumes"]
        lv,=g["logical_volumes"]
        col=lv["segments"][1]["columns"][0]
        inp=inv["inputs"][0]
        a,=inp["metadata_areas"]
        cp=a["copies"][0]
        if i==0: part["input"]="wrong"
        if i==1: part["span"]["length"]-=512
        if i==2: d["size"]+=512
        if i==3: d["status"]="unknown"
        if i==4: inp["label_sector"]=4
        if i==5: inp["device_bytes"]+=1
        if i==6: inp["data"][0]["offset"]=a["offset"]
        if i==7: a["length"]+=512
        if i==8: cp["ranges"][0]["offset"]=a["offset"]
        if i==9: cp["sequence"]+=1
        if i==10: cp["kind"]="history"
        if i==11: cp["digest"]="0"*64
        if i==12: g["committed_by"].reverse()
        if i==13: g["sequence"]+=1
        if i==14: pv1["input"]=pv0["input"]
        if i==15: pv0["extents"]=2**63-1
        if i==16: pv1["id"]=pv0["id"]
        if i==17: col["pv"]="missing"
        if i==18: col["start_extent"]=pv0["extents"]
        if i==19: lv["segments"][1]["unit"]=5120
        if i==20: lv["size"]+=1
        if i==21: g["extent_bytes"]=0
        if i==22: part["possible_clone"]=True
        if i==23: g["backup"]=pv0["input"]
        if i==24: state["report"]["summary"]["lvm_versions"]=2
        if i==25: del state["plan"]["request"]["member_partitions"]
        if i==26: d["layout_digest"]="0"*64
        if i!=26:
            state["source_digest"]=digest(encoded(inv))
        wrapper["digest"]=digest(encoded(state))
        altered=encoded(wrapper)
        statefile.write_bytes(altered)
        cli(exe,*query,fail=True)
        cli(exe,"resume",*auth,fail=True)
        assert statefile.read_bytes()==altered
    statefile.write_bytes(original)
    cli(exe,"resume",*auth)
    print("MP01b controls",27,flush=True)


def exercise(exe, sector, scheme, logical_part=False, old=None):
    with TemporaryDirectory() as td:
        root = Path(td)
        disks,plain,pieces = prepared(root,sector,scheme,logical_part)
        flags = [OPTION]+(["--sector-size",sector] if scheme=="dos" else [])
        orig = [digest(Path(x["path"]).read_bytes()) for x in disks]
        s,direct = inspect(exe,root,plain)
        assert s["status"]=="completed"
        if old:
            _, prior = inspect(old,root,plain)
            assert direct==prior
            _, bare = inspect(old,root,disks)
            assert not bare.get("groups") and "disks" not in bare
        summary,found = inspect(exe,root,disks,*flags,controls=controls if sector==512 and scheme=='gpt' else None)
        assert summary["status"]=="completed" and found["status"]=="consistent",found
        assert len(found["inputs"])==2 and len(found["disks"])==2
        ids = decode(found)
        g, = found["groups"]
        expected, = direct["groups"]
        fixed = {**g,"committed_by":[ids[k][0] for k in g["committed_by"]],
                 "physical_volumes":[{**p,"input":ids[p["input"]][0]} for p in g["physical_volumes"]]}
        assert expected==fixed, (expected,fixed)
        assert g["id"]==uuid("alpha") and g["sequence"]==7
        layers,inputs = [], []
        for i,x in enumerate(found["inputs"]):
            parent, part = ids[x["id"]]
            assert {**x,"id":parent}==direct["inputs"][i]
            assert x["label_sector"]==3*i and part["number"]==(5 if logical_part else 1)
            assert disks[i]["read"]["offset"]+part["span"]["offset"]==plain[i]["read"]["offset"]
            assert part["span"]["length"]==DEV
            layers.append(dict(id=x["id"],kind="slice",inputs=[parent],**part["span"]))
            inputs.append(x["id"])
        layers.append(dict(id="lv",kind="lvm2",inputs=inputs[::-1],lvm=dict(lv="home")))
        r,out = storage_job(exe,root,dict(members=disks,views=layers,target="lv"),["--driver","lucene"])
        assert out==[record()] and r["summary"]["status"]=="completed"
        assert r["lvm_assemblies"][0]["group"]["digest"]==g["digest"]
        compare(root,r,REF,[])
        count = 0
        for part in r["candidates"][0]["content"]:
            pos = OFFSET+part["offset"]
            start,i,lo,body = next(x for x in pieces if x[0]<=pos<x[0]+len(x[3]))
            assert part["source_id"]==disks[i]["id"]
            assert part["physical"]==plain[i]["read"]["offset"]+lo+pos-start
            assert pos+part["length"]<=start+len(body)
            count+=1
        assert count==3
        cost = summary["read_bytes"]
        inspect(exe,root,disks,*flags,"--max-read",cost-1,fail=True)
        assert orig==[digest(Path(x["path"]).read_bytes()) for x in disks]
        print("MP01b recovered",scheme,sector,int(logical_part),cost,len(out[0]),len(REF),count,
              int(old is not None),flush=True)



def observations(exe):
    modes=("same","clone","duplicate","old","stale-backup","backup-first","backup-last",
           "bad-label","empty","truncated","missing","conflict","gap","wrap","missing-copy","guest")
    for mode in modes:
        with TemporaryDirectory() as td:
            root = Path(td)
            data=group()
            no_text=mode in ("backup-first","backup-last")
            def areas(i):
                if no_text or (mode=="missing-copy" and i==1):
                    return []
                if mode=="wrap":
                    return [(MDA,START-MDA,[(START-MDA-512,data,0)])]
                return None
            a=pv(root,"a",0,data,areas=areas(0))
            b=pv(root,"b",1,group(seq=8) if mode=="old" else data,areas=areas(1))
            av,bv=a.read_bytes(),b.read_bytes()
            if mode=="duplicate":
                bv=av
            if mode=="guest":
                bv=bytes(DEV)
            if mode=="bad-label":
                bad=bytearray(bv)
                bad[512+16]^=1
                bv=bytes(bad)
            if mode=="empty":
                av=bv=bytes(DEV)
            first,_=table(512,"gpt",[av,bv] if mode=="same" else [av])
            second,(at,)=table(512,"gpt",[bv])
            if mode=="clone":
                # Distinct PV IDs with the same partition GUID.
                def copy_uuid(raw,start):
                    raw[start+16:start+32]=first[1040:1056]
                for lba in (1,len(second)//512-1):
                    patch_array(second,512,lba,copy_uuid)
            if mode=="conflict":
                def conflict(raw,start):
                    raw[start+56]^=1
                patch_array(second,512,len(second)//512-1,conflict)
            if mode=="truncated":
                second=second[:at+DEV-1]
            members=[grant(root,0,first)]
            if mode not in ("same","missing"):
                members.append(grant(root,1,second))
            if mode=="gap":
                m=members[-1]
                m["gaps"]=[dict(offset=m["read"]["offset"]+at+512+7,length=1)]
            extra=[]
            if no_text or mode=="stale-backup":
                backup=root/"metadata"
                backup.write_bytes((data if no_text else group(seq=8)).rstrip(b"\0"))
                backup.chmod(0o400)
                name="backup" if mode=="backup-first" else "zbackup"
                members.append(dict(id=name,path=str(backup)))
                extra=["--lvm-backup",name]
            s,inv=inspect(exe,root,members,OPTION,*extra)
            groups=inv.get("groups",[])
            assert all(d["id"].startswith("disk") for d in inv["disks"])
            assert "not-an-array" not in json.dumps(inv)
            if mode=="empty":
                assert not groups and inv["status"]=="unrecognized"
                count=0
            elif mode in ("old","stale-backup"):
                assert [g["sequence"] for g in groups]==[7,8]
                if mode=="old":
                    assert [g["status"] for g in groups]==["ambiguous","ambiguous"]
                    assert all(sum("input" in x for x in g["physical_volumes"])==1 for g in groups)
                else:
                    assert [g["status"] for g in groups]==["consistent","external"]
                    assert not any("input" in x for x in groups[1]["physical_volumes"])
                count=2
            else:
                g,=groups
                bound=[x for x in g["physical_volumes"] if "input" in x]
                count=len(bound)
                if mode in ("clone","duplicate"):
                    assert not bound and g["status"]=="ambiguous",g
                elif mode=="same":
                    assert len(bound)==2 and g["status"]=="degraded" and len(inv["disks"])==1
                    assert "physical volumes share one parent input" in g["issues"]
                elif no_text:
                    assert g["status"]=="external" and g["backup"]==name and len(bound)==2
                    assert not g.get("committed_by")
                elif mode in ("wrap","missing-copy"):
                    assert len(bound)==2 and g["status"]=="consistent"
                    if mode=="wrap":
                        assert all(len(m["metadata_areas"][0]["copies"][0]["ranges"])==2 for m in inv["inputs"])
                else:
                    assert g["status"]=="degraded" and len(bound)==1,(mode,g)
                    if mode in ("truncated","conflict","missing"):
                        assert len(inv["inputs"])==1
            assert s["status"]==("completed" if mode in ("wrap","missing-copy") else "partial"),(mode,s)
            print("MP01b case",mode,len(groups),count,inv["status"],flush=True)


def history(exe):
    with TemporaryDirectory() as td:
        root=Path(td)
        prior,current,staged=group(seq=5),group(seq=6),group(seq=7)
        p=pv(root,"a",0,current,areas=[(MDA,START-MDA,[(512,current,0),(4096,staged,0)])])
        change(p,MDA+8192,prior)
        b=pv(root,"b",1,current)
        disks=[grant(root,i,table(4096,"gpt",[path.read_bytes()])[0]) for i,path in enumerate((p,b))]
        before,base=inspect(exe,root,disks,OPTION)
        assert [(g["sequence"],g["status"]) for g in base["groups"]]==[(6,"consistent"),(7,"observation")]
        s,inv=inspect(exe,root,disks,OPTION,"--lvm-history")
        assert [(g["sequence"],g["status"]) for g in inv["groups"]]==[(5,"observation"),(6,"consistent"),(7,"observation")]
        delta=s["read_bytes"]-before["read_bytes"]
        assert delta==2*(START-MDA-512)
        assert all(not g.get("committed_by") for g in inv["groups"] if g["sequence"]!=6)
        print("MP01b history",5,6,7,delta,flush=True)



def from_partitions(exe,root,paths):
    disks=[]
    for i,path in paths.items():
        n=path.stat().st_size
        assert n%4096==0
        raw,spec=make_table(4096,"gpt",f"start=512,size={n//4096},type=linux\n",size=n+4*MIB)
        start=spec[0]["start"]*4096
        raw[start:start+n]=path.read_bytes()
        disks.append(grant(root,i,raw))
        del raw
    _,inv=inspect(exe,root,disks,OPTION)
    assert inv["status"]=="consistent"
    g,=inv["groups"]
    layers=[]
    ids=decode(inv)
    for p in g["physical_volumes"]:
        parent,part=ids[p["input"]]
        layers.append(dict(id=p["input"],kind="slice",inputs=[parent],**part["span"]))
    def select(name,opts):
        assert any(v["name"]==name for v in g["logical_volumes"])
        use=dict(lv=name,vg=g["id"],sequence=g["sequence"],digest=g["digest"])
        lv=dict(id="selected",kind="lvm2",inputs=[x["id"] for x in layers],lvm=use)
        job=root/("selected-"+name)
        job.mkdir()
        r,parts=storage_job(exe,job,dict(members=disks,views=[lv,*layers],target="selected"),opts)
        a,=r["lvm_assemblies"]
        assert a["group"]["digest"]==g["digest"]
        return job,r,parts
    return select


def snapshots(exe):
    with TemporaryDirectory() as td:
        root=Path(td)
        now,old,record_data,cow,lookup=basecase()
        partitions=from_partitions(exe,root,image(root,now,cow))
        for lv,target in (("base",now),("prior",old)):
            job,r,parts=partitions(lv,["--driver","lucene"])
            compare(job,r,target,[])
            asm,=r["lvm_assemblies"]
            if lv=="base":
                assert not parts and "snapshot" not in asm
            else:
                assert parts==[record_data] and asm["snapshot"]["exceptions"]==len(lookup)
            print("MP01b classic",lv,len(target),sum(map(len,parts)),flush=True)
    with TemporaryDirectory() as td:
        root=Path(td)
        paths,images,_,start,earlier,later,_=fixture(root)
        partitions=from_partitions(exe,root,paths)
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
            print("MP01b thin",name,len(images[i]),sum(map(len,parts)),item["grade"],flush=True)
        assert len(versions)==4


def main(exe,old):
    for sector in (512,4096):
        for scheme in ("gpt","dos"):
            exercise(exe,sector,scheme,old=old)
    exercise(exe,512,"dos",True,old)
    observations(exe)
    history(exe)
    snapshots(exe)


if __name__=="__main__":
    main(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None)

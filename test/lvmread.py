"""LVM2 physical maps. Test files are written by a separate row generator."""
from pathlib import Path
import hashlib
import os
import sys
import tempfile

from acceptance import digest, record
from lvm import K,M,PE,START,DEV,uuid,group,pv,volume,stripe,segment,change,pvck
from mdread import rejected
from mdten import compare
from storage import storage_job, gpt_ext4_disk


def graph(paths,lv="home",length=0,params=None,prefix=None,dev=DEV):
    members=[]
    for n,path in paths.items():
        x=dict(id="disk"+str(n),path=str(path))
        if prefix is not None:
            x["read"]=dict(offset=prefix[n],length=dev)
        members.append(x)
    opts=dict(lv=lv)
    opts.update(params or {})
    layer=dict(id="target",kind="lvm2",inputs=[x["id"] for x in members[::-1]],length=length,lvm=opts)
    return dict(members=members,views=[layer],target="target")


def logical(ref,layout):
    # (start in PE, PE count, unit, [(PV, first PE), ...])
    parts=[]
    for start,count,unit,cols in layout:
        base=start*PE
        data=ref[base:base+count*PE]
        assert len(data)==count*PE
        for col,(device,pe) in enumerate(cols):
            width=len(cols)
            for j,offset in enumerate(range(col*unit,len(data),unit*width)):
                lo=START+pe*PE+j*unit
                parts.append((base+offset,device,lo,data[offset:offset+unit]))
    parts.sort()
    assert b"".join(x[3] for x in parts)==ref
    return parts


def install(paths,parts):
    for n,path in paths.items():
        path.chmod(0o600)
        with path.open("r+b") as f:
            for _,disk,offset,body in parts:
                if disk==n:
                    f.seek(offset)
                    f.write(body)
        path.chmod(0o400)


def metadata(layout):
    return [stripe(start,count,[("pv"+str(n),pe) for n,pe in cols],unit) for start,count,unit,cols in layout]


def seams(exe):
    layout=[(0,1,PE,[(1,4)]),(1,2,4096,[(0,7),(2,3)]),
            (3,3,8192,[(1,9),(2,11),(0,5)]),(6,1,PE,[(0,1)])]
    separate=[(0,1,PE,[(0,16)])]
    text=group(count=3,lvs=[volume("home",metadata(layout)),volume("solo",metadata(separate))])
    target=record()
    tested=0
    for boundary in (1,3,6):
        for absent in (None,0,1,2):
            with tempfile.TemporaryDirectory() as tmp:
                root=Path(tmp)
                paths={n:pv(root,f"p{n}",n,text,sector=n) for n in range(3) if n!=absent}
                reference=bytearray(hashlib.shake_256(b"lv-changing-stripe").digest(7*PE))
                start=boundary*PE-115
                reference[start:start+len(target)]=target
                spans=logical(reference,layout)
                install(paths,spans)
                offsets={i:171*i+73 for i in paths}
                for n,path in paths.items():
                    source=path.read_bytes()
                    path.chmod(0o600)
                    path.write_bytes(b"L"*offsets[n]+source+b"outside")
                    path.chmod(0o400)
                spec=graph(paths,prefix=offsets)
                r,out=storage_job(exe,root,spec,["--driver","lucene","--allow-partial","--window",953])
                losses=[(at,at+len(body)) for at,dev,_,body in spans if dev==absent]
                compare(root,r,reference,losses)
                asm=r["lvm_assemblies"][0]
                assert asm["selection"]=="committed" and asm["length"]==7*PE
                assert asm["lv_id"]==uuid("LV-home") and asm["group"]["digest"]==digest(text)
                assert asm["group"]["status"]==("consistent" if absent is None else "degraded")
                affected=any(a<start+len(target) and b>start for a,b in losses)
                if not affected:
                    assert out==[target],(absent,boundary,r["summary"])
                else:
                    assert out!=[target]
                    for rec,body in zip(r.get("receipts") or [],out):
                        off=rec["logical"]["offset"]
                        assert target[off:off+len(body)]==body
                for cand in r.get("candidates") or []:
                    for part in cand["content"]:
                        if part["state"]=="missing":
                            continue
                        pos=start+part["offset"]
                        at,dev,base,_=next(x for x in spans if x[0]<=pos<x[0]+len(x[3]))
                        assert part["source_id"]=="disk"+str(dev)
                        assert part["physical"]==offsets[dev]+base+(pos-at)
                tested+=1
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        paths={0:pv(root,"primary",0,text)}
        raw=(b"header"+target).ljust(PE,b".")
        install(paths,logical(raw,separate))
        r,out=storage_job(exe,root,graph(paths,lv="solo"),["--driver","lucene"])
        assert out==[target]
        compare(root,r,raw,[])
    print("LVM2",tested,"cross-segment and missing member volume hashes, isolated LV passed",flush=True)


def alternatives(exe):
    cases=("valid","range","lv","id","seq","digest","other-vg","pinned-vg","multiple","pinned",
           "clone","hidden","overlap","overflow","segment","cache","raid","cow","backup","backup-mismatch",
           "backup-unbound","secondary","zero","mixed","bad-slot")
    for case in cases:
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            base=[stripe(0,1,[("pv0",2)])]
            if case in ("cache","raid"):
                base=[segment(0,1,case)]
            if case=="segment":
                base=[stripe(0,1,[("pv7",0)])]
            if case=="overflow":
                base=[stripe(0,1,[("pv0",2**64-1)])]
            if case=="zero":
                base.append(segment(1,1,"zero"))
            if case=="mixed":
                base.append(segment(1,1,"cache"))
            vols=[volume("home",base,visible=case!="hidden")]
            if case=="overlap":
                vols.append(volume("another",[stripe(0,2,[("pv0",1)])]))
            if case=="cow":
                vols+=[volume("original",[stripe(0,1,[("pv0",0)])]),volume("snapshot0",[segment(0,1,"snapshot",'    origin = "original" cow_store = "home" chunk_size = 8')],False)]
            if case=="bad-slot":
                vols.append(volume("other",[stripe(0,1,[("pv0",255)])]))
            data=group(lvs=vols)
            b=group(seq=11,lvs=vols) if case in ("multiple","pinned") else data
            opts=dict()
            extra={}
            if case.startswith("backup"):
                extra["areas"]=[]
            if case=="secondary":
                extra["areas"]=[(4096,START-4096,[(512,data,0)]),(DEV-PE,PE,[(512,data,0)])]
            paths={0:pv(root,"a",0,data,**extra),1:pv(root,"b",1,b,**extra)}
            if case=="secondary":
                for path in paths.values():
                    change(path,4096+4)
            if case=="clone":
                paths[2]=pv(root,"clone",0,data)
            if case in ("other-vg","pinned-vg"):
                paths[2]=pv(root,"foreign",0,group(ident="beta",count=1),ident="beta")
            if case.startswith("backup"):
                source=group(seq=6,lvs=vols,ident="beta" if case=="backup-unbound" else "alpha")[:-1]
                config=root/"saved"
                config.write_bytes(source)
                config.chmod(0o400)
                paths[2]=config
                opts.update(backup="disk2",digest=digest(source),sequence=6,
                            vg=uuid("beta" if case=="backup-unbound" else "alpha"))
                if case=="backup-mismatch":
                    opts["digest"]="0"*64
            if case in ("digest","pinned","pinned-vg"):
                opts.update(vg=uuid("alpha"),sequence=7,digest=digest(data) if case!="digest" else "0"*64)
            if case=="seq":
                opts["sequence"]=11
            if case=="id":
                opts["lv_id"]=uuid("other")
            body=record()
            buf=(b"leading"+body).ljust(PE,b".")
            change(paths[0],START+2*PE,buf)
            spec=graph(paths,lv="bad" if case=="lv" else "home",length=PE+1 if case=="range" else 0,params=opts)
            if case not in ("valid","pinned","pinned-vg","backup","secondary","zero","mixed","bad-slot"):
                rejected(exe,root,spec)
                continue
            r,out=storage_job(exe,root,spec,["--driver","lucene"])
            assert out==[body],case
            asm=r["lvm_assemblies"][0]
            assert asm["selection"]=={"backup":"external","pinned":"pinned"}.get(case,"committed")
            if case=="zero":
                assert r["coverage"]["known_zero"]==PE and r["coverage"]["missing"]==0
            elif case=="mixed":
                compare(root,r,buf+bytes(PE),[(PE,2*PE)])
                assert "cache" in asm["issues"][0]
            else:
                compare(root,r,buf,[])
    print("LVM2",len(cases),"selection, generation, internal volume, backup, zero, cache and RAID cases passed",flush=True)


def partition(exe):
    disk,target=gpt_ext4_disk()
    layout=[(0,len(disk)//PE,4096,[(0,0),(1,0)])]
    dev=24*M
    data=group(dev=dev,lvs=[volume("home",metadata(layout))])
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        paths={n:pv(root,f"p{n}",n,data,dev=dev) for n in range(2)}
        assert all("CHECK:" not in pvck(p,"headers") for p in paths.values())
        install(paths,logical(disk,layout))
        r,out=storage_job(exe,root,graph(paths),["--driver","ext4","--driver","lucene","--partition",1])
        assert out==[target] and r["summary"]["coalesced_deliveries"]==1
        assert r["coverage"]["direct"]==32*M
        ids={e["source_id"] for c in r["candidates"] for e in c["content"]}
        assert ids=={"disk0","disk1"}
    print("LVM2 two PV stripe -> GPT -> ext4 and Lucene both members, one delivery passed",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    exe=Path(sys.argv[1]).resolve()
    seams(exe)
    alternatives(exe)
    partition(exe)

"""Persistent device-mapper snapshot tables and independent branch images."""
from pathlib import Path
import hashlib
import os
import struct
import sys
import tempfile

from acceptance import record
from ext4 import tool
from lvm import K,M,PE,START,DEV,group,pv,volume,stripe,segment,change,pvck
from lvmread import graph
from mdread import rejected, graph as md_graph
from mdten import compare
from parity import encode
from storage import storage_job

UNIT=4*K


def exceptions(current, old, unit=UNIT, minimum=2*PE):
    assert len(current)==len(old) and len(old)%unit==0
    chunks=[bytearray(unit),bytearray(unit)]
    struct.pack_into("<4I",chunks[0],0,0x70416e53,1,1,unit//512)
    table,index=1,0
    lookup={}
    for k in range(len(old)//unit):
        start=k*unit
        data=old[start:start+unit]
        if current[start:start+unit]==data:
            continue
        to=len(chunks)
        lookup[k]=(to,table*unit+index)
        struct.pack_into("<QQ",chunks[table],index,k,to)
        chunks.append(data)
        index+=16
        if index==unit:
            table,index=len(chunks),0
            chunks.append(bytearray(unit))
    n=max(minimum,((len(chunks)*unit+PE-1)//PE)*PE)
    return bytearray().join(chunks).ljust(n,b"\0"),lookup


def image(root,current,cow,*,kind="snapshot",dev=DEV,extra=None,unit=UNIT):
    assert len(cow)%PE==0 and len(current)%PE==0
    fields=f'    origin = "base" chunk_size = {unit//512} '
    fields+='merging_store = "prior"' if kind=="merge" else 'cow_store = "prior"'
    assoc=segment(0,len(current)//PE,"snapshot",fields)
    lvs=[volume("base",[stripe(0,len(current)//PE,[("pv0",0)])]),
         volume("prior",[stripe(0,len(cow)//PE,[("pv1",0)])],False),
         volume("snapshot0",[assoc],False)]
    if extra:
        lvs.extend(extra)
    meta=group(lvs=lvs,dev=dev)
    paths={i:pv(root,f"source{i}",i,meta,dev=dev) for i in range(2)}
    change(paths[0],START,current)
    change(paths[1],START,cow)
    return paths


def basecase():
    body=record()
    old=bytearray(hashlib.shake_256(b"snapshot").digest(4*PE))
    pos=UNIT-113
    old[pos:pos+len(body)]=body
    current=bytearray(old)
    for k in (0,2,9,31):
        current[k*UNIT:(k+1)*UNIT]=bytes([k+71])*UNIT
    cow,lookup=exceptions(current,old)
    return current,old,body,cow,lookup


def test_basic(exe):
    current,old,body,cow,lookup=basecase()
    for case in ("prior","base","hole","origin-gap","md","missing-original"):
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            paths=image(root,current,cow)
            if case=="missing-original":
                del paths[0]
            spec=graph(paths,"base" if case=="base" else "prior")
            if case=="hole":
                spec["members"][1]["gaps"]=[dict(offset=START+2*UNIT+UNIT-66,length=37)]
            if case=="origin-gap":
                spec["members"][0]["gaps"]=[dict(offset=START,length=UNIT)]
            if case=="md":
                blocks=encode(paths[1].read_bytes(),5,5,3,UNIT)
                array=md_graph(root,blocks,DEV,level=5,unit=UNIT,layout=5,absent=(0,),name="disk1")
                spec["members"]=spec["members"][:1]+array["members"]
                spec["views"]+=array["views"]
            r,out=storage_job(exe,root,spec,["--window",509,"--driver","lucene","--allow-partial"])
            a=r["lvm_assemblies"][0]
            assert a["length"]==len(old)
            if case=="base":
                compare(root,r,current,[])
                assert "snapshot" not in a and out==[]
                continue
            info=a["snapshot"]
            assert info["exceptions"]==len(lookup) and info["tables"]==1
            lost=[]
            if case=="hole":
                lost=[(UNIT-66,UNIT-29)]
            if case=="missing-original":
                lost=[(i*UNIT,(i+1)*UNIT) for i in range(len(old)//UNIT) if i not in lookup]
            compare(root,r,old,lost,rebuilt=2*UNIT if case=="md" else 0)
            if lost:
                assert out!=[body]
                for rec,data in zip(r.get("receipts") or [],out):
                    off=rec["logical"]["offset"]
                    assert data==body[off:off+len(data)]
                continue
            assert out==[body]
            item=r["candidates"][0]
            assert item["storage_version"]==a["storage_version"]
            parts=item["content"]
            assert [p["mapping"]["kind"] for p in parts]==["snapshot-cow","snapshot-origin","snapshot-cow"]
            assert parts[0]["mapping"]["record"]==UNIT and parts[2]["mapping"]["record"]==UNIT+16
            if case=="md":
                assert r["coverage"]["rebuilt"]==2*UNIT
                assert parts[0]["state"]=="rebuilt" and parts[0]["derivation"]["method"]=="raid-p"
            else:
                assert parts[0]["physical"]==START+3*UNIT-113 and parts[1]["physical"]==START+UNIT
    print("LVM2 classic COW/origin, missing origin, payload gaps and RAID5 proof passed",flush=True)


def damaged(exe):
    cases=("magic","invalid","version","unit","duplicate-old","duplicate-new","reserved","beyond","past-origin",
           "missing-entry","after-end","table-gap","missing-store","merge","merge-origin","double","private")
    for case in cases:
        current,old,body,cow,lookup=basecase()
        changes={"magic":(0,"I",0),"invalid":(4,"I",0),"version":(8,"I",2),"unit":(12,"I",32),
                 "duplicate-old":(UNIT+16,"Q",0),"duplicate-new":(UNIT+24,"Q",2),"reserved":(UNIT+8,"Q",1),
                 "beyond":(UNIT+8,"Q",2**64-1),"past-origin":(UNIT,"Q",len(old)//UNIT),
                 "missing-entry":(UNIT+24,"Q",0),"after-end":(UNIT+5*16+8,"Q",7)}
        if case in changes:
            at,fmt,v=changes[case]
            struct.pack_into("<"+fmt,cow,at,v)
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            extra=[]
            if case=="double":
                extra=[volume("snapshot1",[segment(0,4,"snapshot",'    origin = "base" cow_store = "prior" chunk_size = 8')],False)]
            paths=image(root,current,cow,kind="merge" if case.startswith("merge") else "snapshot",extra=extra)
            if case=="missing-store":
                del paths[1]
            spec=graph(paths,"base" if case=="merge-origin" else "snapshot0" if case=="private" else "prior")
            if case=="table-gap":
                spec["members"][1]["gaps"]=[dict(offset=START+UNIT+15,length=1)]
            rejected(exe,root,spec)
    print("LVM2 classic",len(cases),"invalid header, table, merge, dependency, hidden and ambiguity cases rejected",flush=True)


def multi(exe):
    old=bytearray(hashlib.shake_256(b"many-exceptions").digest(2*M))
    body=record()
    start=256*UNIT-93
    old[start:start+len(body)]=body
    current=bytes([0x44])*(260*UNIT)+old[260*UNIT:]
    cow,ref=exceptions(current,old)
    assert len(ref)==260 and ref[256]==(259,258*UNIT)
    for mode in ("ok","bad-addr","gap"):
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            if mode=="bad-addr":
                change_table=cow.copy()
                struct.pack_into("<Q",change_table,UNIT+8,258)
            else:
                change_table=cow
            paths=image(root,current,change_table)
            spec=graph(paths,"prior",length=len(old))
            if mode!="ok":
                if mode=="gap":
                    spec["members"][1]["gaps"]=[dict(offset=START+258*UNIT,length=512)]
                rejected(exe,root,spec)
                continue
            r,out=storage_job(exe,root,spec,["--driver","lucene"])
            a=r["lvm_assemblies"][0]
            compare(root,r,old,[])
            assert out==[body] and a["snapshot"]["exceptions"]==260 and a["snapshot"]["tables"]==2
            assert r["candidates"][0]["content"][1]["mapping"]["record"]==258*UNIT
    print("LVM2 classic 260 exceptions in two areas, cross-table file, reserved and unreadable area passed",flush=True)


def ext_images(root):
    path=root/"reference.ext4"
    with path.open("xb") as f:
        f.truncate(32*M)
    tool("mkfs.ext4","-q","-F","-b","4096",path)
    old=hashlib.shake_256(b"original-report").digest(9401)
    new=hashlib.shake_256(b"new-report").digest(9401)
    (root/"first").write_bytes(old)
    (root/"second").write_bytes(new)
    tool("debugfs","-w","-f","-",path,data=f"mkdir /docs\nwrite {root/'first'} /docs/report\n".encode())
    before=path.read_bytes()
    tool("debugfs","-w","-f","-",path,data=f"rm /docs/report\nwrite {root/'second'} /docs/report\n".encode())
    after=path.read_bytes()
    assert before!=after and old in before and old not in after and new in after
    return before,after,old,new


def filesystem(exe):
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        before,after,old,new=ext_images(root)
        cow,lookup=exceptions(after,before)
        paths=image(root,after,cow,dev=36*M)
        assert all("CHECK:" not in pvck(path,"headers") for path in paths.values())
        results=[]
        for name,ref,want in (("base",after,new),("prior",before,old)):
            folder=root/name
            folder.mkdir()
            r,out=storage_job(exe,folder,graph(paths,name),["--driver","ext4","--include-live","--directory","docs"])
            compare(folder,r,ref,[])
            assert out==[want],(name,r["summary"])
            item=next(x for x in r["candidates"] if x["file"]["status"]=="live" and any(y["path"]=="docs/report" for y in x["file"]["links"]))
            a=r["lvm_assemblies"][0]
            assert item["storage_version"]==a["storage_version"]==item["file"]["key"]["storage_version"]
            if name=="prior":
                assert all(p["mapping"]["kind"]=="snapshot-cow" for p in item["content"])
                assert a["snapshot"]["exceptions"]==len(lookup)
            results.append(item)
        x,y=results
        assert x["file"]["key"]["object"]==y["file"]["key"]["object"]
        assert x["id"]!=y["id"] and x["storage_version"]!=y["storage_version"]
    print("LVM2 classic ext4 same path and inode, two versions, 9401-byte originals verified separately",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    exe=Path(sys.argv[1]).resolve()
    test_basic(exe)
    damaged(exe)
    multi(exe)
    filesystem(exe)

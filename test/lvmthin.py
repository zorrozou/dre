"""Real dm-thin metadata on isolated regular files, inside generated LVM2 PVs."""
from pathlib import Path
import hashlib
import os
import re
import struct
import subprocess
import sys
import tempfile
from xml.etree import ElementTree as ET

from acceptance import record
from lvm import K,M,PE,START,DEV,group,pv,volume,stripe,segment,change,pvck
from lvmread import graph
from mdread import rejected
from mdten import compare
from storage import storage_job

PAGE=4096
META=4*M


def run(*args):
    result=subprocess.run(list(map(str,args)),timeout=20,capture_output=True)
    if result.returncode:
        raise AssertionError((args[0],result.returncode,result.stderr[-500:]))
    return result.stdout


def metadata(root,tables,blocks=64,chunk=PE):
    # Only thin-provisioning-tools writes the valid binary metadata.
    meta=root/"meta.img"
    xml=root/"mapping.xml"
    doc=ET.Element("superblock",uuid="",time="4",transaction="7",flags="0",version="2",
                   data_block_size=str(chunk//512),nr_data_blocks=str(blocks))
    for device,locations in tables.items():
        node=ET.SubElement(doc,"device",dev_id=str(device),mapped_blocks=str(len(locations)),
                           transaction="6",creation_time="0",snap_time="2")
        keys=sorted(locations)
        pos=0
        while pos<len(keys):
            start=keys[pos]
            end=pos+1
            while end<len(keys) and keys[end]==start+end-pos and locations[keys[end]]==locations[start]+end-pos:
                end+=1
            ET.SubElement(node,"range_mapping",origin_begin=str(start),data_begin=str(locations[start]),
                          length=str(end-pos),time="1")
            pos=end
    xml.write_bytes(re.sub(rb'(<device [^<>]*) />',rb'\1></device>',ET.tostring(doc)))
    with meta.open("xb") as f:
        f.truncate(META)
    run("thin_restore","-i",xml,"-o",meta)
    run("thin_check","-q",meta)
    restored={}
    for dev in ET.fromstring(run("thin_dump",meta)):
        table={}
        for el in dev:
            if el.tag=="single_mapping":
                table[int(el.get("origin_block"))]=int(el.get("data_block"))
            else:
                assert el.tag=="range_mapping"
                for j in range(int(el.get("length"))):
                    table[int(el.get("origin_begin"))+j]=int(el.get("data_begin"))+j
        restored[int(dev.get("dev_id"))]=table
    assert restored==tables
    return meta.read_bytes()


def make_lvs(volumes,data_size,external=0,chunk=PE):
    count=data_size//PE
    assert count*PE==data_size and external%PE==0
    lv=[volume("pmeta",[stripe(0,META//PE,[("pv0",0)])],False),
        volume("pdata",[stripe(0,count,[("pv1",0)])],False),
        volume("pool",[segment(0,count,"thin-pool",
            '    metadata = "pmeta"\n    pool = "pdata"\n    transaction_id = 7\n'
            f'    chunk_size = {chunk//512}\n    discards = "passdown"\n    zero_new_blocks = 1')])]
    if external:
        lv.append(volume("ext",[stripe(0,external//PE,[("pv2",0)])]).replace('["READ", "WRITE",','["READ",'))
    for name,device,size,extra in volumes:
        assert size%PE==0
        lv.append(volume(name,[segment(0,size//PE,"thin",
                    f'    thin_pool = "pool"\n    transaction_id = 6\n    device_id = {device}\n'+extra)]))
    return lv


def install(root,meta,data,volumes,*,external=None,dev=DEV,chunk=PE,modify=None):
    lvs=make_lvs(volumes,len(data),len(external or b""),chunk)
    if modify:
        lvs=modify(lvs)
    pieces=[meta,data]+([external] if external is not None else [])
    text=group(count=len(pieces),lvs=lvs,dev=dev)
    paths={}
    for j,body in enumerate(pieces):
        assert START+len(body)+PE<=dev
        f=pv(root,"member-"+str(j),j,text,dev=dev)
        change(f,START,body)
        paths[j]=f
    return paths


def expected(table,data,length,external=b"",unit=PE):
    base=bytearray(external[:length].ljust(length,b"\0"))
    zero=0
    for i in range((length+unit-1)//unit):
        start=i*unit
        stop=min(length,start+unit)
        if i in table:
            pos=table[i]*unit
            base[start:stop]=data[pos:pos+stop-start]
        else:
            zero+=max(0,stop-max(start,len(external)))
    return bytes(base),zero


def ordinary(exe):
    body=record()
    raw=bytearray(hashlib.shake_128(b"thin data").digest(64*PE))
    tables={1:{1:9,2:10,4:7},3:{4:8},9:{}}
    raw[10*PE-96:10*PE-96+len(body)]=body
    external=bytearray(hashlib.shake_128(b"external").digest(5*PE))
    external[PE-73:PE]=body[:73]
    raw[9*PE:9*PE+len(body)-73]=body[73:]
    size=6*PE
    with tempfile.TemporaryDirectory() as d:
        root=Path(d)
        meta=metadata(root,tables)
        for case in ("plain","second","empty","external","missing-external","payload-gap","no-payload","wrong-batch"):
            path=root/case
            path.mkdir()
            ext=case in ("external","missing-external")
            vols=[("home",1,size,'    external_origin = "ext"' if ext else ""),
                  ("other",3,size,""),("empty",9,size,"")]
            supplied=external if ext else None
            paths=install(path,meta,raw,vols,external=supplied)
            if case=="plain":
                assert "thin-pool" in pvck(paths[0],"metadata")
            if case=="missing-external":
                del paths[2]
            if case=="no-payload":
                del paths[1]
            which=1 if case=="second" else 2 if case=="empty" else 0
            name,device,_,_=vols[which]
            spec=graph(paths,name)
            if case=="payload-gap":
                spec["members"][1]["gaps"]=[dict(offset=START+10*PE-44,length=23)]
            if case=="wrong-batch":
                change(paths[1],START+7*PE,b"other capture")
            report,out=storage_job(exe,path,spec,["--driver","lucene","--window",509,"--allow-partial"])
            v=report["lvm_assemblies"][0]
            info=v["thin"]
            assert info["device_id"]==device and v["length"]==size
            assert info["transaction_id"]==7 and info["creation_transaction"]==6
            assert info["capture_consistency"]=="unverified" and len(info["metadata_digest"])==64
            assert info["declared_mappings"]==info["observed_mappings"]==len(tables[device])
            assert info["unknown_logical_blocks"]==info["unverified_allocations"]==0
            image,zero=expected(tables[device],raw,size,supplied or b"")
            losses=[]
            if case=="wrong-batch":
                assert info["capture_consistency"]=="unverified"
                image=image[:4*PE]+b"other capture"+image[4*PE+13:]
            elif case=="missing-external":
                losses=[(0,PE),(3*PE,4*PE)]
            elif case=="no-payload":
                losses=[(PE,3*PE),(4*PE,5*PE)]
            elif case=="payload-gap":
                losses=[(2*PE-44,2*PE-21)]
            compare(path,report,image,losses,zero=zero)
            if case in ("plain","external","wrong-batch","missing-external"):
                assert out==[body]*(2 if case=="external" else 1),case
                for item in report["candidates"]:
                    if not item.get("content"):
                        continue
                    assert item["storage_version"]==v["storage_version"]
                    for e in item["content"]:
                        step=e["mapping"]
                        if step["kind"]=="thin-data":
                            assert step["parent"]=="pdata" and step["table"]=="pmeta"
                            assert step["address"]==e["physical"]-START and step["record"]%8==0
                if case=="external":
                    assert any(p["mapping"]["kind"]=="thin-external" for a in report["candidates"] for p in a["content"])
            elif case in ("empty","second","no-payload"):
                assert not out
            else:
                assert body not in out
    print("LVM2 thin 3 devices, external origin, empty mapping, payload gaps and unverified capture passed")



def u64(a,offset):
    return struct.unpack_from("<Q",a,offset)[0]


def node(a,n):
    base=n*PAGE
    count,limit,width=struct.unpack_from("<III",a,base+16)
    return [(u64(a,base+32+8*j),base+32+limit*8+width*j) for j in range(count)]


def renew(a,n,tag=121107):
    crc=0xffffffff
    off=n*PAGE
    for byte in a[off+4:off+PAGE]:
        crc^=byte
        for _ in range(8):
            crc=(crc>>1)^(0x82f63b78 if crc&1 else 0)
    struct.pack_into("<I",a,off,crc^tag)


def corrupt(exe):
    data=hashlib.shake_128(b"allocation").digest(64*PE)
    table={1:9,2:10,4:7}
    length=6*PE
    volumes=[("home",1,length,""),("second",3,length,"")]
    with tempfile.TemporaryDirectory() as d:
        root=Path(d)
        valid=metadata(root,{1:table,3:{5:2}})
        top=u64(valid,320)
        details=u64(valid,328)
        mapping=u64(valid,dict(node(valid,top))[1])
        device=dict(node(valid,details))[1]
        index=u64(valid,80)
        bitmap=u64(valid,dict(node(valid,index))[0])
        at=dict(node(valid,mapping))[1]
        mis=[
            (0,4,"I",1), (0,32,"Q",0), (0,40,"I",1), (0,44,"I",1<<24),
            (0,48,"Q",8), (0,64,"Q",65), (0,72,"Q",65),
            (0,192,"Q",1025), (0,320,"Q",details), (0,336,"I",256),
            (0,340,"I",1), (0,352,"I",1),
            (top,top*PAGE+8,"Q",top+1), (top,top*PAGE+32,"Q",3),
            (top,dict(node(valid,top))[1],"Q",top),
            (details,device,"Q",2), (details,device+8,"Q",2),
            (details,device+16,"I",8),
            (mapping,mapping*PAGE+4,"I",3), (mapping,mapping*PAGE+24,"I",24),
            (mapping,mapping*PAGE+16,"I",260), (mapping,mapping*PAGE+20,"I",255),
            (mapping,mapping*PAGE+40,"Q",1), (mapping,mapping*PAGE+48,"Q",6),
            (mapping,at,"Q",64<<24), (mapping,at,"Q",9<<24|5),
            (index,dict(node(valid,index))[0],"Q",mapping),
        ]
        tests=[]
        for n,offset,fmt,value in mis:
            a=bytearray(valid)
            struct.pack_into("<"+fmt,a,offset,value)
            renew(a,n,160774 if n==0 else 121107)
            tests.append((a,"home",None))
        for n in [0,top,details,mapping,index]:
            a=bytearray(valid)
            a[n*PAGE+PAGE-1]^=1
            tests.append((a,"home",None))
        for name in ("pool","pmeta","pdata"):
            tests.append((valid,name,None))
        for before,after in [
            ("transaction_id = 7","transaction_id = 9"),
            ('device_id = 1','device_id = 3'),
            ('device_id = 1','device_id = 4'),
            ('device_id = 1','device_id = 1 merge = "second"'),
            ('device_id = 1','device_id = 1 external_origin = 1'),
            ('device_id = 1','device_id = 1 external_origin = "pdata"'),
            ('device_id = 1','device_id = 1 origin = "home"'),
            ('device_id = 1','device_id = 1 origin = "missing"'),
            ('chunk_size = 128','chunk_size = 256'),
            ('transaction_id = 7','transaction_id = 7 message1 { create = "home" }')]:
            tests.append((valid,"home",lambda lvs,b=before,a=after:[x.replace(b,a) for x in lvs]))
        def cycle(lvs):
            return [x.replace('device_id = 1','device_id = 1 origin = "second"').replace(
                           'device_id = 3','device_id = 3 origin = "home"') for x in lvs]
        tests.append((valid,"home",cycle))
        for j,(meta,name,modify) in enumerate(tests):
            with tempfile.TemporaryDirectory(dir=root) as case:
                path=Path(case)
                paths=install(path,meta,data,volumes,modify=modify)
                try:
                    rejected(exe,path,graph(paths,name))
                except Exception as error:
                    raise AssertionError(("thin rejection",j,name)) from error
        print("LVM2 thin",len(tests),"checksum, tree, reference, generation and geometry cases rejected")
        for mode in ("free","bitmap-crc","missing-bitmap"):
            a=bytearray(valid)
            offset=bitmap*PAGE+16+9//4
            if mode=="free":
                a[offset]&=~(3<<(2*(9%4)))
                renew(a,bitmap,240779)
            if mode=="bitmap-crc":
                a[offset]^=1
            path=root/mode
            path.mkdir()
            paths=install(path,a,data,volumes)
            spec=graph(paths)
            if mode=="missing-bitmap":
                spec["members"][0]["gaps"]=[dict(offset=START+offset,length=1)]
            report,out=storage_job(exe,path,spec,["--driver","lucene"])
            info=report["lvm_assemblies"][0]["thin"]
            blocks=[1] if mode=="free" else sorted(table)
            assert info["unverified_allocations"]==len(blocks)
            expected_data,zero=expected(table,data,length)
            compare(path,report,expected_data,[(j*PE,(j+1)*PE) for j in blocks],zero=zero)
            assert all(e["mapping"]["kind"]=="thin-unverified" for e in report["coverage"]["evidence"])
    print("LVM2 thin free block, missing allocation bitmap and damaged bitmap isolated")



def deep(exe):
    tables={i:{} for i in range(1,265)}
    table=tables[259]={2*i+1:(i*89)%600 for i in range(600)}
    length=1201*PE
    with tempfile.TemporaryDirectory() as d:
        root=Path(d)
        valid=metadata(root,tables,600)
        top=node(valid,u64(valid,320))
        end_page=u64(valid,top[-1][1])
        assert len(top)>1 and top[-1][0]<=259
        target=u64(valid,dict(node(valid,end_page))[259])
        pointers=node(valid,target)
        assert len(pointers)>=3
        left,right=pointers[1][0],pointers[2][0]
        middle=u64(valid,pointers[1][1])
        data=hashlib.shake_128(b"dispersed").digest(600*PE)
        body=record()
        for n in (3,left,1199):
            offset=table[n]*PE+9
            data=data[:offset]+body+data[offset+len(body):]
        external=hashlib.shake_128(b"backing").digest(length)
        for mode in ("complete","hole","bad-page","external","other-index","root"):
            with tempfile.TemporaryDirectory(dir=root) as sub:
                path=Path(sub)
                meta=bytearray(valid)
                if mode=="bad-page":
                    meta[middle*PAGE+77]^=128
                ext=external if mode=="external" else None
                vols=[("home",259,length,'    external_origin = "ext"' if ext else "")]
                paths=install(path,meta,data,vols,external=ext,dev=80*M)
                spec=graph(paths,length=length)
                if mode in ("hole","external","other-index","root"):
                    n={"other-index":u64(valid,top[0][1]),"root":target}.get(mode,middle)
                    spec["members"][0]["gaps"]=[dict(offset=START+n*PAGE+87,length=1)]
                if mode=="root":
                    rejected(exe,path,spec)
                    continue
                report,out=storage_job(exe,path,spec,["--driver","lucene","--window",65521])
                info=report["lvm_assemblies"][0]["thin"]
                gap=mode not in ("complete","other-index")
                assert info["unknown_logical_blocks"]==(right-left if gap else 0)
                assert info["observed_mappings"]==600-(sum(left<=k<right for k in table) if gap else 0)
                image,zero=expected(table,data,length,ext or b"")
                if gap and not ext:
                    zero-=PE*sum(k not in table for k in range(left,right))
                compare(path,report,image,[(left*PE,right*PE)] if gap else [],zero=zero)
                assert out==[body]*(2 if gap else 3),(mode,len(out))
                if gap:
                    assert report["coverage"]["missing"]==(right-left)*PE
                    for e in report["coverage"]["evidence"]:
                        assert e["mapping"]["kind"]=="thin-unknown"
                        assert e["mapping"]["record"]==middle*PAGE
    print("LVM2 thin 264 devices, 600 mappings, bounded bad page",left,right,"and outer files passed")


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    exe=Path(sys.argv[1]).resolve()
    ordinary(exe)
    corrupt(exe)
    deep(exe)

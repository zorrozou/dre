"""Ext4 files in four real thin mapping trees. All backing images are ordinary files."""
from pathlib import Path
import hashlib
import json
from acceptance import cli
import os
import tempfile
import sys

from ext4 import tool
from lvm import PE,M,START,change
from lvmthin import metadata,install
from lvmread import graph
from storage import storage_job
from mdten import compare


def branches(root):
    disk=root/"root.ext4"
    with disk.open("xb") as f:
        f.truncate(32*M)
    tool("mkfs.ext4","-q","-F","-b","4096",disk)
    length=3*PE+6117
    old=hashlib.shake_128(b"earlier version").digest(length)
    newer=hashlib.shake_128(b"later version").digest(length)
    (root/"before").write_bytes(old)
    (root/"later").write_bytes(newer)
    tool("debugfs","-w","-f","-",disk,data=f"mkdir /docs\nwrite {root/'before'} /docs/report\n".encode())
    before=disk.read_bytes()
    tool("debugfs","-w","-f","-",disk,data=b"rm /docs/report\n")
    removed=disk.read_bytes()
    tool("debugfs","-w","-f","-",disk,data=f"write {root/'later'} /docs/report\n".encode())
    newer_image=disk.read_bytes()
    start=before.index(old)
    assert removed.index(old)==start and old not in newer_image and newer in newer_image
    lost=(start+PE-1)//PE+1
    clipped=removed[:lost*PE]+bytes(PE)+removed[(lost+1)*PE:]
    return [clipped,before,newer_image,removed],lost,lost*PE-start,old,newer


def pool(images,omit):
    table={}
    chunks={}
    for n,image in enumerate(images,1):
        assert len(image)%PE==0
        table[n]={}
        for k in range(len(image)//PE):
            if k in omit.get(n,()):
                continue
            a=image[k*PE:(k+1)*PE]
            table[n][k]=chunks.setdefault((k,a),len(chunks))
    return table,b"".join(a for k,a in chunks)


def fixture(root,external=False):
    images,lost,relative,old,new=branches(root)
    table,raw=pool(images,{1:[lost]})
    meta=metadata(root,table,len(raw)//PE)
    names=["home","prior","next","retained"]
    vols=[(name,d,len(images[0]),'    origin = "home"' if d>1 else "") for d,name in enumerate(names,1)]
    if external:
        vols=[(n,d,s,extra+'\n    external_origin = "ext"') for n,d,s,extra in vols]
    paths=install(root,meta,raw,vols,dev=40*M,external=images[2] if external else None)
    return paths,images,lost,relative,old,new,table


def fragments(report,parts,old,start,mode):
    assert old not in parts
    full=bytearray(len(old))
    present=bytearray(len(old))
    for row,part in zip(report.get("receipts",[]),parts):
        at=row["logical"]["offset"]
        assert not any(present[at:at+len(part)])
        full[at:at+len(part)]=part
        present[at:at+len(part)]=b"y"*len(part)
    assert present==b"y"*start+bytes(PE)+b"y"*(len(old)-start-PE)
    assert full==old[:start]+bytes(PE)+old[start+PE:]
    item=report["candidates"][0]
    assert item["readable"]==len(old)-PE and item["grade"]=="partial"
    assert any(e["check"]=="allocation-history" for e in item["evidence"])
    holes=[p for p in item["content"] if p["state"]=="missing"]
    assert len(holes)==1 and holes[0]["offset"]==start and holes[0]["length"]==PE
    assert holes[0]["mapping"]["kind"]==mode and holes[0]["mapping"]["current_only"]


def test_versions(exe):
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        paths,images,lost,start,old,new,tables=fixture(root)
        seen=[]
        cases=["home","prior","next","retained"]
        for j,lv in enumerate(cases):
            job=root/("job-"+lv)
            job.mkdir()
            opts=["--driver","ext4","--allow-partial"]
            if lv in ("prior","next"):
                opts+=["--include-live","--directory","docs"]
            report,parts=storage_job(exe,job,graph(paths,lv),opts)
            compare(job,report,images[j],[],zero=PE if lv=="home" else 0)
            a=report["lvm_assemblies"][0]
            info=a["thin"]
            assert info["device_id"]==j+1 and info.get("origin","")==("home" if j else "")
            item=report["candidates"][0]
            assert item["storage_version"]==item["file"]["key"]["storage_version"]==a["storage_version"]
            seen.append(item)
            if lv=="home":
                fragments(report,parts,old,start,"thin-zero")
            else:
                assert parts==[new if lv=="next" else old]
                assert item["grade"]=="mapped" and item["readable"]==len(old)
                assert item["file"]["status"]==("deleted" if lv=="retained" else "live")
                if lv!="retained":
                    assert any(link["path"]=="docs/report" for link in item["file"]["links"])
        assert len({a["id"] for a in seen})==len({a["storage_version"] for a in seen})==4
        assert len({a["file"]["key"]["object"] for a in seen})==1
        shared=[k for k in tables[1] if len({t[k] for t in tables.values()})==1]
        assert len(shared)>450 and tables[2][lost]!=tables[3][lost]
        for lv,extra in (("home",[]),("prior",["--include-live","--directory","docs2"])):
            job=root/("limited-"+lv)
            job.mkdir()
            report,out=storage_job(exe,job,graph(paths,lv),["--driver","ext4",*extra])
            assert not out
            assert all(x["disposition"]=="withheld" for x in report["candidates"])
        # Change metadata to select a different set of mappings, keep VG, LV
        # and filesystem identifiers. The earlier report remains readable.
        job=root/"job-prior"
        plan=json.loads((job/"plan.json").read_text())
        key=plan["id"]
        query=["query","--work",job/"work","--job",key]
        before=cli(exe,*query)
        after=root/"different"
        after.mkdir()
        tables[2]=tables[3]
        count=max(max(table.values()) for table in tables.values())+1
        newmeta=metadata(after,tables,count)
        change(paths[0],START,newmeta)
        cli(exe,"resume","--plan",job/"plan.json","--approve",key,fail=True)
        assert cli(exe,*query)==before
        fresh,out=storage_job(exe,after,graph(paths,"prior"),["--driver","ext4","--include-live","--directory","docs"])
        assert out==[new]
        assert fresh["lvm_assemblies"][0]["storage_version"]!=before["lvm_assemblies"][0]["storage_version"]
        assert fresh["candidates"][0]["id"]!=before["candidates"][0]["id"]
        print("LVM2 thin ext4",len(shared),"shared blocks, one inode, 4 views, changed mapping replay refused")
        print("LVM2 thin discard",len(old),"original,",len(old)-PE,"historical bytes delivered,",PE,"withheld")
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        paths,images,lost,start,old,new,_=fixture(root,True)
        report,parts=storage_job(exe,root,graph(paths,"home"),["--driver","ext4","--allow-partial"])
        ref=images[0][:lost*PE]+images[2][lost*PE:(lost+1)*PE]+images[0][(lost+1)*PE:]
        compare(root,report,ref,[])
        fragments(report,parts,old,start,"thin-external")
        print("LVM2 thin external origin correct for current reads, withheld for historical data")


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    test_versions(Path(sys.argv[1]).resolve())

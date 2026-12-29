"""S34/S42/S44. Two persistent snapshots, a reused inode and physical limits."""
from copy import deepcopy
from hashlib import shake_256
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from ext4 import tool
from fsranges import fingerprint
from lvm import M,PE,START,change,group,pv,segment,stripe,volume
from lvmread import graph
from lvmsnapshot import exceptions
from mdten import compare
from restart import Job
from thin_scope import observed,review,subtract
from trace_files import containers
from trace_reads import complete_copy,IncompleteTrace,trace
from versions import versions
from xfsdevices import require_lab

NAMES=("base","prior","later")
LINKS={"docs/report","docs/alias2","shared/alias"}


def linked(root):
    """Remove the names and write back both independent files in each view."""
    disk=root/"ext4"
    with disk.open("xb") as f:f.truncate(32*M)
    tool("mkfs.ext4","-q","-F","-b","4096",disk)
    other=shake_256(b"outside").digest(2*PE+79)
    (root/"other").write_bytes(other)
    init=f"""mkdir /docs
mkdir /docs2
mkdir /shared
write {root/'other'} /docs2/report
"""
    tool("debugfs","-w","-f","-",disk,data=init.encode())
    files={}
    # First and last spans differ. The middle survives in the origin.
    shared=shake_256(b"unchanged").digest(2*PE)
    for name in ("prior","later","base"):
        different=shake_256(name.encode()).digest(2*PE+73)
        body=different[:PE]+shared+different[PE:]
        (root/"file").write_bytes(body)
        script=""
        if files:
            script="rm /docs/report\nrm /docs/alias2\nrm /shared/alias\nrm /docs/twin\n"
        script+=f"""write {root/'file'} /docs/report
ln /docs/report /shared/alias
ln /docs/report /docs/alias2
sif /docs/report links_count 3
write {root/'file'} /docs/twin
"""
        tool("debugfs","-w","-f","-",disk,data=script.encode())
        data=disk.read_bytes()
        assert data.count(body)==2 and data.count(other)==1
        first=data.index(body)
        info=tool("debugfs","-R","blocks /docs/report",disk)
        assert int(info.split()[0])*4096==first
        files[name]=(data,body,first)
    assert len({f[2] for f in files.values()})==1
    return files,other


def fixture(root,unit):
    views,other=linked(root)
    current=views["base"][0]
    lvs=[volume("base",[stripe(0,len(current)//PE,[("pv0",0)])])]
    stores={}
    offset=PE
    for i,name in enumerate(NAMES[1:]):
        data,table=exceptions(current,views[name][0],unit)
        fields=f'    origin = "base" cow_store = "{name}" chunk_size = {unit//512}'
        relation=segment(0,len(current)//PE,"snapshot",fields)
        lvs.append(volume(name,[stripe(0,len(data)//PE,[("pv1",offset//PE)])],False))
        lvs.append(volume("snapshot"+str(i),[relation],False))
        stores[name]=(START+offset,data,table)
        offset+=len(data)+PE
    meta=group(lvs=lvs,dev=36*M)
    paths={i:pv(root,"pv"+str(i),i,meta,dev=36*M) for i in range(2)}
    change(paths[0],START,current)
    for start,data,_ in stores.values():change(paths[1],start,data)
    return paths,views,other,stores,unit


def constrain(limits,spec,stores,name,unit,length):
    """Exclude the other store, header padding and all superseded chunks."""
    src,log=limits
    off0,off1=[m["read"]["offset"] for m in spec["members"]]
    end0=off0+spec["members"][0]["read"]["length"]
    end1=off1+spec["members"][1]["read"]["length"]
    limits[src]=subtract(limits[src],off0+START+length,end0)
    if name=="base":
        limits[log]=subtract(limits[log],off1+START,end1)
        return 0
    start,_,table=stores[name]
    for old in table:
        at=off0+START+old*unit
        limits[src]=subtract(limits[src],at,at+unit)
    pos=off1+start
    last=max(x[0] for x in table.values())
    limits[log]=subtract(limits[log],off1+START,pos)
    limits[log]=subtract(limits[log],pos+16,pos+unit)
    limits[log]=subtract(limits[log],pos+(last+1)*unit,end1)
    return len(table)


def gap(name,mode,first,stores,unit):
    if mode=="meta":
        start=stores[name][0]
        return {"disk1":[(start+unit+15,1)]},[]
    if mode not in ("write","shared"):return {},[]
    at=first+(2*PE if mode=="shared" else 0)+17
    block,within=divmod(at,unit)
    assert within+73<=unit
    if name!="base":
        start,_,table=stores[name]
        assert (block in table)==(mode=="write")
        if block in table:
            return {"disk1":[(start+table[block][0]*unit+within,73)]},[(at,at+73)]
    return {"disk0":[(START+at,73)]},[(at,at+73)]


def check_mapping(item,spec,name,first,stores,unit):
    cursor=0
    for x in item["content"]:
        assert x["offset"]==cursor and x["length"]>0 and x["state"] in ("data","missing")
        at=first+cursor
        address=at
        start=START
        source=0
        if name!="base":
            cow,_,table=stores[name]
            block,inner=divmod(at,unit)
            step=dict(kind="snapshot-origin",parent="base",logical=at,address=at,view="target")
            last=(at+x["length"]-1)//unit
            if block in table:
                assert last==block
                loc,record=table[block]
                source=1
                start=cow
                address=loc*unit+inner
                step.update(kind="snapshot-cow",parent=name,address=address,table=name,record=record)
            else:
                assert all(k not in table for k in range(block,last+1))
            assert x["mapping"]==step
        else:assert "mapping" not in x
        member=spec["members"][source]
        assert x["source_id"]==member["id"]
        pos=member["read"]["offset"]+start
        assert x["physical"]==pos+address
        cursor+=x["length"]
    assert cursor==item["region"]["length"]


def mismatch(job,spec,plan,p,opts,name,limits):
    other=deepcopy(spec)
    other["views"][0]["lvm"]["lv"]=NAMES[(NAMES.index(name)+1)%3]
    path=job.root/"different.json"
    path.write_text(json.dumps(other))
    alt=cli(job.exe,"plan","--storage",path,"--output",job.out,"--work",job.work,*opts)
    assert alt["id"]!=p["id"]
    root=job.root/"mismatch"
    root.mkdir()
    result=trace(job.exe,root,plan,alt["id"],list(limits))
    assert result.returncode==1 and not result.stdout
    total,calls,detached=observed(root,limits)
    assert not list(job.out.iterdir()) and not list(job.work.iterdir())
    if detached:raise IncompleteTrace
    assert total==calls==0
    print("SN02d wrong-view",name,total,calls,flush=True)


def trial(exe,root,case,name,mode,previous=None):
    paths,files,other,stores,unit=case
    image,body,first=files[name]
    holes,lost=gap(name,mode,first,stores,unit)
    spec,limits=containers(root,graph(paths,name),holes)
    before=fingerprint(spec)
    entries=constrain(limits,spec,stores,name,unit,len(image))
    opts=["--driver","ext4","--include-live","--directory","shared" if mode=="alias" else "docs"]
    if mode=="outside":opts+=["--match-sha256",digest(other)]
    if lost:opts.append("--allow-partial")
    if mode=="preview":opts+=["--report-only","--preview-budget","256"]
    job=Job(exe,None,root/"job",spec,())
    p=job.plan(*opts)
    plan=job.root/(p["id"]+".json")
    if mode=="clean":mismatch(job,spec,plan,p,opts,name,limits)
    result=trace(exe,root,plan,p["id"],list(limits))
    total,calls,detached=observed(root,limits)
    assert total>0 and calls>0
    if mode=="meta":
        assert result.returncode==1 and b"snapshot " in result.stderr,result.stderr[:170]
        assert not result.stdout and not list(job.out.iterdir()) and fingerprint(spec)==before
        if detached:raise IncompleteTrace
        print("SN02d table",name,unit,total,calls,flush=True)
        return
    assert result.returncode==0,result.stderr[:180]
    report=job.report(p)
    assert report["summary"]==json.loads(result.stdout)
    assert report["summary"]["read_bytes"]==total
    assembly,=report["lvm_assemblies"]
    assert assembly["lv"]==name
    if previous and mode in ("clean","shared","write","alias","outside"):
        earlier=Job(previous,None,root/"prior",spec,())
        old=earlier.plan(*opts)
        check=trace(previous,earlier.root,earlier.root/(old["id"]+".json"),old["id"],list(limits))
        assert check.returncode==0,check.stderr[:147]
        back=earlier.report(old)
        amount,reads,partial=observed(earlier.root,limits)
        if partial:raise IncompleteTrace
        compare(earlier.root,back,image,lost)
        assert amount==total==back["summary"]["read_bytes"]
        for field in ("candidates","receipts","coverage","filesystems","lvm_assemblies","attachments"):
            assert back.get(field)==report.get(field),field
        assert earlier.files(old,back)==job.files(p,report)
        print("LV03a compared",name,unit,mode,amount,reads,total,calls,flush=True)
        if name=="base":assert reads==calls
        else:assert 0<calls<reads
    if name=="base":
        assert "snapshot" not in assembly
    else:
        proof=assembly["snapshot"]
        assert proof["origin"]=="base" and proof["store"]==name and proof["exceptions"]==entries>0
    compare(job.root,report,image,lost)
    items=report["candidates"]
    assert len(items)==3
    by={alias["path"]:item for item in items for alias in item["file"]["links"] if alias["proven"]}
    assert set(by)==LINKS|{"docs/twin","docs2/report"}
    active,twin,blocked=by["docs/report"],by["docs/twin"],by["docs2/report"]
    assert all(by[x] is active for x in LINKS)
    assert len({x["file"]["key"]["object"] for x in items})==3
    assert all(x["storage_version"]==assembly["storage_version"] for x in items)
    assert blocked["disposition"]=="withheld"
    if name!="base":
        kinds={x["mapping"]["kind"] for x in active["content"] if x["state"]=="data"}
        assert kinds=={"snapshot-origin","snapshot-cow"},kinds
    check_mapping(active,spec,name,first,stores,unit)
    check_mapping(twin,spec,name,image.rindex(body),stores,unit)
    parts=job.files(p,report)
    rows=report.get("receipts") or []
    assert all(r["candidate_id"]!=blocked["id"] for r in rows)
    assert report["summary"]["status"]==("partial" if lost or mode=="outside" else "completed")
    def lookup(x):
        return versions(exe,job.work,[p["id"]],[],"--object",x["file"]["key"]["object"])
    assert lookup(blocked)["rows"]==0
    if mode=="preview":
        assert not parts
        stats=review(job,p,active,blocked,body,limits,label="SN02d")
        print("SN02d preview",name,unit,*stats,128,flush=True)
    elif mode=="outside":
        assert not parts and all(x["disposition"]=="withheld" for x in items)
    elif lost:
        # A known identical file is a separate object, never a source of repair.
        offset=lost[0][0]-first
        got={x["id"]:[] for x in (active,twin)}
        for r,part in zip(rows,parts,strict=True):
            got[r["candidate_id"]].append((r["logical"]["offset"],part))
        assert got[twin["id"]]==[(0,body)]
        ranges=sorted(got[active["id"]])
        assert all(part and part==body[k:k+len(part)] for k,part in ranges)
        delivered=[(k,len(part)) for k,part in ranges]
        assert delivered==[(x["offset"],x["length"]) for x in active["content"] if x["state"]=="data"]
        missing=[(x["offset"],x["length"]) for x in active["content"] if x["state"]=="missing"]
        assert missing==[(offset,73)]
        assert len(ranges)>=2 and sum(n for _,n in delivered)==len(body)-73
        cursor=0
        for start,n in delivered:
            if cursor==offset:cursor+=73
            assert start==cursor
            cursor+=n
        assert cursor==len(body)
        assert active["grade"]=="partial" and active["readable"]==len(body)-73
        x,=lookup(active)["items"]
        assert not x["delivery"]["whole"] and "sha256" not in x and "content_group" not in x
        assert lookup(twin)["items"][0]["sha256"]==digest(body)
    else:
        expected={"shared/alias"} if mode=="alias" else {"docs/report","docs/alias2"}
        permitted=[active] if mode=="alias" else [active,twin]
        assert parts==[body]*len(permitted)
        assert {r["candidate_id"] for r in rows}=={x["id"] for x in permitted}
        job.call("resume",p)
        again=job.report(p)
        assert again["receipts"]==rows and job.files(p,again)==parts
        a,=lookup(active)["items"]
        assert set(a["paths"])==expected and a["sha256"]==digest(body)
        unseen=LINKS-expected|{"docs2/report"}
        if mode=="alias":
            assert lookup(twin)["rows"]==0
            unseen.add("docs/twin")
        else:
            match=versions(exe,job.work,[p["id"]],sorted(expected|{"docs/twin"}))
            assert match["rows"]==match["whole"]==2 and match["contents"]==1
            assert len({x["content_group"] for x in match["items"]})==1
            assert match.get("snapshot_live",0)==(0 if name=="base" else 2)
        assert versions(exe,job.work,[p["id"]],sorted(unseen))["rows"]==0
    assert fingerprint(spec)==before
    if detached:raise IncompleteTrace
    print("SN02d traced",name,unit,mode,total,calls,entries,len(parts),sum(map(len,parts)),flush=True)
    return active["id"],active["file"]["key"]["object"],assembly["storage_version"],digest(body)


def main(exe,previous=None):
    for unit in (PE,4096):
        with TemporaryDirectory() as td:
            root=Path(td).resolve()
            case=fixture(root,unit)
            spec=graph(case[0],"base")
            original=fingerprint(spec)
            seen=[]
            for name in NAMES:
                for mode in ("clean","alias","write","shared","preview","outside","meta"):
                    if name=="base" and mode=="meta":continue
                    def run():
                        with TemporaryDirectory(dir=root) as temp:
                            return trial(exe,Path(temp),case,name,mode,previous)
                    item=complete_copy(run)
                    if mode=="clean":seen.append(item)
                    if mode=="alias":assert item==seen[-1]
            assert fingerprint(spec)==original
            assert [len(set(c)) for c in zip(*seen,strict=True)]==[3,1,3,3]
            print("SN02d views",unit,3,1,3,3,flush=True)


if __name__=="__main__":
    require_lab()
    # Keep this tracing fixture and its children on one available CPU.
    # Multi-worker and race checks run separately without this affinity.
    available=sorted(os.sched_getaffinity(0))
    os.sched_setaffinity(0,{available[os.getpid()%len(available)]})
    import argparse
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    args=parser.parse_args()
    main(args.exe.resolve(strict=True),args.previous)

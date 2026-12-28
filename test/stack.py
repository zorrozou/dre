"""Independent file bytes vs degraded MD -> LVM -> thin snapshot -> drivers."""
from pathlib import Path
import os
import json
import copy
import base64
import subprocess
import sys
import tempfile

from acceptance import record
from ext4 import kernel_image
from lvm import M,PE,START,group,pv,change,stripe,volume
from lvmthin import metadata,make_lvs,META
from md import START as MD_START
from mdread import graph as mdgraph
from mdten import compare
from parity import encode,fingerprint
from storage import storage_job

REPORT=b"DRE-kernel-data\n"*8192+b"EndOfRecord"
DAMAGE=73


def combine(base,name,length):
    link=dict(id="selected",kind="lvm2",inputs=[base["target"]],length=length,lvm=dict(lv=name))
    return dict(members=base["members"],views=[link]+base["views"],target="selected")


def compact(root,image,at):
    # Omit only genuinely zero units. One modified block in the active
    # branch distinguishes it from the selected snapshot, including when
    # the LV's virtual size is much larger than all physical inputs.
    assert len(image)%PE==0
    raw=bytearray()
    table={}
    for j in range(len(image)//PE):
        chunk=image[j*PE:(j+1)*PE]
        if chunk!=bytes(PE):
            table[j]=len(raw)//PE
            raw.extend(chunk)
    key=at//PE
    current=dict(table)
    current[key]=len(raw)//PE
    changed=bytearray(image[key*PE:(key+1)*PE])
    changed[at%PE]^=1
    raw.extend(changed)
    meta=metadata(root,{1:current,2:table},len(raw)//PE)
    vols=[("home",1,len(image),""),("prior",2,len(image),'    origin = "home"')]
    lvs=make_lvs(vols,len(raw))
    lvs[1]=volume("pdata",[stripe(0,len(raw)//PE,[("pv0",META//PE)])],False)
    size=(START+META+len(raw)+3*PE-1)//(2*PE)*(2*PE)
    path=pv(root,"pv.img",0,group(count=1,lvs=lvs,dev=size),dev=size)
    change(path,START,meta)
    change(path,START+META,raw)
    return path.read_bytes(),table


def signature(report):
    result=[]
    for c in report["candidates"]:
        f=c.get("file",{})
        k=dict(f.get("key",{}))
        k.pop("storage_version",None)
        result.append((c["driver"],k,f.get("status"),f.get("links"),c["grade"],
                       c["disposition"],c["readable"],c.get("version")))
    return result


def identity(exe,root,image,opts,want):
    path=root/"flat"
    path.mkdir()
    f=path/"disk.img"
    f.write_bytes(image)
    f.chmod(0o400)
    direct=dict(members=[dict(id="original",path=str(f))],views=[],target="original")
    report,out=storage_job(exe,path,direct,opts,replay=False)
    fingerprint(path,report,image)
    assert sorted(out)==sorted(want)
    return signature(report)


def check_trace(report,table,missing):
    seen=0
    for x in report["candidates"]:
        for part in x.get("content") or []:
            step=part["mapping"]
            assert step["kind"]=="thin-data" and step["parent"]=="pdata" and step["table"]=="pmeta"
            assert step["record"]%8==0 and 0<step["record"]<META
            address=table[step["logical"]//PE]*PE+step["logical"]%PE
            assert step["address"]==address
            absolute=START+META+address
            wanted=(absolute//PE)%2
            pos=MD_START+(absolute//(2*PE))*PE+absolute%PE
            if wanted==missing:
                seen+=1
                stamp=part["derivation"]["stripe"]
                assert stamp==dict(logical=absolute,number=absolute//(2*PE),data_columns=2,chunk=PE)
                inputs=part["derivation"]["inputs"]
                assert len(inputs)==3 and inputs[wanted]["role"]=="target"
                assert inputs[wanted]["state"]=="missing"
                assert inputs[2]["role"]=="p"
                for i in (1-wanted,2):
                    if inputs[i]["state"]=="data":
                        assert inputs[i]["source_id"]==f"leaf{i}" and inputs[i]["physical"]==pos
                assert part["state"] in ("rebuilt","missing")
            else:
                assert part["state"]=="data" and part["source_id"]==f"leaf{wanted}"
                assert part["physical"]==pos
    assert seen>0



def trace(exe,spec,inj,damage,table,slot):
    # Supply data over a pipe to an external Go consumer, no paths in payload.
    members=[dict(ID=m["id"],Data=base64.b64encode(Path(m["path"]).read_bytes()).decode(),
                  Gaps=m.get("gaps",[])) for m in spec["members"]]
    start=PE-61
    end=inj+101
    query=dict(Members=members,Views=copy.deepcopy(spec["views"]),Target=spec["target"],
               Span=dict(offset=start,length=end-start))
    query["Views"][0]["length"]=0
    b=subprocess.run([exe],input=json.dumps(query).encode(),stdout=subprocess.PIPE,
                     timeout=20,check=True)
    result=json.loads(b.stdout)
    n=DAMAGE if damage else 0
    assert result["missing"]==n and result["rebuilt"]==end-PE-n and result["direct"]==61,result
    assert len(result["evidence"])==(4 if damage else 2)
    check_trace({"candidates":[dict(content=result["evidence"])]},table,slot)
    for e in result["evidence"]:
        a=e["mapping"]
        assert a["logical"]==e["offset"]
        col=a["next"]
        assert col["kind"]=="section" and col["parent"]=="array"
        assert col["logical"]==a["address"] and col["address"]==START+META+a["address"]
        if e["state"]=="data":
            assert col["next"]["parent"]==e["source_id"] and col["next"]["address"]==e["physical"]
        else:
            proof=e["derivation"]
            assert proof["stripe"]["logical"]==col["address"]
            for ref in proof["inputs"]:
                edge=ref["mapping"]
                assert edge["logical"]==col["address"] and edge["view"]=="array"
                if ref["state"]=="data":
                    assert edge["parent"]==ref["source_id"] and edge["address"]==ref["physical"]


def thin_stack(exe,kind):
    with tempfile.TemporaryDirectory() as d:
        root=Path(d)
        if kind=="lucene":
            image=(b"U"*(PE-139)+record()).ljust(4*PE,b"|")
        else:
            image=kernel_image("xfs-join" if kind=="xfs" else kind)
        body=record() if kind in ("lucene","xfs") else REPORT
        expected=[body] if body!=REPORT else [body,b"",b"abc"]
        at=image.index(body)
        inj=at+911
        assert inj%PE+DAMAGE<=PE
        opts=["--driver",kind,"--window",65521]
        if kind=="xfs":
            opts+=["--driver","lucene"]
        baseline=identity(exe,root,image,opts,expected)
        disk,table=compact(root,image,inj)
        blocks=encode(disk,5,5,3,PE)
        absolute=START+META+table[inj//PE]*PE+inj%PE
        slot=(absolute//PE)%2
        physical=(absolute//(2*PE))*PE+absolute%PE
        known_zero=len(image)-len(table)*PE
        rebuilt=PE*sum(x%2==slot for x in table.values())
        if kind=="lucene":
            probe=root/"traceprobe"
            subprocess.run(["go","build","-trimpath","-o",probe,"./test/traceprobe"],
                           check=True,env={**os.environ,"CGO_ENABLED":"0","GOPROXY":"off","GOTOOLCHAIN":"local"})
        for damage in (False,True):
            folder=root/("extra-gap" if damage else "degraded")
            folder.mkdir()
            holes={2:[(physical,DAMAGE)]} if damage else None
            base=mdgraph(folder,blocks,len(disk),level=5,layout=5,unit=PE,absent=(slot,),holes=holes)
            spec=combine(base,"prior",len(image))
            r,out=storage_job(exe,folder,spec,opts)
            from blockstack import verify
            verify(exe,"thin-"+kind+("-gap" if damage else ""),spec,opts,r)
            a=r["lvm_assemblies"][0]
            assert a["thin"]["device_id"]==2 and a["thin"]["origin"]=="home"
            assert all(x["storage_version"]==a["storage_version"] for x in r["candidates"])
            n=DAMAGE if damage else 0
            compare(folder,r,image,[(inj,inj+n)] if damage else [],rebuilt=rebuilt-n,zero=known_zero)
            check_trace(r,table,slot)
            if kind=="lucene":
                trace(probe,spec,inj,damage,table,slot)
            if not damage:
                assert sorted(out)==sorted(expected)
                assert signature(r)==baseline,(signature(r),baseline)
                if kind=="xfs":
                    assert r["summary"]["correlated_pairs"]==1
                    assert r["summary"]["coalesced_deliveries"]==1
            else:
                assert sorted(out)==sorted(x for x in expected if x!=body)
                failures=[x for x in r["candidates"] if x["grade"]=="partial"]
                assert failures and all(x["readable"]==len(body)-n for x in failures)
                for item in failures:
                    gaps=[p for p in item["content"] if p["state"]=="missing"]
                    assert len(gaps)==1 and gaps[0]["length"]==n
                    assert gaps[0]["mapping"]["logical"]==inj
                    assert gaps[0]["derivation"]["inputs"][2]["state"]=="missing"
        print("IT03",kind,"bytes",len(image),"rebuilt",rebuilt,"known-zero",known_zero,
              "isolated 73 missing, direct comparison and physical contributions passed",flush=True)



def linear_xfs(exe):
    # S24 independent of dm-thin: one linear LV, rotated left-symmetric P.
    with tempfile.TemporaryDirectory() as d:
        root=Path(d)
        image=kernel_image("xfs")
        opt=["--driver","xfs"]
        expected=[REPORT,b"abc",b""]
        original=identity(exe,root,image,opt,expected)
        size=len(image)+2*M
        lv=volume("files",[stripe(0,len(image)//PE,[("pv0",0)])])
        path=pv(root,"linear.img",0,group(count=1,lvs=[lv],dev=size),dev=size)
        change(path,START,image)
        unit=2*PE
        blocks=encode(path.read_bytes(),5,2,3,unit)
        # Two data chunks per row. Parity moves left, data starts after P.
        def owner(pos):
            number=(pos+START)//unit
            return (number%2-number//2)%3
        at=image.index(REPORT)
        missing=owner(at)
        affected=sum(unit for j in range(0,len(image),unit) if owner(j)==missing)
        for absent in ((),(missing,)):
            folder=root/("one-down" if absent else "full")
            folder.mkdir()
            base=mdgraph(folder,blocks,size,level=5,layout=2,unit=unit,absent=absent,span=len(blocks[0])+2*M)
            report,got=storage_job(exe,folder,combine(base,"files",len(image)),opt,replay=False)
            compare(folder,report,image,[],rebuilt=affected if absent else 0)
            assert sorted(got)==sorted(expected) and signature(report)==original
            item=next(x for x in report["candidates"] if x["readable"]==len(REPORT))
            assert {link["path"] for link in item["file"]["links"]}=={"project/report.txt","project/report-link","project/renamed"}
            assert item["version"].startswith("xlog-")
            first=item["content"][0]
            if absent:
                assert first["state"]=="rebuilt"
                assert first["derivation"]["inputs"][missing]["role"]=="target"
            else:
                assert first["source_id"]=="leaf"+str(missing)
            shared=next(x for x in report["candidates"] if x["grade"]=="partial")
            assert shared["readable"]==2*M
            assert [(p["offset"],p["length"]) for p in shared["content"] if p["state"]=="missing"]==[(M,M)]
        print("IT02 S24 rotating RAID5 -> LVM -> XFS",len(image),"bytes,",affected,
              "rebuilt, original aliases, history and reflink conflict preserved",flush=True)


def raid6_ntfs(exe):
    from ntfs import layout
    with tempfile.TemporaryDirectory() as d:
        root=Path(d)
        image=kernel_image("ntfs")
        unit=4096
        at=image.index(REPORT)
        p=(at//(2*unit)+2)*unit+219
        pos=(p//unit)*2*unit+p%unit
        expected=[REPORT,b"abc",b""]
        def raid(folder,source,opts,loss=False):
            folder.mkdir()
            cells=encode(source,6,5,4,unit)
            holes={2:[(p,DAMAGE)]} if loss else None
            spec=mdgraph(folder,cells,len(source),level=6,layout=5,unit=unit,absent=(0,1),holes=holes,
                         span=len(cells[0])+2*M)
            r,out=storage_job(exe,folder,spec,opts,replay=False)
            from blockstack import verify
            label=folder.parent.name if folder.name=="members" else folder.name
            verify(exe,"raid6-"+label,spec,opts,r)
            gaps=[(pos,pos+DAMAGE),(pos+unit,pos+unit+DAMAGE)] if loss else []
            compare(folder,r,source,gaps,rebuilt=len(source)-(2*DAMAGE if loss else 0))
            return r,out
        for mode in ("single","joint"):
            folder=root/mode
            folder.mkdir()
            opts=["--driver","ntfs"]
            if mode=="joint":
                opts+=["--driver","lucene"]
            original=identity(exe,folder,image,opts,expected)
            r,out=raid(folder/"members",image,opts)
            assert sorted(out)==sorted(expected) and signature(r)==original
            assert all(p["derivation"]["method"]=="raid-pq" for x in r["candidates"] for p in x.get("content") or [])
        r,out=raid(root/"extra",image,["--driver","ntfs"],True)
        assert sorted(out)==[b"",b"abc"]
        target=next(x for x in r["candidates"] if x["grade"]=="partial")
        assert target["readable"]==len(REPORT)-2*DAMAGE
        live_opts=["--driver","ntfs","--include-live","--directory","project"]
        r,out=raid(root/"live",image,live_opts)
        assert out==[b"live"]
        child=next(x for x in r["candidates"] if x["file"]["status"]=="live")
        parent=int(child["file"]["links"][0]["parent"].split("-")[0])
        mft,_,rec=layout(image)
        stale=bytearray(image)
        stale[mft+parent*rec+16]^=1
        folder=root/"stale"
        folder.mkdir()
        original=identity(exe,folder,stale,live_opts,[])
        r,out=raid(folder/"members",stale,live_opts)
        assert not out and signature(r)==original
        print("IT02 S26 RAID6 P+Q NTFS, resident, nonresident, stale parent and two 73-byte gaps passed",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated kernel lab")
    exe=Path(sys.argv[1]).resolve()
    for kind in ("lucene","ext4","ntfs","xfs"):
        thin_stack(exe,kind)
    linear_xfs(exe)
    raid6_ntfs(exe)

"""SN02a. Offline view identities from classic and thin LVM2 reports."""
from hashlib import sha256
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from lvmbranch import fixture
from lvmsnapshot import ext_images,exceptions,image,M
from lvmread import graph
from preview import cli
from versions import versions,PATH,EXT,SCOPE

def submit(exe,root,work,n,spec,opts):
    out=root/("out"+str(n))
    out.mkdir()
    manifest=root/"storage.json"
    manifest.write_text(json.dumps(spec))
    p=cli(exe,"plan","--work",work,"--storage",manifest,"--output",out,*opts)
    manifest.unlink()
    key=p["id"]
    path=root/"plan.json"
    path.write_text(json.dumps(p))
    r=cli(exe,"run","--plan",path,"--approve",key)
    path.unlink()
    report=cli(exe,"query","--work",work,"--job",key)
    assert r==report["summary"] and r["status"] in ("completed","partial")
    folder=out/("job-"+key)
    data=[(folder/a["file"]).read_bytes() for a in (report["receipts"] or [])]
    return key,report,data


def views(exe,root,*,check_devices=False):
    classic=root/"classic"
    thin=root/"thin"
    work=root/"jobs"
    for p in (classic,thin,work):p.mkdir()
    earlier,later,first,second=ext_images(classic)
    cow,lookup=exceptions(later,earlier)
    initial=image(classic,later,cow,dev=36*M)
    pool,images,lost,skip,old,new,tables=fixture(thin)
    jobs=[]
    for i,(paths,lv,body) in enumerate(((initial,"base",second),(initial,"prior",first),
                                        (pool,"prior",old),(pool,"next",new),
                                        (pool,"home",None),(pool,"retained",old))):
        flags=(*EXT,*SCOPE) if i<4 else ("--driver","ext4","--allow-partial")
        key,r,bodies=submit(exe,root,work,i,graph(paths,lv),flags)
        if check_devices:
            from blockstack import verify
            verify(exe,("classic-" if i<2 else "pool-")+lv,graph(paths,lv),flags,r)
        if i!=4:assert bodies==[body]
        else:assert b"".join(bodies)==old[:skip]+old[skip+65536:]
        jobs.append((key,r))
    return work,jobs,[second,first,old,new]


def changed(exe,work,ids,index):
    leaf=work/("job-"+ids[index])/"state.json"
    original=leaf.read_bytes()
    failures=0
    for which in range(18):
        b=json.loads(original)["body"]
        r=b["report"]
        records=r["lvm_assemblies"]
        p=records[0]
        lv=next(v for v in p["group"]["logical_volumes"] if v["name"]==p["lv"])
        if which==0:p["view"]="other"
        if which==1:p["lv"]="some-other-lv"
        if which==2:p["lv_id"]="other"
        if which==3:p["group"]["digest"]="f"*64
        if which==4:records.clear()
        if which==5:records.append(dict(p))
        if which==6:p["storage_version"]="0"*64
        if which==7:p["selection"]="unbound"
        if which==8:p["length"]+=1
        if which==9:p["inventory_digest"]="unavailable"
        if which==10:p["group"]["logical_volumes"].remove(lv)
        if which==11:lv["id"]="unexpected"
        if which==12:p["group"]["logical_volumes"].append(dict(lv))
        if "snapshot" in p:
            t=p["snapshot"]
            if which==13:t["origin"]="wrong"
            if which==14:t["store"]="wrong"
            if which==15:t["table_digest"]="2"*64
            if which==16:del p["snapshot"]
            if which==17:p["thin"]={"pool":"pool"}
        else:
            t=p["thin"]
            if which==13:t["origin"]="wrong"
            if which==14:t["device_id"]+=1
            if which==15:t["transaction_id"]+=1
            if which==16:del p["thin"]
            if which==17:lv["segments"][0]["device_id"]+=1
        raw=json.dumps(b,separators=(",",":")).encode()
        doc=b'{"digest":"'+sha256(raw).hexdigest().encode()+b'","body":'+raw+b'}'
        leaf.write_bytes(doc)
        try:
            versions(exe,work,[ids[0],ids[index]],[PATH],fail=True)
            assert leaf.read_bytes()==doc
        finally:
            leaf.write_bytes(original)
        failures+=1
    return failures

def main(exe,root):
    from restart import snapshot
    work,jobs,refs=views(exe,root,check_devices=True)
    ids=[k for k,r in jobs]
    for item in root.iterdir():
        if item!=work and item.is_dir():item.rename(item.with_suffix(".absent"))
    saved=snapshot(work)
    a=versions(exe,work,ids,[PATH])
    assert a["rows"]==a["whole"]==a["contents"]==4 and a["snapshot_live"]==3
    versions_seen=set()
    for i,(key,r) in enumerate(jobs):
        src=a["sources"][i]
        proof,=r["lvm_assemblies"]
        vol,=src["volumes"]
        assert src["target"]==vol["view"]=="target"
        assert src.get("snapshot_live",0)==int(i in (1,2,3))
        assert src["rows"]==src["whole"]==int(i<4)
        assert src["storage_version"]==vol["storage_version"]==proof["storage_version"]
        assert vol["vg_id"]==proof["group"]["id"] and vol["lv_id"]==proof["lv_id"]
        assert vol["selection"]=="committed" and vol["lv"]==proof["lv"]
        assert vol["kind"]==("lv","snapshot","thin_snapshot","thin_snapshot","thin","thin_snapshot")[i]
        assert vol.get("origin")==[None,"base","home","home",None,"home"][i]
        versions_seen.add(vol["storage_version"])
        if i>=2:
            t=proof["thin"]
            assert vol["device_id"]==t["device_id"]==[2,3,1,4][i-2]
            assert vol["pool"]==t["pool"] and vol["transaction_id"]==t["transaction_id"]
            assert vol["capture_consistency"]==t["capture_consistency"]=="unverified"
        x,=r["candidates"]
        if i<4:
            y=a["items"][i]
            assert y["job_id"]==key and y["candidate_id"]==x["id"] and y["key"]==x["file"]["key"]
            assert y["key"]["storage_version"]==src["storage_version"]
            assert y["status"]=="live" and y["sha256"]==sha256(refs[i]).hexdigest()
            assert y["file"]==r["receipts"][0]["file"] and y["paths"]==[PATH]
        else:
            assert x["file"]["status"]=="deleted"
            assert not any(e["proven"] for e in x["file"].get("links",[]))
    assert len(versions_seen)==6
    for off in (0,2):
        first,second=a["items"][off:off+2]
        for field in ("volume","object"):
            assert first["key"][field]==second["key"][field]
        assert first["sha256"]!=second["sha256"] and first["candidate_id"]!=second["candidate_id"]
    pins=[v["job_id"]+"@"+v["snapshot"] for v in a["sources"]]
    assert versions(exe,work,pins,[PATH],"--summary")=={k:v for k,v in a.items() if k!="items"}
    assert versions(exe,work,pins,[],"--name","REPORT","--ignore-case","--directory","docs") == a
    from versions import compare_brief
    chosen = compare_brief(exe,work,pins,[],"--suffix","port","--contains","epo")
    assert chosen == a and not chosen.get("unplaced")
    assert not versions(exe,work,pins,[],"--directory","docs2","--name","report")["rows"]
    print("RU03i snapshots",len(pins),a["whole"],a["snapshot_live"],flush=True)
    for i in range(4):
        page=versions(exe,work,pins,[PATH],"--offset",i,"--limit",1)
        assert page["items"]==[a["items"][i]] and page["snapshot_live"]==3
    assert snapshot(work)==saved
    print("SN02a six LVs, four matching bodies, three live snapshot deliveries, two unconfirmed paths",flush=True)
    n=changed(exe,work,ids,1)+changed(exe,work,ids,2)
    assert n==36 and snapshot(work)==saved and versions(exe,work,pins,[PATH])==a
    print("SN02a rejected",n,"record changes and retained pinned results",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use the test lab")
    with TemporaryDirectory() as tmp:main(Path(sys.argv[1]).resolve(),Path(tmp))

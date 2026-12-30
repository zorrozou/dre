"""IT04d. Compare flat originals with degraded RAID5 under thin snapshots."""
from hashlib import file_digest
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from zipfile import ZipFile

from acceptance import record
from ext4 import kernel_image
from lvm import PE,START
from lvmthin import META
from mdread import graph
from mdten import compare
from parity import encode
from stack import DAMAGE,REPORT,check_trace,combine,compact,identity,signature
from storage import source_hash,storage_job
from storage_pack import add


def check_parts(report,outputs,body,want,begin):
    # Additional unrelated files must still be exact. Account for every
    # byte of the damaged object once per candidate, even for split outputs.
    intact = list(want)
    intact.remove(body)
    damaged = {x["id"]:x for x in report["candidates"] if x["grade"]=="partial"}
    if len(damaged)>1:
        # XFS and the scanner independently report a fragment set.
        # The missing 73 bytes prevent conclusive format validation.
        assert sorted(x["driver"] for x in damaged.values())==["lucene","xfs"]
        assert not report["summary"].get("coalesced_deliveries")
        assert all("correlation" not in x for x in damaged.values())
        a,b = damaged.values()
        assert a["content"]==b["content"]
    by_id = {key:bytearray(len(body)) for key in damaged}
    for r,data in zip(report.get("receipts") or [],outputs,strict=True):
        if r["candidate_id"] not in damaged:
            assert data in intact
            intact.remove(data)
            continue
        covered = by_id[r["candidate_id"]]
        start = r["logical"]["offset"]
        end = start+len(data)
        assert data and end<=len(body) and data==body[start:end]
        assert end<=begin or start>=begin+DAMAGE
        assert not any(covered[start:end])
        covered[start:end] = bytes([1])*len(data)
    assert not intact and by_id
    assert all(sum(covered)==len(body)-DAMAGE for covered in by_id.values())


def freeze(exe,root,z,kind,previous):
    if kind=="lucene":
        image = (b"U"*(PE-139)+record()).ljust(4*PE,b"|")
    else:
        image = kernel_image("xfs-join" if kind=="xfs" else kind)
    body = record() if kind in ("lucene","xfs") else REPORT
    expected = [body] if body!=REPORT else [body,b"",b"abc"]
    pos = image.index(body)
    inj = pos+911
    assert inj%PE+DAMAGE<=PE
    options = ["--driver",kind,"--window",65521]
    if kind=="xfs":
        options += ["--driver","lucene"]
    direct = identity(exe,root,image,options,expected)
    disk,table = compact(root,image,inj)
    blocks = encode(disk,5,5,3,PE)
    absolute = START+META+table[inj//PE]*PE+inj%PE
    slot = (absolute//PE)%2
    at = (absolute//(2*PE))*PE+absolute%PE
    zero = len(image)-len(table)*PE
    rebuilt = PE*sum(x%2==slot for x in table.values())
    suite = []
    for mode in ("one","two","parts"):
        key = f"s45-{kind}-{mode}"
        part,damage = mode=="parts",mode!="one"
        path = root/mode
        path.mkdir()
        holes = {2:[(at,DAMAGE)]} if damage else None
        md = graph(path,blocks,len(disk),level=5,layout=5,unit=PE,absent=(slot,),holes=holes)
        spec = combine(md,"prior",len(image))
        opts = options+(["--allow-partial"] if part else [])
        r,out = storage_job(exe,path,spec,opts,replay=False)
        if previous:
            prior = path/"earlier"
            prior.mkdir()
            then,other = storage_job(previous,prior,spec,opts,replay=False)
            assert other==out
            for k in ("coverage","assemblies","lvm_assemblies","candidates","receipts"):
                assert then.get(k)==r.get(k),k
            for k in ("status","gaps","written","delivered","correlated_pairs","coalesced_deliveries"):
                assert then["summary"].get(k)==r["summary"].get(k),k
        a, = r["lvm_assemblies"]
        assert a["thin"]["device_id"]==2 and a["thin"]["origin"]=="home"
        assert a["thin"]["capture_consistency"]=="unverified"
        assert all(x["storage_version"]==a["storage_version"] for x in r["candidates"])
        n = DAMAGE if damage else 0
        compare(path,r,image,[(inj,inj+n)] if damage else [],rebuilt=rebuilt-n,zero=zero)
        check_trace(r,table,slot)
        if not damage:
            assert sorted(out)==sorted(expected)
            assert signature(r)==direct
            if kind=="xfs":
                assert r["summary"]["correlated_pairs"]==1
                assert r["summary"]["coalesced_deliveries"]==1
        else:
            if part:
                check_parts(r,out,body,expected,inj-pos)
            else:
                assert sorted(out)==sorted(x for x in expected if x!=body)
            broken = [x for x in r["candidates"] if x["grade"]=="partial"]
            assert broken and all(x["readable"]==len(body)-n for x in broken)
            for item in broken:
                gap, = [p for p in item["content"] if p["state"]=="missing"]
                assert gap["length"]==n and gap["mapping"]["logical"]==inj
                assert gap["derivation"]["inputs"][2]["state"]=="missing"
        s = r["summary"]
        assert s["status"]==("partial" if damage else "completed")
        plan = json.loads((path/"plan.json").read_text())
        file = path/"work"/("job-"+plan["id"])/"state.json"
        pin = json.loads(file.read_text())["body"]["source_digest"]
        members = []
        for i,m in enumerate(spec["members"]):
            source = Path(m["path"])
            members.append(dict(id=m["id"],size=source.stat().st_size,sha256=source_hash(source),
                                gaps=m.get("gaps",[])))
            add(z,key+"/"+str(i),source.read_bytes())
        answer = dict(algorithm=plan["algorithm"],drivers=plan.get("filesystems") or [],
                      status=s["status"],written=s["written"],
                      candidates=r.get("candidates") or [],receipts=r.get("receipts") or [])
        obj = dict(key=key,members=members,views=spec["views"],target=spec["target"],
                   read=dict(offset=0,length=len(image)),digest=pin,answer=answer,
                   coverage=r["coverage"],lvm=r["lvm_assemblies"],assemblies=r["assemblies"],
                   gaps=s.get("gaps") or [])
        assert str(root) not in json.dumps(obj)
        print("IT04d case",key,len(image),members[0]["size"],len(out),s["written"],
              r["coverage"]["direct"],rebuilt-n,zero,n,flush=True)
        suite.append(obj)
    return suite


def generate(exe,path,previous=None):
    suite = []
    with ZipFile(path,"x") as z:
        for kind in ("lucene","ext4","ntfs","xfs"):
            with TemporaryDirectory() as name:
                suite += freeze(exe,Path(name),z,kind,previous)
        data = json.dumps(dict(format="dre-thin-stack/1",cases=suite),separators=(",",":")).encode()
        add(z,"storage.json",data)
    with path.open("rb") as f:
        pin = file_digest(f,"sha256").hexdigest()
    print("IT04d packed",len(suite),sum(m["size"] for s in suite for m in s["members"]),
          len(data),path.stat().st_size,pin,flush=True)
    if previous:
        print("IT04d earlier",len(suite),pin,flush=True)
    return pin


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1" or os.geteuid()==0 or len(sys.argv)!=3:
        raise SystemExit("use the private Linux fixture lab with CLI and a new output path")
    os.umask(0o077)
    generate(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]))

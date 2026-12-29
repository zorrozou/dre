"""IT04a. Freeze the CLI's independently checked FS05 samples for the native Go runner."""
from hashlib import file_digest
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from zipfile import ZipFile, ZIP_DEFLATED

from capabilities import profiles
from driverfixtures import fixtures
from fsquality import (Job, CASES, sources, full, fsranges, body_sample, masked,
                       fragments, selection)


def reference(plan, report):
    return dict(view=plan["view"],algorithm=plan["algorithm"], drivers=plan["filesystems"],
                status=report["summary"]["status"], written=report["summary"]["written"],
                candidates=report["candidates"], receipts=report.get("receipts") or [])


def freeze(z, root, exe, driver, originals):
    spec=sources(root/driver)
    before=fsranges.fingerprint(spec)
    opts=("--driver",driver,"--include-live")
    work=root/("job-"+driver)
    good=Job(exe,None,work/"good",spec,opts)
    plan=good.plan("--portable-names")
    good.call("run",plan)
    report=good.report(plan)
    names,files,_=full(good,plan,report,driver,originals)
    key,body,holes,logical=body_sample(spec,driver,report,originals)
    damaged=masked(spec,holes)
    loss=Job(exe,None,work/"loss",damaged,opts)
    pieces,amount=fragments(loss,key,body,logical)
    partial=loss.plan(*selection(key),"--allow-partial")
    broken=loss.report(partial)
    assert fsranges.fingerprint(spec)==before
    members=[]
    for index,item in enumerate(damaged["members"]):
        mid=item["id"]
        z.write(item["path"],driver+"/"+str(index))
        members.append(dict(id=mid,role=item.get("role",""),size=before[mid][3],
                            sha256=before[mid][0],gaps=item.get("gaps",[])))
    request=partial["request"]
    print("IT04a case",driver,names,files,report["summary"]["written"],pieces,amount,
          len(broken.get("receipts") or []),broken["summary"]["written"],flush=True)
    return dict(driver=driver,members=members,
                directory=request.get("directory",""),ids=request.get("candidate_ids",[]),
                full=reference(plan,report),loss=reference(partial,broken))


def generate(exe,path):
    active={v["name"] for v in profiles(exe,"--details")["profiles"] if v["kind"]=="filesystem"}
    assert active==CASES.keys()
    with TemporaryDirectory() as temp:
        root=Path(temp).resolve()
        truth=fixtures(root)
        assert truth.keys()==active
        with ZipFile(path,"x",compression=ZIP_DEFLATED,compresslevel=1) as z:
            cases=[freeze(z,root,exe,key,truth[key]) for key in sorted(active)]
            data=json.dumps(dict(format="dre-fs05/1",cases=cases),separators=(",",":")).encode()
            assert str(root).encode() not in data
            z.writestr("cases.json",data)
    with path.open("rb") as stream:
        pin=file_digest(stream,"sha256").hexdigest()
    print("IT04a packed",len(cases),sum(m["size"] for c in cases for m in c["members"]),
          len(data),path.stat().st_size,pin,flush=True)


if __name__=="__main__":
    if (not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1"
            or os.getenv("DRE_PRIVATE_MOUNT")!="1" or len(sys.argv)!=3):
        raise SystemExit("use the unprivileged Linux fixture lab with DRE and a new ZIP path")
    os.umask(0o077)
    generate(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]))

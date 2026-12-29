"""NT04c. Deleted NTFS attribute lists with mixed named, sparse and compressed data."""
from hashlib import shake_256,sha256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import kernel_image,tool
from ntfs import layout
from ntlist import job,oracle,raw_attrs,list_layout
from ntmixed import positions,verify


def prepare(cluster):
    data=kernel_image("ntfs-mixed-"+str(cluster))
    assert len(data)==96<<20
    raw,after=data[:48<<20],data[48<<20:]
    del data
    unit=cluster*16
    known={}
    for i in range(-1,18):
        label=f"s{i:02}" if i>=0 else ""
        s=label.encode() or b"default"
        known[label]=((s*unit)[:unit]+bytes(unit)+shake_256(s).digest(unit)+b"last"*511
                      if i==-1 or not i%4 else shake_256(s).digest(100+i))
    with TemporaryDirectory() as folder:
        img=Path(folder)/"volume"
        img.write_bytes(raw)
        oracle(img,known)
        listing=tool("ntfscat","-a","32",img,"/report")
        mapping=tool("ntfscluster","-I","64",img).decode()
        offsets,refs,mixed,name_record=positions(raw,known,listing,mapping)
    return raw,after,known,offsets,refs,mixed,name_record

def issues(r,names,streams):
    notes=[v for v in r["filesystems"][0].get("issues",[])
           if v["reason"].startswith("record 64: ")]
    assert notes==[dict(check="MFT record",result="unknown",
           reason=f"record 64: unbound attribute list entries: filenames {names}, data streams {streams}")]
    assert r["summary"]["status"]=="partial"



def reopen(exe,worker,after,truth,parts,faults):
    from restart import Job,compare,snapshot
    with TemporaryDirectory() as folder:
        root=Path(folder)
        image=root/"volume"
        image.write_bytes(after)
        image.chmod(0o400)
        holes=[dict(offset=int(piece.split(":")[0]),length=1) for piece in faults[1::2]]
        assert len(holes)==3
        spec=dict(members=[dict(id="disk",path=str(image),gaps=holes)],target="disk")
        control=None
        for stage in ("run","created","probe","filesystem-batch","published","receipt","index-ready","done"):
            j=Job(exe,worker,root/stage,spec,("--driver","ntfs","--allow-partial"))
            p=j.plan("--save-index")
            if stage=="run":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r=j.report(p)
            if control is None:control=r
            issues(r,1,0)
            compare(r,control)
            items=verify(r,j.files(p,r),truth,parts,False,True)
            out=snapshot(j.out)
            j.call("resume",p)
            assert snapshot(j.out)==out
            compare(j.report(p),control)
            copy=j.plan("--from-index",r["summary"]["index_id"],"--candidate",items["s16"]["id"])
            j.call("run",copy)
            rerun=j.report(copy)
            verify(rerun,j.files(copy,rerun),{"s16":truth["s16"]},{"s16":parts["s16"]},False,True)
        assert image.read_bytes()==after
        print("NT04c reopen",7,len(control["receipts"]),len(rerun["receipts"]),flush=True)


def check(exe,cluster,prior):
    raw,after,truth,offsets,refs,mixed,name_record=prepare(cluster)
    mft,_,record=layout(raw)
    unit=cluster*16
    assert name_record==refs["s08"]!=64 and refs["s16"]!=name_record
    listing=list_layout(raw)
    assert listing==list_layout(after)
    filename,=[a[3] for a in listing if a[1]==48 and a[2]==name_record]
    def instances(image):
        _,_,attrs=raw_attrs(image,name_record)
        return {(int.from_bytes(b[:4],"little"),int.from_bytes(b[14:16],"little")) for _,b in attrs}
    before=instances(raw)
    saved=instances(after)
    assert before-saved=={(48,filename)} and saved<before and len(saved)==6
    assert all(kind==128 for kind,_ in saved)
    r,b=job(exe,raw)
    verify(r,b,truth)
    assert r["summary"]["status"]=="completed"
    r,b=job(exe,after,live=False)
    issues(r,1,0)
    intact=verify(r,b,truth,has_name=False,deleted=True)
    assert len(b)==19 and all(not x["file"].get("links") for x in intact.values())
    for name in mixed:
        x=intact[name]
        assert [(s["state"],s["length"]) for s in x["content"]]==[
            ("decoded",unit),("known_zero",unit),("data",unit),("decoded",2044)]
        assert any(v["check"]=="historical ownership" and v["result"]=="unknown" for v in x["evidence"])
    if prior:
        old,oldbytes=job(prior,after,live=False)
        verify(old,oldbytes,truth,has_name=False,deleted=True)
        assert oldbytes==b and old["candidates"]==r["candidates"] and old["receipts"]==r["receipts"]
        assert "listed aliases or streams" in old["filesystems"][0]["issues"][0]["reason"]
        print("NT04c prior",cluster,len(oldbytes),flush=True)
    def solve(*args):return job(exe,after,*args,live=False)
    def gaps(*holes):
        return [v for p in holes for v in ("--gap",f"{p}:1")]
    # No new path authority, even with a correct body digest.
    digest=sha256(truth[""]).hexdigest()
    assert not solve("--directory","report","--match-sha256",digest)[1]
    assert solve("--match-sha256",digest)[1]==[truth[""]]
    faults=gaps(mixed["s16"][0]+1,mixed["s16"][32]+89,mixed[""][48]+1)
    parts={"":([(3*unit,2044)],[(0,unit),(unit,unit),(2*unit,unit)]),
           "s16":([(0,unit),(2*unit+89,1)],[(unit,unit),(2*unit,89),(2*unit+90,unit-90),(3*unit,2044)])}
    r,b=solve(*faults)
    verify(r,b,truth,{k:(v[0],[]) for k,v in parts.items()},False,True)
    assert len(b)==17
    r,b=solve(*faults,"--allow-partial")
    issues(r,1,0)
    verify(r,b,truth,parts,False,True)
    assert len(b)==24 and not solve(*faults,"--allow-partial","--match-sha256",digest)[1]
    assert solve("--candidate",intact["s16"]["id"])[1]==[truth["s16"]]
    n=0
    for ext in sorted(set(refs.values())-{64}):
        missing=gaps(mft+ext*record+17)
        keep={k:v for k,v in truth.items() if refs[k]!=ext}
        for gone,source in ((False,raw),(True,after)):
            r,b=job(exe,source,*missing,"--allow-partial",live=not gone)
            issues(r,int(gone or ext==name_record),len(truth)-len(keep))
            verify(r,b,keep,has_name=not gone and ext!=name_record,deleted=gone)
            n+=1
    r,b=solve(*faults,*gaps(mft+name_record*record+17),"--allow-partial")
    keep={k:v for k,v in truth.items() if refs[k]!=name_record}
    issues(r,1,6)
    verify(r,b,keep,parts,False,True)
    assert len(keep)==13 and len(b)==18
    for addr in offsets:
        r,b=solve(*gaps(addr+2),"--allow-partial")
        assert not b and not r["candidates"] and r["filesystems"][0]["issues"]
    if cluster==512 and os.getenv("DRE_RESTART_TEST"):
        worker=Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True)
        reopen(exe,worker,after,truth,parts,faults)
        if prior:
            from ntboot import versions
            versions(exe,prior,after,truth.values(),worker,previous_version="8")
    print("NT04c mixed",cluster,len(truth),len(mixed),sum(map(len,truth.values())),n,len(offsets),17,24,18,flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("run only in the isolated lab")
    for c in (512,1024,2048,4096):
        check(Path(sys.argv[1]).resolve(),c,Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)

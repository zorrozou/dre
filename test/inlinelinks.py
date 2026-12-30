"""ET08g. Directory authority must not survive a contradictory inline region."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from dirinline import make,broken
from ext4 import CURRENT_EXT4
from extmeta import inode,u16
from preview import Pair
from restart import snapshot

COMMON=("--driver","ext4","--include-live","--method","normal")
SCOPE=("--directory","box")
WANT=sorted([b"one",b"four",b"five",b"\xff-x","京".encode(),b"linked"])

# The opaque byte name remains visible in the diagnostic evidence. It
# does not independently authorize delivery under a UTF-8 directory.
DELETED=[b"body-1",b"body-2"]
ALL=sorted(WANT+DELETED)
SCOPED=[b for b in WANT if b!=b"\xff-x"]


def sample(j,scoped,*opts):
    p=j.plan(*COMMON,*(SCOPE if scoped else ()),*opts)
    r=j.run(p)
    folder=j.target/("job-"+p["id"])
    rows=r.get("receipts") or []
    assert len(rows)==len(snapshot(folder))
    bodies=sorted((folder/x["file"]).read_bytes() for x in rows)
    return p,r,bodies


def compare(j,prior):
    indices=[]
    current=j.exe
    for binary,version in ((prior,"16"),(current,CURRENT_EXT4)):
        j.exe=binary
        p=j.plan(*COMMON,"--list-only","--save-index")
        assert p["filesystems"]==[dict(name="ext4",version=version)]
        index=j.run(p)["summary"]["index_id"]
        indices.append((p,index))
        assert sample(j,True,"--from-index",index)[2]==SCOPED
    assert indices[0][1]!=indices[1][1]
    for k,binary in enumerate((prior,current)):
        j.exe=binary
        p,idx=indices[1-k]
        original=snapshot(j.target)
        j.run(p,"resume",fail=True)
        j.run(j.plan(*COMMON,*SCOPE,"--from-index",idx),fail=True)
        assert snapshot(j.target)==original
    j.exe=current
    print("ET08g v16/v17 two local indexes delivered, four foreign operations denied",flush=True)


def cases(exe):
    for kind in ("inline","inline-large","inline-old"):
        raw,truth=make(4096,kind)
        with TemporaryDirectory() as d:
            j=Pair(exe,Path(d),raw)
            p,r,b=sample(j,True,"--portable-names","--jobs",2)
            assert b==SCOPED and all(t["file"].startswith("DRE-") for t in r["receipts"])
            g,all_names,bodies=sample(j,False,"--portable-names")
            assert bodies==ALL
            default=[a for a in all_names["receipts"] if a["file"].startswith("ext4-")]
            assert sorted((j.target/("job-"+g["id"])/a["file"]).read_bytes() for a in default)==sorted(DELETED+[b"\xff-x"])
            status={x["id"]:x["file"]["status"] for x in all_names["candidates"]}
            assert sorted(status[a["candidate_id"]] for a in default)==["deleted","deleted","live"]
            print("ET08g scoped",kind,len(b),len(bodies),sum(map(len,bodies)),flush=True)
            assert j.run(p,"resume")["receipts"]==r["receipts"]
            if kind=="inline" and (previous:=os.getenv("DRE_INLINE_PREVIOUS")):
                compare(j,previous)
    raw,truth=make(4096,"inline")
    owner,=[int(v) for v,_,name in truth if name==b"box"]
    start=inode(raw,owner)
    pos=start+132+u16(raw,start+128)
    off=pos+u16(raw,pos+2)
    for i in range(11):
        bad=broken(raw,owner,start,off,pos,i)
        with TemporaryDirectory() as d:
            j=Pair(exe,Path(d),bad)
            _,r,body=sample(j,True,"--portable-names")
            assert not body and not r.get("receipts"),i
            p,unscoped,all_files=sample(j,False,"--portable-names")
            assert all(v["file"].startswith("ext4-") for v in unscoped["receipts"]),i
            assert all(not a.get("proven") for x in unscoped["candidates"] for a in x["file"].get("links",[])),i
            assert all_files==ALL,(i,all_files)
            idx=j.run(j.plan(*COMMON,"--list-only","--save-index"))["summary"]["index_id"]
            assert not sample(j,True,"--from-index",idx)[2],i
            assert j.src.read_bytes()==bad
    print("ET08g conflicts 11 directory and 11 index deliveries withheld, 88 unscoped files retained",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("test lab required")
    cases(Path(sys.argv[1]).resolve())

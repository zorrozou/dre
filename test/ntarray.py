"""NT05c. NTFS in a shifted RAID6 region, backup boot, partial mappings."""
from pathlib import Path
import os
import sys
from tempfile import TemporaryDirectory

from hashlib import sha256
from mdread import graph
from mdten import compare
from ntboot import erased
from ntfs import layout
from ntmixed import make,positions
from ntlist import job
from parity import encode
from stack import signature
from storage import storage_job

UNIT=4096
SHIFT=513


def wrap(inner):
    return b"h"*SHIFT+inner+b"t"*(UNIT*2-SHIFT)


def opts(inner):
    return ["--method","backup-boot","--include-live","--allow-partial","--read",f"{SHIFT}:{len(inner)}"]


def parity(exe,cells,inner,where=None,extra=()):
    with TemporaryDirectory() as d:
        folder=Path(d)
        holes=None
        losses=[]
        if where is not None:
            start=where+SHIFT
            base=(start//(2*UNIT))*UNIT+start%UNIT
            holes={2:[(base,1)]}
            left=(base//UNIT)*2*UNIT+base%UNIT-SHIFT
            losses=[(left,left+1),(left+UNIT,left+UNIT+1)]
        spec=graph(folder,cells,len(wrap(inner)),level=6,layout=5,unit=UNIT,absent=(0,1),
                   holes=holes,span=len(cells[0])+(2<<20))
        r,b=storage_job(exe,folder,spec,["--driver","ntfs",*opts(inner),*extra])
        compare(folder,r,inner,losses,read_offset=SHIFT,rebuilt=len(inner)-len(losses))
        assert r["coverage"]["offset"]==SHIFT and r["coverage"]["length"]==len(inner)
        assert r["coverage"]["direct"]==0 and not r["coverage"].get("fallback")
        return r,b,losses

def represented(r,out,known,hidden,broken,has_name,raid):
    expected=set(known)-hidden
    objects=r["candidates"] or []
    ids={v["id"]:v["file"]["key"].get("stream","") for v in objects}
    assert set(ids.values())==expected and len(objects)==len(expected),(ids.keys(),hidden,expected-set(ids.values()))
    ranges={k:[] for k in expected}
    for t,piece in zip(r["receipts"] or [],out,strict=True):
        assert t["verified"] and sha256(piece).hexdigest()==t["sha256"]
        key=ids[t["candidate_id"]]
        start=t["logical"]["offset"]
        assert piece==known[key][start:start+len(piece)] and t["logical"]["length"]==len(piece)
        spans=ranges[key]
        if spans:
            assert spans[-1][1]<=start
            if spans[-1][1]==start:
                spans[-1]=(spans[-1][0],start+len(piece))
                continue
        spans.append((start,start+len(piece)))
    for x in objects:
        name=ids[x["id"]]
        length=len(known[name])
        assert x["file"]["size"]==length and x["file"]["status"]=="live"
        assert {p["path"] for p in x["file"].get("links",[]) if p.get("proven")}==({"report"} if has_name else set())
        assert any(e["check"]=="NTFS backup boot" and e["result"]=="corroborated" for e in x["evidence"])
        assert any(e["check"]=="bootstrap" and e["result"]=="mirror" for e in x["evidence"])
        if name in broken:
            missing,keep=broken[name]
            assert x["grade"]=="partial" and ranges[name]==keep,(name,ranges[name],keep)
        else:
            assert x["grade"]=="mapped" and ranges[name]==[(0,length)]
            missing=[]
        assert [(p["offset"],p["length"]) for p in x["content"] if p["state"]=="missing"]==missing
        assert x["readable"]==sum(b-a for a,b in ranges[name])
        for p in x["content"]:
            if p["state"] in ("data","rebuilt"):
                if raid:assert p["state"]=="rebuilt" and p["derivation"]["method"]=="raid-pq"
                else:assert p["state"]=="data"
    return ranges


def exercise(exe):
    raw,truth,listing,mapping=make(4096)
    offsets,refs,mixed,base=positions(raw,truth,listing,mapping)
    inner=erased(raw,4)
    cells=encode(wrap(inner),6,5,4,UNIT)
    # Geometry comes from the intact original, before the boot is erased.
    m,_,rec=layout(raw)
    unit=16*UNIT
    start=mixed["s16"][32]+89
    # The first compressed block and first literal block of s16 occupy the
    # same stripe row. A missing P byte affects both data columns here.
    assert start-UNIT==mixed["s16"][0]+89 and (start+SHIFT)//UNIT%2==1
    holes=[(0,unit),(2*unit+89,1)]
    remaining=[(unit,2*unit+89),(2*unit+90,3*unit+2044)]
    lose=refs["s16"]
    assert lose-base==4
    absent={k for k,v in refs.items() if v in (lose,base)}
    assert len(absent)==7
    for mode,where,hidden,faults,named in (
        ("whole",None,set(),{},True),
        ("data",start,set(),{"s16":(holes,remaining)},True),
        ("metadata",m+lose*rec+17,absent,{},False),
        ("list",offsets[0]+2,set(truth),{},False)):
        r,out,gaps=parity(exe,cells,inner,where)
        damage=[]
        for a,b in gaps:damage.extend(["--gap",f"{a+SHIFT}:1"])
        flat,files=job(exe,wrap(inner),*opts(inner),*damage)
        if mode=="list":
            assert not (out or files or r["candidates"] or flat["candidates"])
            assert all(any("attribute list" in y["reason"] for y in x["filesystems"][0]["issues"]) for x in [r,flat])
        else:
            assert signature(r)==signature(flat)
        left=represented(flat,files,truth,hidden,faults,named,False)
        right=represented(r,out,truth,hidden,faults,named,True)
        assert left==right
        if mode=="data":
            extra=("--join-fragments","--jobs",4)
            merged,chunks,repeated=parity(exe,cells,inner,where,extra)
            simple,joined=job(exe,wrap(inner),*opts(inner),*extra,*damage)
            assert repeated==gaps and len(chunks)==len(joined)==20
            assert chunks==joined and merged["candidates"]==r["candidates"]
            assert represented(merged,chunks,truth,hidden,faults,named,True)==left
            assert represented(simple,joined,truth,hidden,faults,named,False)==left
            print("CP02f array",len(files),len(out),len(joined),len(chunks),sum(map(len,chunks)),flush=True)
        print("NT05c",mode,len(right),len(files),len(out),sum(len(v) for v in right.values()),
              sum(map(len,out)),r["coverage"]["rebuilt"],flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use the isolated lab")
    exercise(Path(sys.argv[1]).resolve())

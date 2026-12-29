"""ET03e. Four separate recovery methods on the same held-open files."""
import os
from pathlib import Path
from tempfile import TemporaryDirectory
import sys

from acceptance import digest
from baseline import run_one,store_image
from copylimit import files,PART
from extmeta import inode,fix_inode,u32,u16,put32
from orphans import snapshot,HELD,CLOSED
from preview import Pair
from xfsphases import require_lab

OLD="07a0e42bcd742c9b1b7c40ba417973ca568bfa08b79c0bb19516de7e546e993d"
MODES=("journal","orphan","normal","aggressive")
CASES=("file","chain","inline","indirect","held1k","held2k","held4k")


def originals(kind,b):
    out=dict(zip(("large","short","empty"),HELD))
    if kind.startswith("held"):
        buf=bytearray(len(HELD[0]))
        for block in (1,4,7,11,14,19):buf[block*b:(block+1)*b]=bytes([block])*b
        out["large"]=bytes(buf)
    out["closed"]=CLOSED
    return out


def older(paths,raw,truth):
    if not paths:return {}
    evidence,runner,exe=paths
    assert digest(exe.read_bytes())==OLD
    with TemporaryDirectory(dir=evidence) as td:
        img=store_image(Path(td),"input",raw,truth,sparse=True)
        def include(path):
            return not path.endswith((".json",".jsonl",".log",".csv"))
        result={}
        extra=0
        for mode in MODES:
            out=run_one(img,"earlier-"+mode,[runner,exe,"--"+mode,"$OUT","$INPUT"],truth,include,create=True)
            items=[x for x in out["items"] if x.get("role")=="payload" and not x.get("alias")]
            assert out["exit"]==0
            for v in items:
                if not v.get("matches"):
                    other=(img.parent/("earlier-"+mode)/"out"/v["name"]).read_bytes()
                    sample=truth["large"]
                    assert mode=="journal" and other==bytes(len(sample)) and sample!=other
                    extra+=1
                    print("ET03e extra",mode,len(other),sum(1 for a,b in zip(other,sample) if a!=b),flush=True)
            assert len(items)==len(out["confirmed"])+(extra if mode=="journal" else 0)
            result[mode]=set(out["confirmed"])
        assert extra==int(truth["large"]!=HELD[0])
        return result


def extents(raw,ids,b):
    offset=inode(raw,ids["large"])+40
    assert u16(raw,offset)==0xf30a and u16(raw,offset+6)==1 and u16(raw,offset+2)==1
    node=(u32(raw,offset+16)+(u16(raw,offset+20)<<32))*b
    assert u16(raw,node)==0xf30a and u16(raw,node+6)==0
    blocks={}
    for n in range(u16(raw,node+2)):
        slot=node+12+n*12
        start,length=u32(raw,slot),u16(raw,slot+4)
        assert length in (1,32769) and start not in blocks
        where=(u32(raw,slot+8)+(u16(raw,slot+6)<<32))*b
        blocks[start]=where
        assert (length==32769)==(start in (3,9))
        if length==1:assert raw[where:where+b]==bytes([start])*b
    assert set(blocks)=={1,3,4,7,9,11,14,19} and len(set(blocks.values()))==8
    return blocks


def run(j,mode,*extra):
    options=[] if mode=="default" else ["--method",mode]
    if mode=="all":options=[v for name in MODES for v in ("--method",name)]
    p=j.plan("--driver","ext4",PART,*options,*extra)
    r=j.run(p)
    got=files(j.target/("job-"+p["id"]),r)
    obj={x["id"]:x for x in r["candidates"] or []}
    assert j.run(p,"resume").get("receipts")==r.get("receipts")
    return [(int(obj[a["candidate_id"]]["file"]["key"]["object"]),a["logical"]["offset"],v)
            for a,v in got],r


def exercise(exe,kind,paths):
    raw,ids=snapshot(kind)
    b=1024<<u32(raw,1024+24)
    truth=originals(kind,b)
    assert ids.keys()==truth.keys()|{"stable"} and len(set(ids.values()))==5
    assert len(set(truth.values()))==4
    assert (kind in ("inline","held1k"))==bool(u32(raw,inode(raw,ids["short"])+32)&0x10000000)
    assert not u32(raw,1024+96)&4
    if kind.startswith("held"):
        assert b==1024*int(kind[4])
        blocks=extents(raw,ids,b)
        controls(exe,kind,raw,ids,b,truth,blocks)
    prev=older(paths,raw,truth)
    normal=set() if kind=="indirect" else {"large"} if kind in ("inline","held1k") else {"large","short"}
    wanted=dict(orphan={"large","short","empty"},journal={"empty","closed"},
                normal=normal,aggressive=set(),default=set(truth),all=set(truth))
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),raw)
        for mode,keys in wanted.items():
            if prev:assert prev.get(mode,set())<=keys
            got,r=run(j,mode)
            assert sorted(got)==sorted((ids[k],0,truth[k]) for k in keys),(kind,mode,[(i,o,len(v)) for i,o,v in got])
            if mode=="journal":
                assert all(x["version"].startswith("jbd2-") for x in r["candidates"])
            if kind.startswith("held") and mode in ("orphan","normal","default","all"):
                item,=[x for x in r["candidates"] if x["file"]["key"]["object"]==str(ids["large"])]
                data=[e for e in item["content"] if e["state"]=="data"]
                assert [(e["offset"],e["length"],e["physical"]) for e in data]==[
                    (i*b,b,blocks[i]) for i in (1,4,7,11,14,19)]
                assert sum(e["length"] for e in item["content"] if e["state"]=="known_zero")==len(truth["large"])-6*b
        assert j.src.read_bytes()==raw
        print("ET03e case",kind,b,*[len(wanted[m]) for m in (*MODES,"default","all")],sum(map(len,truth.values())),flush=True)
        if prev:print("ET03e old",kind,*[len(prev[k]) for k in MODES],len(set.union(*prev.values())),flush=True)


def controls(exe,kind,raw,ids,b,truth,blocks):
    def others(mode):
        keys={"short","empty"} if mode=="orphan" else {"short","empty","closed"} if mode=="all" else {"short"} if kind!="held1k" else set()
        return [(ids[key],0,truth[key]) for key in sorted(keys)]
    original=truth["large"]
    actual=ids["large"]
    # Bytes on disk underneath an unwritten extent must not appear in output.
    data=bytearray(raw)
    for i in (3,9):
        pos=blocks[i]
        data[pos:pos+b]=bytes([0x93])*b
    with TemporaryDirectory() as t:
        j=Pair(exe,Path(t),data)
        for mode in ("orphan","normal","all"):
            got,r=run(j,mode)
            assert sorted(got)==sorted([*others(mode),(actual,0,original)])
            got,r=run(j,mode,"--gap",f"{blocks[7]}:{b}","--join-fragments")
            want=[(actual,0,original[:7*b]),(actual,8*b,original[8*b:])]
            assert sorted(got)==sorted([*others(mode),*want])
            assert r["summary"]["status"]=="partial"
        assert j.src.read_bytes()==data
    # Directed overlap with a live data block, then an unwritten reservation.
    for mark in (7,9):
        data=bytearray(raw)
        loc=inode(data,ids["stable"])
        assert u16(data,loc+40)==0xf30a and u16(data,loc+46)==0
        assert u32(data,loc+4)==b and u16(data,loc+42)==1 and u16(data,loc+56)==1
        put32(data,loc+60,blocks[mark]//b)
        fix_inode(data,ids["stable"])
        with TemporaryDirectory() as t:
            j=Pair(exe,Path(t),data)
            for mode in ("orphan","normal","all"):
                got,r=run(j,mode)
                assert sorted(got)==sorted(others(mode))
                assert r["summary"]["status"]=="partial"
                rejected,=[x for x in r["candidates"] if x["file"]["key"]["object"]==str(actual)]
                assert rejected["disposition"]=="withheld"
                assert any(x["check"]=="allocation ownership" and x["result"]=="conflict" for x in rejected["evidence"])
            assert j.src.read_bytes()==data
    print("ET03e controls",kind,3,3,6,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    paths=[Path(a).resolve(strict=True) for a in sys.argv[2:]]
    for case in CASES:exercise(exe,case,paths)

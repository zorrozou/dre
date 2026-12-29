"""ET03m. Static leading and trailing sparse regions after name removal."""
from hashlib import shake_256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from extmeta import inode,u16,u32
from heldmodes import originals
from opened_data import DEFAULT,PROOF,versions
from opened_fragments import LAYOUT,extent_rows
from opened_sparse import holes
from xfsphases import require_lab
from orphans import snapshot
from preview import Pair
from releasedmodes import issue,JOURNAL

KINDS=("front","tail","both","many","inset","head")
EDGE="post-unlink sparse boundaries"


def truth_for(case,b,seq):
    size=161201
    spans={"front":[(5,None)],"tail":[(0,13)],"both":[(3,11)],
           "many":[(2,4),(7,10),(13,16)],"inset":[(0,3),(7,11),(15,18)],
           "head":[(3,5),(9,None)]}[case]
    content=shake_256(b"large" if not seq else b"write"+bytes([seq])).digest(size)
    buf=bytearray(size)
    for first,last in spans:
        start=first*b
        end=last*b if last else size
        buf[start:end]=content[start:end]
    return bytes(buf),[(x*b,(y*b if y else size)-x*b) for x,y in spans]


def sample(case,k):
    kind=f"edge-{case}{k}k"
    raw,ids=snapshot(kind+"-pair")
    assert len(raw)==128<<20
    held,after=raw[:64<<20],raw[64<<20:]
    del raw
    b=1024*k
    stages=versions(after,ids,b)
    off,first,change,final,release,pages=stages
    for seq,row in enumerate((first,change,final)):
        known,expect=truth_for(case,b,seq)
        spans=extent_rows(after,row[2],b)
        assert [(a,n) for a,_,n in spans]==expect,(kind,spans,expect)
        assert u32(after,row[2]+4)==len(known)
        count=sum((n+b-1)//b for _,_,n in spans)
        assert u32(after,row[2]+28)==count*(b//512)
        if seq:
            assert spans==previous
        previous=spans
    expected_holes=holes(spans)
    end=sum(spans[-1][::2])
    if end<len(known):expected_holes.append((end,len(known)-end))
    for src in (held,after):
        copy=bytearray(len(known))
        for pos,at,n in spans:copy[pos:pos+n]=src[at:at+n]
        assert bytes(copy)==known
    truth=originals(kind,b)
    truth["large"]=known
    return kind,b,held,after,ids,stages,truth,spans,expected_holes


def check(exe,what,k,prior,paths):
    from opened_sparse import legacy,restart
    kind,b,held,after,ids,stages,truth,spans,missing=sample(what,k)
    body=truth["large"]
    key,closed=str(ids["large"]),str(ids["closed"])
    expected=sorted((str(ids[name]),0,v) for name,v in truth.items())
    final=stages[3]
    lead=spans[0][0]
    tail=len(body)-sum(spans[-1][::2])
    with TemporaryDirectory() as td:
        _,_,got=issue(Pair(exe,Path(td),held),(*DEFAULT,"--method","orphan"))
        assert sorted(got)==[v for v in expected if v[0]!=closed]
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),after)
        _,r,got=issue(j,DEFAULT)
        assert sorted(got)==expected
        p,r,got=issue(j,(*JOURNAL,"--save-index"))
        assert sorted(got)==expected and r["summary"]["status"]=="completed"
        x,=[v for v in r["candidates"] if v["file"]["key"]["object"]==key]
        assert x["file"]["key"]["snapshot"]==f"jbd2-{final[0]:08x}" and not x["file"].get("links")
        notes={e["check"]:e for e in x["evidence"]}
        for name in (LAYOUT,PROOF,EDGE):
            assert notes[name]["result"]=="matched"
        assert notes["historical ownership"]["result"]=="unknown"
        observed=[u32(after,row[2]+36) for row in stages[1:4]]
        grouped=any(y-x>1 for x,y in zip(observed,observed[1:]))
        assert ("intermediate extent versions" in notes)==grouped
        if grouped:assert notes["intermediate extent versions"]["result"]=="unknown"
        assert notes[EDGE]["reason"].startswith(f"{lead} leading and {tail} trailing sparse bytes")
        for runs in (x["content"],x["file"]["runs"]):
            assert [(v["offset"],v["length"]) for v in runs if v["state"]=="known_zero"]==missing,runs
            assert sum(v["length"] for v in runs if v["state"]=="data")==sum(v[2] for v in spans)
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        _,_,got=issue(j,(*JOURNAL,"--from-index",r["summary"]["index_id"],"--object",key))
        assert got==[(key,0,body)]
        assert j.src.read_bytes()==after
    if prior:
        with TemporaryDirectory() as td:
            j=Pair(prior,Path(td),after)
            for args in (DEFAULT,JOURNAL):
                _,_,got=issue(j,args)
                assert sorted(got)==[v for v in expected if v[0]!=key]
        print("ET03m prior",kind,3,4,flush=True)
    if prior and kind=="edge-many2k":
        from extstructure import upgrade
        from orphans import LIVE
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            image=root/"held"
            image.write_bytes(held)
            image.chmod(0o400)
            spec=dict(members=[dict(id="data",path=str(image))],target="data")
            upgrade(exe,prior,root,"ext4",spec,[*truth.values(),LIVE],old_version="25")
            assert image.read_bytes()==held
            print("ET03m versions",25,26,len(truth)+1,flush=True)
    if os.getenv("DRE_RESTART_TEST") and kind=="edge-many4k":
        restart(exe,after,key,body,truth,"ET03m")
    legacy(paths,kind,after,truth,"ET03m")
    faults(exe,what,kind,after,ids,b,stages,body,spans)
    print("ET03m checked",kind,len(spans),len(missing),len(expected),len(body),
          sum(n for _,n in missing),sum(map(len,truth.values())),flush=True)


def faults(exe,what,kind,after,ids,b,stages,body,spans):
    from ext4 import tool
    from extmeta import fix_inode,put32
    from opened_data import reseal_bitmap
    from releasedmodes import adjust_inode
    key=str(ids["large"])
    off,first,change,final,release,_=stages
    partial=("--allow-partial","--join-fragments")

    def run(raw,*opts):
        with TemporaryDirectory() as td:
            j=Pair(exe,Path(td),raw)
            _,r,got=issue(j,(*JOURNAL,"--object",key,*opts))
            assert all(x[0]==key for x in got) and j.src.read_bytes()==raw
            return [(i,v) for _,i,v in got],r

    if what in ("front","head","many"):
        # Keep all checksums valid. Test both the upper accepted increase
        # and explicit counter jumps outside this fixed-layout observation.
        base=u32(after,first[2]+36)
        accepted=denied=0
        for step in (0,2,3,4):
            altered=bytearray(after)
            for (seq,page),row in stages[-1].items():
                if page!=inode(after,ids["large"])//b or seq<change[0]:
                    continue
                put32(altered,row[2]+off+36,base+step*(1+int(seq>=final[0])))
                adjust_inode(altered,ids,b,row,off)
            put32(altered,inode(after,ids["large"])+36,base+step*2)
            fix_inode(altered,ids["large"])
            got,r=run(altered)
            if 1<step<=len(spans):
                assert got==[(0,body)],(kind,step)
                assert any(e["check"]=="intermediate extent versions" and e["result"]=="unknown"
                           for x in r["candidates"] for e in x["evidence"])
                accepted+=1
            else:
                assert not got,(kind,step,len(got))
                denied+=1
        print("ET03m counters",kind,accepted,denied,flush=True)

    if what=="many":
        refused=0
        def deny(raw):
            nonlocal refused
            got,r=run(raw,*partial)
            assert not got
            assert not any(e["check"]==EDGE for x in r["candidates"] for e in x["evidence"])
            refused+=1
        for item,field in ((first,64),(first,52),(change,4),(change,28),(change,52),(change,56),(change,60),
                           (change,64),(change,68),(change,72),(final,42),(final,64),
                           (release,52),(release,56),(release,60),(release,64),(release,68),(release,72),(final,4),(change,76),(final,76)):
            altered=bytearray(after)
            altered[item[2]+field]^=1
            adjust_inode(altered,ids,b,item[1],off)
            if item==release:
                altered[inode(after,ids["large"])+field]^=1
                fix_inode(altered,ids["large"])
            deny(altered)
        # Both extents are nonempty but collide on the device.
        altered=bytearray(after)
        put32(altered,change[2]+72,u32(after,change[2]+60))
        adjust_inode(altered,ids,b,change[1],off)
        deny(altered)
        for _,addr,n in spans:
            for i in (0,(n-1)//b):
                altered=bytearray(after)
                reseal_bitmap(altered,b,stages,release[0],addr//b,i,False)
                deny(altered)
        assert refused==28
        print("ET03m conflicts",kind,refused,flush=True)
    if what=="many":
        assert len(spans)==3
        for pos,addr,n in spans:
            assert n>b
            expected=[(0,body[:pos]),(pos+b,body[pos+b:])]
            gap=("--gap",f"{addr}:{b}")
            got,r=run(after,*partial,*gap)
            assert got==expected,(kind,pos,[(i,len(v)) for i,v in got])
            assert r["summary"]["status"]=="partial"
            assert not run(after,*gap,"--match-sha256",digest(body))[0]
            with TemporaryDirectory() as td:
                path=Path(td)/"busy"
                path.write_bytes(after)
                tool("debugfs","-w","-R",f"setb {addr//b}",path)
                got,r=run(path.read_bytes(),*partial)
                assert got==expected
        assert run(after,"--match-sha256",digest(body))[0]==[(0,body)]
        altered=bytearray(after)
        altered[spans[-1][1]+11]^=1
        assert not run(altered,"--match-sha256",digest(body))[0]
        print("ET03m boundaries",kind,3,3,3,2,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    args=[Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0,1,3,4)
    prior=args.pop(0) if len(args) in (1,4) else None
    for what in KINDS:
        for k in (1,2,4):
            check(exe,what,k,prior,args)

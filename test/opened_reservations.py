"""ET03n. Stable unwritten reservations after name removal."""
from hashlib import shake_256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from extmeta import inode,u16,u32
from heldmodes import originals
from opened_data import DEFAULT,PROOF,versions
from opened_fragments import LAYOUT
from xfsphases import require_lab
from orphans import snapshot
from preview import Pair
from releasedmodes import issue,JOURNAL

KINDS=("left","tail","middle","apart")
RESERVED="post-unlink unwritten reservations"


def rows(raw,at,b):
    count=u16(raw,at+42)
    assert u16(raw,at+46)==0 and 0<count<=4
    spans=[]
    for i in range(count):
        pos=at+52+12*i
        logic=u32(raw,pos)*b
        value=u16(raw,pos+4)
        reserve=value>32768
        blocks=value-32768 if reserve else value
        start=(u32(raw,pos+8)+(u16(raw,pos+6)<<32))*b
        n=min(blocks*b,u32(raw,at+4)-logic)
        assert n>0 and start and start+blocks*b<=len(raw)
        spans.append((logic,start,n,reserve))
    return spans


def sample(what,k):
    kind=f"reserve-{what}{k}k"
    b=k*1024
    raw,ids=snapshot(kind+"-pair")
    assert len(raw)==128<<20
    held,after=raw[:64<<20],raw[64<<20:]
    del raw
    size=161201
    # Logical allocation and byte expectations are independent of DRE results.
    want={
        "left":[(0,4*b,True),(4*b,size,False)],
        "tail":[(0,9*b,False),(9*b,size,True)],
        "middle":[(0,2*b,False),(2*b,5*b,True),(5*b,size,False)],
        "apart":[(2*b,4*b,False),(6*b,8*b,True),(9*b,12*b,False)],
    }[what]
    truth=originals(kind,b)
    full=shake_256(b"write\x02").digest(size)
    data=bytearray(size)
    for lo,hi,unused in want:
        if not unused:data[lo:hi]=full[lo:hi]
    body=truth["large"]=bytes(data)
    stages=versions(after,ids,b)
    spans=rows(after,stages[3][2],b)
    assert [(p,p+n,res) for p,_,n,res in spans]==want,spans
    for _,_,at,*_ in stages[1:4]:
        assert u32(after,at+4)==size and rows(after,at,b)==spans
        assert u32(after,at+28)==sum((n+b-1)//b for _,_,n,_ in spans)*(b//512)
    for src in (held,after):
        rebuilt=bytearray(size)
        for pos,addr,n,res in spans:
            if not res:rebuilt[pos:pos+n]=src[addr:addr+n]
        assert bytes(rebuilt)==body
    zero=size-sum(n for _,_,n,res in spans if not res)
    return kind,b,held,after,ids,stages,truth,spans,zero


def check(exe,what,k,prior,paths):
    from opened_sparse import legacy,restart
    kind,b,held,after,ids,stages,truth,spans,zero=sample(what,k)
    body=truth["large"]
    key,closed=str(ids["large"]),str(ids["closed"])
    expected=sorted((str(ids[name]),0,v) for name,v in truth.items())
    final=stages[3]
    reserved=sum(n for _,_,n,res in spans if res)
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
        for name in (LAYOUT,PROOF,RESERVED):
            assert notes[name]["result"]=="matched"
        assert notes["historical ownership"]["result"]=="unknown"
        assert notes[RESERVED]["reason"].startswith(f"{reserved} logical bytes are zero in 1 unwritten")
        assert ("post-unlink sparse boundaries" in notes)==(what=="apart")
        for runs in (x["content"],x["file"]["runs"]):
            cursor=0
            check=bytearray(len(body))
            for v in runs:
                assert v["offset"]==cursor and v["length"]>0
                cursor+=v["length"]
                if v["state"]=="known_zero":
                    assert not any(v.get(k) for k in ("unit","member","physical")),v
                else:
                    assert v["state"]=="data"
                    check[v["offset"]:cursor]=bytes([1])*v["length"]
            assert cursor==len(body) and check.count(0)==zero
            for pos,_,n,res in spans:
                assert check[pos:pos+n]==bytes([int(not res)])*n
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
        print("ET03n prior",kind,3,4,flush=True)
    if prior and kind=="reserve-apart2k":
        from extstructure import upgrade
        from orphans import LIVE
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            image=root/"held"
            image.write_bytes(held)
            image.chmod(0o400)
            spec=dict(members=[dict(id="data",path=str(image))],target="data")
            upgrade(exe,prior,root,"ext4",spec,[*truth.values(),LIVE],old_version="26")
            assert image.read_bytes()==held
            print("ET03n versions",26,28,len(truth)+1,flush=True)
    if os.getenv("DRE_RESTART_TEST") and kind=="reserve-apart4k":
        restart(exe,after,key,body,truth,"ET03n")
    if paths:assert legacy(paths,kind,after,truth,"ET03n")==set(truth)
    faults(exe,kind,after,ids,b,stages,body,spans)
    print("ET03n checked",kind,len(spans),reserved,len(expected),len(body),
          zero,sum(map(len,truth.values())),flush=True)


def faults(exe,kind,after,ids,b,stages,body,spans):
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

    ri,=[i for i,row in enumerate(spans) if row[3]]
    wi=next(i for i,row in enumerate(spans) if not row[3])
    _,reserved,length,_=spans[ri]
    pos,written,n,_=spans[wi]
    assert length>b and n>b
    count=(length+b-1)//b
    # Residual bytes in preallocated blocks must not be exported, including
    # when the last block is only partly within the logical file.
    altered=bytearray(after)
    altered[reserved:reserved+count*b]=bytes([0x93])*(count*b)
    assert run(altered,"--match-sha256",digest(body))[0]==[(0,body)]
    gap=("--gap",f"{reserved}:{count*b}")
    got,_=run(altered,*gap,"--match-sha256",digest(body))
    assert got==[(0,body)]
    # A gap in a written extent must remain missing, even with a reservation nearby.
    gap=("--gap",f"{written}:{b}")
    got,r=run(after,*gap,*partial)
    expected=[(pos+b,body[pos+b:])]
    if pos:expected.insert(0,(0,body[:pos]))
    assert got==expected and r["summary"]["status"]=="partial",(kind,[(i,len(v)) for i,v in got])
    assert not run(after,*gap,"--match-sha256",digest(body))[0]
    print("ET03n boundaries",kind,1,1,1,1,flush=True)

    refused=0
    def deny(raw):
        nonlocal refused
        got,r=run(raw,*partial)
        assert not got,(kind,refused)
        assert not any(e["check"]==RESERVED for x in r["candidates"] for e in x["evidence"])
        refused+=1

    start=52+12*ri
    for item,field,bit in ((first,start+5,128),(change,start+5,128),(final,start+5,128),
                           (change,57+12*wi,128),(change,start,1),(change,start+4,1),
                           (change,start+8,1),(final,4,1),(change,28,1),(release,start+5,128)):
        altered=bytearray(after)
        altered[item[2]+field]^=bit
        adjust_inode(altered,ids,b,item[1],off)
        if item==release:
            altered[inode(after,ids["large"])+field]^=bit
            fix_inode(altered,ids["large"])
        deny(altered)
    altered=bytearray(after)
    put32(altered,change[2]+start+8,written//b)
    adjust_inode(altered,ids,b,change[1],off)
    deny(altered)
    for i in (0,count-1):
        altered=bytearray(after)
        reseal_bitmap(altered,b,stages,release[0],reserved//b,i,False)
        deny(altered)
    assert refused==13
    print("ET03n conflicts",kind,refused,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    args=[Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0,1,3,4)
    prior=args.pop(0) if len(args) in (1,4) else None
    for what in KINDS:
        for k in (1,2,4):
            check(exe,what,k,prior,args)

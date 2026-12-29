"""ET03o. One unwritten extent filled in place through a retained handle."""
from hashlib import shake_256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from extmeta import inode,u32
from heldmodes import originals
from opened_data import DEFAULT,PROOF,versions
from opened_fragments import LAYOUT
from opened_reservations import KINDS,RESERVED,rows
from orphans import snapshot
from preview import Pair
from releasedmodes import issue,JOURNAL
from xfsphases import require_lab

FILLED="post-unlink reservation conversion"


def blocks(spans,b):
    out={}
    for pos,addr,n,_ in spans:
        for i in range(0,n,b):
            assert pos+i not in out
            out[pos+i]=addr+i
    assert len(set(out.values()))==len(out)
    return out


def sample(what,k):
    kind=f"fill-{what}{k}k"
    b=k*1024
    raw,ids=snapshot(kind+"-pair")
    assert len(raw)==128<<20
    held,after=raw[:64<<20],raw[64<<20:]
    del raw
    size=161201
    truth=originals(kind,b)
    full=shake_256(b"write\x02").digest(size)
    if what=="apart":
        # Only the middle island is written after unlink.
        original=shake_256(b"large").digest(size)
        data=bytearray(size)
        for i,j,src in ((2,4,original),(6,8,full),(9,12,original)):
            data[i*b:j*b]=src[i*b:j*b]
        full=bytes(data)
    truth["large"]=full
    stages=versions(after,ids,b)
    initial,change,final=[rows(after,item[2],b) for item in stages[1:4]]
    assert final==change and not any(s[3] for s in final)
    reserved,=[s for s in initial if s[3]]
    start,_,n,_=reserved
    assert (start,start+n)=={
        "left":(0,4*b),"tail":(9*b,size),"middle":(2*b,5*b),"apart":(6*b,8*b)
    }[what]
    prior=blocks(initial,b)
    assert prior==blocks(final,b)
    expected=({*range(2,4),*range(6,8),*range(9,12)} if what=="apart"
              else set(range((size+b-1)//b)))
    assert set(prior)=={i*b for i in expected}
    for _,_,at in stages[1:4]:
        assert u32(after,at+4)==size and u32(after,at+28)==len(prior)*(b//512)
    for src in (held,after):
        rebuilt=bytearray(size)
        for pos,addr,length,_ in final:
            rebuilt[pos:pos+length]=src[addr:addr+length]
        assert bytes(rebuilt)==full
    zero=size-sum(length for _,_,length,_ in final)
    return kind,b,held,after,ids,stages,truth,initial,final,zero


def check(exe,what,k,prior,paths,make=sample,tag="ET03o",old_version=27):
    fixture=make(what,k)
    kind,b,_,after,ids,stages,truth,initial,spans,zero=fixture
    body=truth["large"]
    low,physical,n,_=next(s for s in initial if s[3])
    remainder=[s for s in spans if s[3]]
    unfilled=sum(s[2] for s in remainder)
    before=blocks([s for s in initial if s[3]],b)
    unused=blocks(remainder,b)
    written=sorted(set(before)-set(unused))
    assert written and written==list(range(written[0],written[-1]+b,b))
    start=written[0]
    reserved=min(written[-1]+b,low+n)-start
    assert reserved==n-unfilled and physical+start-low==before[start]
    assert bool(unfilled)==(make!=sample)
    verify_outputs(exe,what,prior,paths,fixture,[(start,reserved,stages[2][0])],tag,old_version)
    faults(exe,kind,after,ids,b,stages,body,initial,spans,start,reserved,tag)
    print(tag,"checked",kind,len(initial),reserved,len(truth),len(body),
          zero,sum(map(len,truth.values())),len(spans),unfilled,len(remainder),flush=True)


def verify_outputs(exe,what,prior,paths,fixture,conversions,tag,old_version):
    from opened_sparse import legacy,restart
    kind,b,held,after,ids,stages,truth,initial,spans,zero=fixture
    body=truth["large"]
    key,closed=str(ids["large"]),str(ids["closed"])
    expected=sorted((str(ids[name]),0,v) for name,v in truth.items())
    final=stages[3]
    remainder=[s for s in spans if s[3]]
    unfilled=sum(s[2] for s in remainder)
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
        for name in (LAYOUT,PROOF,FILLED):
            assert notes[name]["result"]=="matched"
        assert notes["historical ownership"]["result"]=="unknown"
        if unfilled:
            note=notes[RESERVED]
            assert note["result"]=="matched" and note["reason"].startswith(
                f"{unfilled} logical bytes are zero in {len(remainder)} unwritten")
            assert "remaining unwritten ranges" in note["reason"]
        else:assert RESERVED not in notes
        fills=[e for e in x["evidence"] if e["check"]==FILLED]
        for e,(start,reserved,sequence) in zip(fills,conversions,strict=True):
            assert e["result"]=="matched"
            assert e["reason"].startswith(
                f"{reserved} logical bytes at {start} converted in place at transaction {sequence},")
            assert "original content unverified" in e["reason"]
        assert ("post-unlink sparse boundaries" in notes)==(what in ("apart","sparse"))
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
        print(tag,"prior",kind,3,4,flush=True)
    if prior and kind in ("fill-apart2k","slice-sparse2k","staged-sparse2k"):
        from extstructure import upgrade
        from orphans import LIVE
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            image=root/"held"
            image.write_bytes(held)
            image.chmod(0o400)
            spec=dict(members=[dict(id="data",path=str(image))],target="data")
            upgrade(exe,prior,root,"ext4",spec,[*truth.values(),LIVE],old_version=str(old_version))
            assert image.read_bytes()==held
            print(tag,"versions",old_version,30,len(truth)+1,flush=True)
    if os.getenv("DRE_RESTART_TEST") and kind in ("fill-apart4k","slice-sparse4k","staged-sparse4k"):
        restart(exe,after,key,body,truth,tag)
    if paths:
        old=legacy(paths,kind,after,truth,tag)
        assert set(truth)-{"large"}<=old<=set(truth)


def faults(exe,kind,after,ids,b,stages,body,initial,spans,start,reserved,tag):
    from extmeta import fix_inode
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

    ri,=[i for i,row in enumerate(initial) if row[3]]
    low,addr,_,_=initial[ri]
    pos,n=start,reserved
    addr+=pos-low
    fi,=[i for i,row in enumerate(spans) if row[0]<=pos and pos+n<=row[0]+row[2]]
    count=(n+b-1)//b
    # The converted bytes are data. An unreadable unaligned slice is
    # neither an old reservation nor a sparse zero.
    assert run(after,"--match-sha256",digest(body))[0]==[(0,body)]
    altered=bytearray(after)
    delta=19
    if kind.startswith("slice-short"):delta=53
    if kind.startswith("slice-last"):delta=n-2*b+27
    assert 0<=delta<=n-73
    altered[addr+delta]^=1
    assert not run(altered,"--match-sha256",digest(body))[0]
    gap=("--gap",f"{addr+delta}:73")
    got,r=run(after,*gap,*partial)
    offset=pos+delta
    expected=[(0,body[:offset]),(offset+73,body[offset+73:])]
    assert got==expected and r["summary"]["status"]=="partial",(kind,[(i,len(v)) for i,v in got])
    assert not run(after,*gap,"--match-sha256",digest(body))[0]
    print(tag,"boundaries",kind,1,1,1,1,flush=True)

    refused=0
    def deny(raw):
        nonlocal refused
        got,r=run(raw,*partial)
        assert not got,(kind,refused)
        assert not any(e["check"]==FILLED for x in r["candidates"] for e in x["evidence"])
        refused+=1

    old=52+12*ri
    new=52+12*fi
    for item,field,bit in ((first,old,1),(first,old+4,1),(first,old+8,1),
                           (change,new+5,128),(final,new+5,128),(change,new,1),
                           (change,new+4,1),(change,new+8,1),(final,4,1),
                           (change,28,1),(release,new+5,128)):
        altered=bytearray(after)
        altered[item[2]+field]^=bit
        adjust_inode(altered,ids,b,item[1],off)
        if item==release:
            altered[inode(after,ids["large"])+field]^=bit
            fix_inode(altered,ids["large"])
        deny(altered)
    # Replace the first conversion with an unchanged map. The last
    # revision by itself cannot establish the change of extent state.
    altered=bytearray(after)
    altered[change[2]+40:change[2]+100]=after[first[2]+40:first[2]+100]
    adjust_inode(altered,ids,b,change[1],off)
    deny(altered)
    # A single converted block has only one bitmap bit.
    for i in sorted({0,count-1}):
        altered=bytearray(after)
        reseal_bitmap(altered,b,stages,release[0],addr//b,i,False)
        deny(altered)
    remainder=[i for i,s in enumerate(spans) if s[3]]
    for i in remainder:
        _,unused,length,_=spans[i]
        left=(length+b-1)//b
        # Residual bytes in a still-unwritten range must never be copied.
        altered=bytearray(after)
        altered[unused:unused+left*b]=bytes([0x93])*(left*b)
        assert run(altered,"--match-sha256",digest(body))[0]==[(0,body)]
        assert run(altered,"--gap",f"{unused}:{left*b}","--match-sha256",digest(body))[0]==[(0,body)]
        # A change to a remaining range must not escape either the
        # conversion proof or the per-group release check.
        for item,field,bit in ((change,57,128),(final,56,1),(change,60,1)):
            altered=bytearray(after)
            altered[item[2]+12*i+field]^=bit
            adjust_inode(altered,ids,b,item[1],off)
            deny(altered)
        for bit in sorted({0,left-1}):
            altered=bytearray(after)
            reseal_bitmap(altered,b,stages,release[0],unused//b,bit,False)
            deny(altered)
    if remainder:print(tag,"zero",kind,len(remainder),flush=True)
    assert refused==12+min(count,2)+5*len(remainder)
    print(tag,"conflicts",kind,refused,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    args=[Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0,1,3,4)
    prior=args.pop(0) if len(args) in (1,4) else None
    for what in KINDS:
        for k in (1,2,4):
            check(exe,what,k,prior,args)

"""ET03p. Partial writes inside a single preallocated extent after unlink."""
from hashlib import shake_256
from pathlib import Path
import sys

from extmeta import u32
from heldmodes import originals
from opened_data import versions
from opened_filled import blocks,check
from opened_reservations import rows
from orphans import snapshot
from xfsphases import require_lab

KINDS=("first","last","inner","short","sparse","front")


def sample(what,k):
    kind=f"slice-{what}{k}k"
    b=k*1024
    raw,ids=snapshot(kind+"-pair")
    assert len(raw)==128<<20
    held,after=raw[:64<<20],raw[64<<20:]
    del raw
    size=161201
    initial=shake_256(b"large").digest(size)
    changed=shake_256(b"write\x02").digest(size)
    lo,hi={
        "first":(9*b,12*b),"last":(size-2*b+27,size),"inner":(19*b,21*b),
        "short":(18*b+53,18*b+126),"sparse":(14*b,17*b),"front":(24*b,28*b),
    }[what]
    a,end={"sparse":(2*b,4*b),"front":(28*b,size)}.get(what,(0,9*b))
    p,q={"sparse":(7*b,30*b),"front":(0,28*b)}.get(what,(9*b,size))
    actual=bytearray(size)
    actual[a:end]=initial[a:end]
    actual[lo:hi]=changed[lo:hi]
    truth=originals(kind,b)
    truth["large"]=bytes(actual)
    stages=versions(after,ids,b)
    old,mid,final=[rows(after,item[2],b) for item in stages[1:4]]
    assert mid==final and blocks(old,b)==blocks(final,b)
    assert [(off,off+n,res) for off,_,n,res in old]==sorted([(a,end,False),(p,q,True)])
    # Derive the whole initialized blocks from the write alone. At the
    # two ends an unwritten allocation can survive, and EOF can cut it.
    start=lo//b*b
    stop=min(size,(hi+b-1)//b*b)
    assert [(off,off+n) for off,_,n,res in final if res]==[
        (l,r) for l,r in ((p,start),(stop,q)) if l<r]
    assert all(u32(after,at+4)==size and u32(after,at+28)==len(blocks(old,b))*(b//512)
               for _,_,at in stages[1:4])
    for src in (held,after):
        body=bytearray(size)
        for off,addr,n,res in final:
            if not res:body[off:off+n]=src[addr:addr+n]
        assert body==actual
    zero=size-(end-a)-(stop-start)
    assert zero==size-sum(n for _,_,n,res in final if not res)
    print("ET03p fixture",kind,hi-lo,stop-start,zero,flush=True)
    return kind,b,held,after,ids,stages,truth,old,final,zero


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    args=[Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0,1,3,4)
    prior=args.pop(0) if len(args) in (1,4) else None
    for what in KINDS:
        for k in (1,2,4):
            check(exe,what,k,prior,args,make=sample,tag="ET03p",old_version=28)

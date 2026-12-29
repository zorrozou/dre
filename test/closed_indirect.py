"""ET03g. Retained same-commit indirect page on an earlier linked inode."""
import sys
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import digest
from baseline import run_one,store_image
from copylimit import PART
from extmeta import inode,put32,u16,u32
from heldmodes import originals,MODES,OLD
from journalring import be
from orphans import snapshot
from preview import Pair
from releasedmodes import JOURNAL,issue,retained,adjust_inode,update
from xfsphases import require_lab

CASES=("indirect1k","indirect2k","indirect","file","chain","inline")


def older(paths,later,truth,b,kind):
    if not paths:return
    evidence,runner,old=paths
    assert digest(old.read_bytes())==OLD
    with TemporaryDirectory(dir=evidence) as td:
        img=store_image(Path(td),"input",later,truth,sparse=True)
        for mode in MODES:
            out=run_one(img,"old-"+mode,[runner,old,"--"+mode,"$OUT","$INPUT"],truth,
                lambda s:not s.endswith((".csv",".json",".jsonl",".log")),create=True)
            assert out["exit"]==0
            if kind.startswith("indirect") or mode!="journal":assert not out["confirmed"]
            else:assert set(out["confirmed"])==truth.keys()
        print("ET03g old",kind,b,0 if kind.startswith("indirect") else 4,flush=True)


def changes(before,later,b,ids):
    # Only the occupied prefix of the new, unwrapped test journal is needed.
    log=inode(later,8)
    assert not u32(later,log+32)&0x80000
    pages=[u32(later,log+40+i*4) for i in range(12)]
    more=u32(later,log+88)*b
    head=be(later,pages[0]*b+88)
    assert 12<head<12+b//4
    pages.extend(u32(later,more+4*i) for i in range(head-11))
    assert len(set(pages))==len(pages)
    records=retained(later,b,pages)
    slot=inode(before,ids["large"])
    target,off=divmod(slot,b)
    indirect=u32(before,slot+88)
    assert indirect
    seq,=[s for s,no in records if no==indirect]
    root=records[seq,target]
    page=records[seq,indirect]
    assert u32(later,root[2]+off+88)==indirect
    assert later[page[2]:page[2]+b]==before[indirect*b:(indirect+1)*b]
    for field in (4,28,40,88,100,144):
        buf=bytearray(later)
        buf[root[2]+off+field]^=1
        adjust_inode(buf,ids,b,root,off)
        yield "inode-"+str(field),buf
    count=(u32(before,slot+4)+b-1)//b-12
    for i,(idx,no) in enumerate(((0,0),(0,indirect),(0,u32(before,slot+40)),(0,u32(later,page[2]+4)),
           (0,pages[0]),(0,len(later)//b),(count,u32(later,page[2])))):
        buf=bytearray(later)
        put32(buf,page[2]+idx*4,no)
        update(buf,b,page)
        yield "pointer-"+str(i),buf
    first=u32(later,1024+20)
    group=(indirect-first)//u32(later,1024+32)
    bitmap=u32(later,(first+1)*b+group*max(32,u16(later,1024+254)))
    rec=records[seq,bitmap]
    buf=bytearray(later)
    buf[rec[2]]^=4
    update(buf,b,rec)
    yield "allocation",buf


def exercise(exe,kind,paths):
    data,ids=snapshot(kind+"-pair")
    assert len(data)==128<<20
    before,later=data[:64<<20],data[64<<20:]
    del data
    b=1024<<u32(before,1024+24)
    truth=originals(kind,b)
    expected=sorted((str(ids[k]),0,v) for k,v in truth.items())
    older(paths,later,truth,b,kind)
    key=str(ids["large"])
    indirect=kind.startswith("indirect")
    def check(raw,limited=False):
        with TemporaryDirectory() as td:
            j=Pair(exe,Path(td),raw)
            if limited:
                _,r,got=issue(j,(*JOURNAL,PART))
                assert sorted(got)==[(n,o,v[:12*b] if n==key else v) for n,o,v in expected],[(n,o,len(v)) for n,o,v in got]
                assert r["summary"]["status"]=="partial"
                assert not any(z["check"]=="indirect ownership" for x in r["candidates"] for z in x["evidence"])
                return
            for opts in (JOURNAL,("--driver","ext4")):
                p,r,got=issue(j,opts)
                assert sorted(got)==expected and r["summary"]["status"]=="completed"
                assert j.run(p,"resume")["receipts"]==r["receipts"]
                marked={x["file"]["key"]["object"] for x in r["candidates"] if any(
                    z["check"]=="indirect ownership" and z["result"]=="matched" for z in x["evidence"])}
                assert marked==({key} if indirect else set()),marked
            assert j.src.read_bytes()==raw
    check(later)
    bound=0
    if indirect:
        for label,raw in changes(before,later,b,ids):
            print("variation",kind,label,flush=True)
            check(raw,True)
            bound+=1
        assert bound==14
    print("ET03g case",kind,b,4,sum(map(len,truth.values())),bound,
          len(truth["large"])-12*b if indirect else 0,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    paths=[Path(a).resolve(strict=True) for a in sys.argv[2:]]
    for case in CASES:exercise(exe,case,paths)

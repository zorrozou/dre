"""ET03f. Check the same inode before and after its last close."""
import sys
import struct
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import digest
from baseline import run_one,store_image
from copylimit import files,PART
from extmeta import crc,seed,inode,u16,u32,put16,put32
from historical import physical_pages
from journalring import be,put
from heldmodes import originals,extents,MODES,OLD
from orphans import snapshot
from preview import Pair
from xfsphases import require_lab

CASES=("held1k","held2k","held4k")


def older(paths,later,truth,b):
    if not paths:return
    evidence,runner,old=paths
    assert digest(old.read_bytes())==OLD
    with TemporaryDirectory(dir=evidence) as td:
        img=store_image(Path(td),"input",later,truth,sparse=True)
        for mode in MODES:
            out=run_one(img,"old-"+mode,[runner,old,"--"+mode,"$OUT","$INPUT"],truth,
                lambda s:not s.endswith((".csv",".json",".jsonl",".log")),create=True)
            assert out["exit"]==0
            assert set(out["confirmed"])==(truth.keys() if mode=="journal" else set())
            if mode=="aggressive":
                items=[x for x in out["items"] if x.get("role")=="payload" and not x.get("alias")]
                item,=items
                body=(img.parent/("old-"+mode)/"out"/item["name"]).read_bytes()
                assert len(body)==20*b and body==truth["large"][:20*b]
        print("ET03f old",b,4,6,6*b,flush=True)


JOURNAL=("--driver","ext4","--method","journal")

def issue(j,opts):
    p=j.plan(*opts)
    r=j.run(p)
    got=files(j.target/("job-"+p["id"]),r)
    obj={x["id"]:x for x in r["candidates"] or []}
    return p,r,[(obj[a["candidate_id"]]["file"]["key"]["object"],a["logical"]["offset"],v)
                for a,v in got]

def exercise(exe,kind,paths):
    raw,ids=snapshot(kind+"-pair")
    assert len(raw)==128<<20
    earlier,later=raw[:64<<20],raw[64<<20:]
    del raw
    b=1024<<u32(earlier,1024+24)
    blocks=extents(earlier,ids,b)
    truth=originals(kind,b)
    want=sorted((str(ids[k]),0,body) for k,body in truth.items())
    assert earlier[1128:1144]==later[1128:1144]
    for name in truth:
        a=inode(later,ids[name])
        assert a==inode(earlier,ids[name])
        assert not u16(later,a+26) and u32(later,a+20)>0
        assert later[a+100:a+104]==earlier[a+100:a+104]
    older(paths,later,truth,b)
    with TemporaryDirectory() as t:
        j=Pair(exe,Path(t),earlier)
        _,_,held=issue(j,("--driver","ext4","--method","orphan"))
        assert sorted(held)==sorted(row for row in want if row[0]!=str(ids["closed"]))
    with TemporaryDirectory() as t:
        j=Pair(exe,Path(t),later)
        for mode in (*MODES,"default","all"):
            opts=[] if mode=="default" else ["--method",mode]
            if mode=="all":opts=[v for m in MODES for v in ("--method",m)]
            p,r,got=issue(j,("--driver","ext4",PART,*opts))
            assert j.run(p,"resume").get("receipts")==r.get("receipts")
            if mode in ("journal","default","all"):
                assert sorted(got)==want
                if mode=="all":
                    progress,=r["filesystems"]
                    assert progress["suppressed_bytes"]==6*b and progress["suppressed_fragments"]==1
                    if r["summary"]["status"]!="completed":
                        assert progress["issues"] and all(x["check"]=="detached extent scan" and
                            "unavailable allocation group" in x["reason"] for x in progress["issues"])
                else:assert r["summary"]["status"]=="completed"
                if mode=="journal":
                    matched={x["file"]["key"]["object"] for x in r["candidates"] if any(
                        f["check"]=="orphan release" and f["result"]=="matched" for f in x["evidence"])}
                    assert matched=={str(ids[k]) for k in ("large","short","empty")}
            elif mode=="aggressive":
                assert sorted((o,v) for _,o,v in got)==[(i*b,bytes([i])*b) for i in (1,4,7,11,14,19)]
                assert all(a["file"].endswith(".part") for a in r["receipts"])
            elif mode=="normal" and kind=="held1k":assert got==[(str(ids["short"]),0,truth["short"])]
            else:assert not got
        p,r,got=issue(j,(*JOURNAL,"--save-index"))
        assert sorted(got)==want
        idx=r["summary"]["index_id"]
        _,_,got=issue(j,(*JOURNAL,"--from-index",idx,"--object",str(ids["large"])))
        assert got==[(str(ids["large"]),0,truth["large"])]
        assert j.src.read_bytes()==later
    print("ET03f case",b,4,sum(map(len,truth.values())),3,6,6*b,flush=True)
    controls(exe,kind,later,b,blocks,truth,ids)


def retained(raw,b,pages=None):
    # Unwrapped, checksummed V3 descriptors in just these test images.
    if pages is None:pages=physical_pages(raw)
    head=be(raw,pages[0]*b+88)
    assert 0<head<len(pages)
    found={}
    for j in range(1,head):
        desc=pages[j]*b
        if be(raw,desc)!=0xc03b3998 or be(raw,desc+4)!=1:continue
        seq=be(raw,desc+8)
        pos=desc+12
        while True:
            target,flags,hi,check=struct.unpack_from(">IIII",raw,pos)
            j+=1
            assert j<head and not hi and not flags&1
            page=pages[j]*b
            assert (seq,target) not in found
            found[seq,target]=(desc,pos,page)
            if flags&8:break
            pos+=16 if flags&2 else 32
    return found


def update(buf,b,record):
    desc,pos,page=record
    uuid=crc(buf[1128:1144])
    tag=crc(buf[desc+8:desc+12],uuid)
    put(buf,pos+12,crc(buf[page:page+b],tag))
    put(buf,desc+b-4,0)
    put(buf,desc+b-4,crc(buf[desc:desc+b],uuid))


def adjust_inode(buf,ids,b,record,offset,name="large"):
    start=record[2]+offset
    size=u16(buf,1024+88)
    put16(buf,start+124,0)
    put16(buf,start+130,0)
    initial=crc(struct.pack("<II",ids[name],u32(buf,start+100)),seed(buf))
    check=crc(buf[start:start+size],initial)
    put16(buf,start+124,check&65535)
    put16(buf,start+130,check>>16)
    update(buf,b,record)


def variants(raw,ids,b):
    records=retained(raw,b)
    number=ids["large"]
    target,offset=divmod(inode(raw,number),b)
    opened=[s for (s,no),(_,_,page) in records.items() if no==target and
        not u16(raw,page+offset+26) and u32(raw,page+offset+4)==161201]
    unlink,last=min(opened),max(opened)
    release=min(s for s,no in records if no==target and s>last)
    assert len(opened)>=3
    rec=records[opened[1],target]
    loc=rec[2]+offset
    for field in (4,16,40,100,144):
        bad=bytearray(raw)
        bad[loc+field]^=1
        adjust_inode(bad,ids,b,rec,offset)
        yield "field-"+str(field),bad
    rec=records[release,target]
    bad=bytearray(raw)
    bad[rec[2]+offset+12]^=1
    adjust_inode(bad,ids,b,rec,offset)
    yield "terminal",bad
    first=u32(raw,1024+20)
    table=(first+1)*b
    bitmap=u32(raw,table+4)
    # A new outer journal tag does not establish integrity of the bitmap.
    for phase,seq in (("before",max(s for s,no in records if no==bitmap and s<unlink)),("after",release)):
        bad=bytearray(raw)
        rec=records[seq,bitmap]
        bad[rec[2]+(number-1)//8]^=1<<((number-1)%8)
        update(bad,b,rec)
        yield "bitmap-"+phase,bad
    if b==2048:
        for seq,value in ((unlink,0),(last,0),(release,number)):
            bad=bytearray(raw)
            rec=records[seq,first]
            sb=rec[2]+1024
            put32(bad,sb+232,value)
            put32(bad,sb+1020,crc(bad[sb:sb+1020]))
            update(bad,b,rec)
            yield "head-"+str(seq),bad
    else:
        n=u32(raw,1024+0x280)
        generation=u32(raw,inode(raw,n)+100)
        # The kernel can allocate the three simultaneous orphans on
        # different pages. Only changed pages appear in a given commit.
        def pages(seq):
            for (s,no),r in records.items():
                if s==seq and u32(raw,r[2]+b-8)==0x0b10ca04:
                    yield no,r
        target,slot=next((no,i) for no,r in pages(unlink)
                         for i in range(0,b-8,4) if u32(raw,r[2]+i)==number)
        for seq,value in ((unlink,0),(last,0),(release,number)):
            bad=bytearray(raw)
            loc,at=target,slot
            if seq==last and (seq,target) not in records:
                # The original page remains in effect. Insert a conflicting
                # copy on a different, actually committed orphan page.
                loc,at=next((no,i) for no,r in pages(seq)
                            for i in range(0,b-8,4) if not u32(raw,r[2]+i))
                assert loc!=target
                value=number
            rec=records[seq,loc]
            pos=rec[2]
            initial=crc(struct.pack("<IIQ",n,generation,loc),seed(raw))
            assert u32(bad,pos+b-4)==crc(bad[pos:pos+b-8],initial)
            assert u32(bad,pos+at)==(0 if value else number)
            put32(bad,pos+at,value)
            put32(bad,pos+b-4,crc(bad[pos:pos+b-8],initial))
            update(bad,b,rec)
            yield "other-page" if loc!=target else "slot-"+str(seq),bad

def controls(exe,kind,later,b,blocks,truth,ids):
    from ext4 import tool
    def run(raw,*extra):
        with TemporaryDirectory() as td:
            j=Pair(exe,Path(td),raw)
            p,r,got=issue(j,(*JOURNAL,PART,*extra))
            assert j.src.read_bytes()==raw
            assert (str(ids["closed"]),0,truth["closed"]) in got
            return [(o,v) for n,o,v in got if n==str(ids["large"])]

    total=0
    for label,data in variants(later,ids,b):
        assert not run(data),label
        total+=1
    assert total==11
    pos=blocks[7]
    src=truth["large"]
    expected=[(0,src[:7*b]),(8*b,src[8*b:])]
    assert run(later,"--gap",f"{pos}:{b}","--join-fragments")==expected
    with TemporaryDirectory() as td:
        img=Path(td)/"mark.img"
        img.write_bytes(later)
        tool("debugfs","-w","-R",f"setb {pos//b}",img)
        changed=bytearray(img.read_bytes())
        changed[pos:pos+b]=b"X"*b
        assert run(changed,"--join-fragments")==expected
    print("ET03f faults",b,total,2,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    paths=[Path(a).resolve(strict=True) for a in sys.argv[2:]]
    for case in CASES:exercise(exe,case,paths)

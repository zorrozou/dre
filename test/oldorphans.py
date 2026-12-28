"""Held-open deletions in a previous ext4, checked against a replacement."""
import hashlib
import os
from pathlib import Path
import struct
import sys
import tempfile
import uuid

from acceptance import digest
from extbackup import positions
from extmeta import (block_size, crc, fix_inode, inode, inode_seed,
                     put16, put32, u16, u32)
from formerlog import args, reformat
from indexed import deny
from orphans import HELD, snapshot
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import require_lab, write_at

METHOD = "prior-orphan"
CASES = ("prior4k","prior2k","prior1k","prior32","priorsmall","priortree")


def volume_id(raw):
    return str(uuid.UUID(bytes=raw[1128:1144]))


def want(case,ids):
    files = dict(zip(("large","short","empty"),HELD))
    if case=="priortree":
        data = bytearray(len(files["large"]))
        for i in range(9):
            data[8192*i:8192*i+4096] = hashlib.shake_256(bytes([i])).digest(4096)
        files["large"] = bytes(data)
    return {ids[k]:v for k,v in files.items()}


def pages(raw):
    start = inode(raw,u32(raw,1664))
    assert u16(raw,start+40)==0xf30a and u16(raw,start+46)==0
    result = []
    for i in range(u16(raw,start+42)):
        p = start+52+12*i
        assert u32(raw,p)==len(result)
        result.extend(range(u32(raw,p+8),u32(raw,p+8)+u16(raw,p+4)))
    assert len(result)*block_size(raw)==u32(raw,start+4)
    return result


def verify(r,b,wanted):
    entries = {c["id"]:int(c["file"]["key"]["object"]) for c in r.get("candidates") or []}
    for c in r.get("candidates") or []:
        f = c["file"]
        assert f["status"]=="historical" and not f.get("links") and c["version"]==METHOD
        assert any(v["check"]=="prior orphan membership" and v["result"]=="listed" for v in f["evidence"])
    receipts = r.get("receipts") or []
    assert len(b)==len(receipts) and sorted(b)==sorted(wanted.values()), (list(map(len,b)),r["filesystems"])
    for item,value in zip(receipts,b):
        assert item["verified"] and item["sha256"]==digest(value)
        assert value==wanted[entries[item["candidate_id"]]]


def baseline(exe,raw,ids,case,fmt):
    image = reformat(raw,fmt)
    expected = want(case,ids)
    # Reformatters can place their own tables over one or more old pages.
    # Establish this independently of the engine, including list tail CRCs.
    bs,n = block_size(raw),u32(raw,1664)
    labels = [inode(raw,n)] + [p*bs for p in pages(raw)]
    if any(image[o:o+(256 if i==0 else bs)]!=raw[o:o+(256 if i==0 else bs)]
           for i,o in enumerate(labels)):
        expected = {}
    opts = args(volume_id(raw),fmt,METHOD)
    with tempfile.TemporaryDirectory() as tmp:
        job = Job(exe,Path(tmp),"ext4",image)
        r,b = job.run(*opts)
        verify(r,b,expected)
        if case=="priorsmall" and fmt=="exfat":
            assert "reserved alignment padding" in str(r["candidates"])
        if case=="priortree":
            large = next(c for c in r["candidates"] if c["file"]["key"]["object"]==str(ids["large"]))
            assert len([x for x in large["content"] if x["state"]=="known_zero"])==9
        if case=="prior4k" and fmt=="exfat":
            r,b = job.run(*opts,"--list-only","--save-index")
            assert len(r["candidates"])==3 and not b
            key = r["summary"]["index_id"]
            for other in (args(volume_id(raw),"ntfs",METHOD),args(str(uuid.UUID(int=1)),fmt,METHOD),
                          args(volume_id(raw),fmt,"prior-journal"),("--method","orphan")):
                deny(job,*other,"--from-index",key)
            r,b = job.run(*opts,"--from-index",key,"--object",str(ids["short"]))
            assert b==[HELD[1]] and r["summary"]["reused_index"]==key
            r,b = job.run(*opts,"--directory","unknown")
            assert not b
            r,b = job.run(*opts,"--object",str(ids["short"]))
            assert b==[HELD[1]]
            r,b = job.run(*opts,"--match-sha256",digest(HELD[0]))
            assert b==[HELD[0]]
            r,b = job.run(*opts,"--match-sha256","0"*64)
            assert not b
            for bad in (opts[:2],opts[:4],opts[2:],(*opts,"--include-live"),
                        (*opts,"--method","journal"),(*opts,"--method","prior-journal"),
                        (*opts,"--expect-extent-sha256","15:1:65:"+digest(HELD[1])),
                        (*opts,"--probe-backups"),(*opts,"--prior-block-size","4096")):
                job.plan(*bad,fail=True)
    print("ET06b.6",case,fmt,len(expected),sum(map(len,expected.values())),flush=True)
    return image,len(expected)


def test_faults(exe,raw,ids,image,case):
    bs = block_size(raw)
    assert bs==4096
    ident = volume_id(raw)
    opts = args(ident,"exfat",METHOD)
    good = want(case,ids)
    large,small,empty = [ids[k] for k in ("large","short","empty")]
    count = 0
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        job = Job(exe,root,"ext4",image)
        path = root/"source"

        def attempt(note,changes=(),omit=(),options=opts,extra=(),check=None):
            nonlocal count
            for off,value in changes:
                write_at(path,off,value)
            try:
                r,b = job.run(*options,*extra)
                if check:
                    check(r,b)
                else:
                    verify(r,b,{n:x for n,x in good.items() if n not in omit})
            except Exception as exc:
                raise AssertionError((case,note)) from exc
            finally:
                for off,value in changes:
                    write_at(path,off,image[off:off+len(value)])
            count+=1

        def flip(o):
            return o,bytes([image[o]^1])

        def changed(n,off,value,width=4):
            start = inode(raw,n)
            data = bytearray(raw)
            assert data[start:start+256]==image[start:start+256]
            data[start+off:start+off+width] = value.to_bytes(width,"little")
            fix_inode(data,n)
            return start,data[start:start+256]

        if case=="priortree":
            at = inode(raw,large)
            assert u16(raw,at+46)==1
            leaf = u32(raw,at+56)*bs
            attempt("external extent checksum",[flip(leaf+bs-1)],[large])
            attempt("index missing",omit=[large],extra=("--gap",f"{leaf}:1"))
            attempt("index aliases list",[changed(large,56,pages(raw)[0])],[large])
            attempt("wrong block count",[changed(large,28,0)],[large])
            return count
        if case=="priorsmall":
            at = inode(raw,small)
            assert u32(raw,at+32)&0x10000000 and u32(image,80)+u32(image,84)<at//512<u32(image,88)
            attempt("damaged inline bytes",[flip(at+52)],[small])
            attempt("dirty backup stops padding exception",[flip(12*512+106+1)],[small])
            attempt("invalid inline length",[changed(small,4,999)],[small])
            return count

        listno = u32(raw,1664)
        listblocks = pages(raw)
        where = {}
        for page in listblocks:
            for i in range(page*bs,(page+1)*bs-8,4):
                if u32(raw,i):
                    where[u32(raw,i)] = i
        assert set(where)==set(good)

        def names(changes):
            result = []
            for page in listblocks:
                at = bs*page
                b = bytearray(raw[at:at+bs])
                for n,new in changes.items():
                    if at<=where[n]<at+bs:
                        put32(b,where[n]-at,new)
                if b==raw[at:at+bs]:
                    continue
                seed = crc(struct.pack("<Q",page),inode_seed(raw,listno))
                put32(b,bs-4,crc(b[:-8],seed))
                result.append((at,b))
            return result

        with tempfile.TemporaryDirectory() as loc:
            old = Path(loc)/"before"
            old.write_bytes(raw)
            copies = [p for k,p in positions(old,bs)]
        assert len(copies)>=3
        def header(change,byte):
            at = copies[0]
            data = bytearray(image[at:at+1024])
            data[change]^=byte
            put32(data,1020,crc(data[:1020]))
            return at,data
        attempt("foreign copy",[header(104,1)])
        attempt("same UUID, different geometry",[header(0x280,1)],good)
        attempt("bad GDT",[flip(copies[0]+bs+30)])
        attempt("one GDT",[flip(p+bs+30) for p in copies[1:]],good)
        attempt("one header",[flip(p+1020) for p in copies[1:]],good)
        attempt("wrong current",options=args(ident,"ntfs",METHOD),omit=good)
        attempt("wrong former",options=args(str(uuid.UUID(int=1)),"exfat",METHOD),omit=good)
        attempt("one MiB",omit=good,extra=("--read",f"0:{1<<20}"))
        attempt("list inode checksum",[flip(inode(raw,listno)+124)],good)
        attempt("list first page",[flip(listblocks[0]*bs)],good)
        attempt("list last page",[flip((listblocks[-1]+1)*bs-1)],good)
        attempt("missing page",omit=good,extra=("--gap",f"{listblocks[-1]*bs}:1"))
        for name,n in [("duplicate",large),("reserved",listno),("bad",u32(raw,1024)+1)]:
            attempt(name,names({small:n}),good)
        attempt("verified empty",names({n:0 for n in good}),good)
        attempt("only empty",names({small:0,large:0}),[small,large])
        attempt("one broken inode",[flip(inode(raw,large)+124)],[large])
        attempt("unconfirmed deletion",[changed(small,26,1,2)],[small])
        attempt("old dtime",[changed(small,20,1)],[small])
        attempt("size raised",[changed(empty,28,8)],[empty])
        attempt("transformed",[changed(large,32,u32(raw,inode(raw,large)+32)|0x800)],[large])
        attempt("data points to list",[changed(small,60,listblocks[0])],[small])
        attempt("data points to old journal",[changed(small,60,u32(raw,1024+288))],[small])
        attempt("data points to old table",[changed(small,60,inode(raw,large)//bs)],[small])
        first = u32(raw,inode(raw,large)+60)
        attempt("overlap",[changed(small,60,first)],[small,large],extra=("--allow-partial",))
        start,b = changed(small,60,first)
        old = bytearray(raw)
        old[start:start+len(b)] = b
        put16(old,start+26,1)
        fix_inode(old,small)
        attempt("linked alias",[(start,old[start:start+len(b)])],[small,large])

        stride = 1<<image[108]
        unit = stride<<image[109]
        heap = u32(image,88)*stride
        rootat = heap+(u32(image,96)-2)*unit
        [entry] = [i for i in range(rootat,rootat+unit,32) if image[i]==0x81]
        bitmap = heap+(u32(image,entry+20)-2)*unit
        assert unit==bs
        def used(block):
            bit = block-heap//bs
            at = bitmap+bit//8
            assert bit>=0 and not image[at]&(1<<(bit%8))
            return at,bytes([image[at]|(1<<(bit%8))])
        for k in (0,3,len(good[large])//bs):
            lo,hi = k*bs,min((k+1)*bs,len(good[large]))
            change = [used(first+k),((first+k)*bs,b"X"*bs)]
            attempt("current owner",change,[large])
            def partial(r,b):
                [c] = [c for c in r["candidates"] if c["file"]["key"]["object"]==str(large)]
                assert c["grade"]=="partial" and c["disposition"]=="fragments"
                assert [(s["offset"],s["length"])for s in c["content"] if s["state"]=="missing"]==[(lo,hi-lo)]
                ranges = {i:x for i,x in [(0,good[large][:lo]),(hi,good[large][hi:])] if x}
                actual = {row["logical"]["offset"]:value for row,value in zip(r["receipts"],b)
                          if row["candidate_id"]==c["id"]}
                assert actual==ranges and len(b)==len(ranges)+2
            attempt("safe pieces",change,extra=("--allow-partial",),check=partial)
        attempt("metadata cannot verify data",[((first+3)*bs,b"X"*bs)],
                extra=("--match-sha256",digest(good[large])),omit=good)
        assert digest(path.read_bytes())==digest(image)
    return count


def replay(exe,raw,ids,image):
    worker = Path(os.environ["DRE_RESTART_TEST"])
    opts = args(volume_id(raw),"exfat",METHOD)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root,b"!"*513+image+b"!"*((4<<20)-513),1<<20,4)
        ref = None
        for stage in ("direct","probe","filesystem-batch","validated","writing","published","index-ready"):
            j = Restart(exe,worker,root/stage,spec,("--driver","ext4"))
            p = j.plan(*opts,"--read",f"513:{len(image)}","--save-index")
            if stage=="direct":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r = j.report(p)
            verify(r,j.files(p,r),want("priortree",ids))
            if ref is None:
                ref = r
            compare(r,ref)
            j.call("resume",p)
            compare(j.report(p),ref)
    print("ET06b.6 four sources, offset 513 and six stops",flush=True)


def run(exe):
    require_lab()
    total = faults = 0
    for case in CASES:
        raw,ids = snapshot(case)
        assert len(raw)==64<<20 and len(ids)==5
        received = 0
        for fmt in ("exfat","fat","ntfs"):
            image,count = baseline(exe,raw,ids,case,fmt)
            received+=count
            if fmt=="exfat" and case in ("prior4k","priorsmall","priortree"):
                faults+=test_faults(exe,raw,ids,image,case)
                if case=="priortree":
                    replay(exe,raw,ids,image)
        assert received>=3
        total+=received
    print("ET06b.6",len(CASES)*3,"cases",total,"files",faults,"controls",flush=True)


if __name__=="__main__":
    run(Path(sys.argv[1]).resolve())

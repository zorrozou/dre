"""Crash views assembled from private copies of kernel journal transactions."""
import os
from pathlib import Path
import struct
import sys
import tempfile

from extentdigest import create, actual, expected, flags, MAGIC
from extmeta import block_size, crc, fix_super, inode, put16, put32, u16, u32
from formerlog import log_blocks
from journalring import be, put
from selectfiles import Job

METHOD = ("--method","replay-journal")


def pin(log,start,sequence,head=0):
    put(log,24,sequence)
    put(log,28,start)
    put(log,88,head)
    put(log,252,0)
    put(log,252,crc(log[:1024]))


class Origin:
    def __init__(self,bs,mode="extent"):
        self.bs = bs
        x,y,records = create(bs,mode)
        self.ids = records
        self.original = x
        self.want = {k:expected(bs,k) for k in records if k!="unused"}
        self.main = records["stream"]
        self.slots = log_blocks(y)
        assert self.slots==log_blocks(x)
        self.places = {k:actual(x,records[k],v)[0] for k,v in self.want.items()}
        self.target = flags(self.main,u32(x,inode(x,self.main)+100),self.want['stream'])
        buf = bytearray(x)
        for places in self.places.values():
            for pos in places.values():
                buf[pos:pos+bs] = b"!"*bs
        self.base = buf
        assert u32(buf,1120)&4
        self.pages = [y[t:t+bs] for t in self.slots]
        self.head = be(self.pages[0],88)
        self.sequence = be(self.pages[1],8)
        assert self.sequence>0 and be(self.pages[1],4)==1 and be(self.pages[self.head-1],4)==2
        self.seed = crc(self.pages[0][48:64])
        self.image = self.compose()

    def compose(self,changes=None,*,pages=None,start=1,seq=None,anchor=0):
        buf = bytearray(self.base)
        pages = list(self.pages if pages is None else pages)
        for k,val in (changes or {}).items():
            pages[k] = val
        pages[0] = bytearray(pages[0])
        pin(pages[0],start,self.sequence if seq is None else seq,anchor)
        for pos,b in zip(self.slots,pages,strict=True):
            assert len(b)==self.bs
            buf[pos:pos+self.bs] = b
        return bytes(buf)


def verify(src,r,body,image=None,only=False,partial=False):
    expected_bodies = [src.want["stream"]] if only else list(src.want.values())
    assert sorted(body)==sorted(expected_bodies), (list(map(len,body)),r["filesystems"])
    if image is None:
        image = src.image
    slots = set(src.slots)
    if not only:
        assert r["filesystems"][0]["status"]==("partial" if partial else "completed")
    proof = "incomplete tail "+str(partial).lower()
    rows = {c["id"]:c for c in r["candidates"]}
    for rec,b in zip(r["receipts"],body,strict=True):
        c = rows[rec["candidate_id"]]
        assert c["version"].startswith("replay-")
        assert any(e["check"]=="ext4 read-only replay" and proof in e["reason"] for e in c["evidence"])
        assert not any(x.get("proven") for x in c["file"].get("links")or[])
        names = [key for key,v in src.want.items() if v==b]
        assert len(names)==1
        name = names[0]
        assert int(c["file"]["key"]["object"])==src.ids[name]
        prefixes = 0
        for x in c["file"]["runs"]:
            at,n = x["offset"],x["length"]
            if x["state"]=="known_zero":
                assert name=="empty-tail" and b[at:at+n]==bytes(n)
                continue
            pos = x["physical"]
            assert x["state"]=="data" and pos-pos%src.bs in slots
            assert image[pos:pos+n]==b[at:at+n]
            if "header prefix" in x.get("reason",""):
                assert n==4 and b[at:at+n]==MAGIC
                prefixes+=1
        assert prefixes==(3 if name=="escape" else 0)


def base(exe,src):
    from indexed import deny
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe,root,"ext4",src.image)
        r,b = j.run(*METHOD)
        verify(src,r,b)
        r,b = j.run(*METHOD,*src.target)
        verify(src,r,b,only=True)
        r,b = j.run("--method","replay")
        verify(src,r,b)
        r,b = j.run(*METHOD,"--list-only","--save-index")
        assert not b
        key = r["summary"]["index_id"]
        r,b = j.run(*METHOD,"--from-index",key)
        verify(src,r,b)
        deny(j,"--method","journal","--from-index",key)
        deny(j,"--method","replay-orphan","--from-index",key)
        for more in [("--method","journal"),("--method","orphan"),("--method","normal"),("replay",),("--method","replay")]:
            j.plan(*METHOD,*more,fail=True)
        j.plan("--method","replay-empty",*src.target,fail=True)
        for mode in ("journal","normal","replay-empty","replay-orphan"):
            r,b = j.run("--method",mode)
            assert not b,mode
        assert (root/"source").read_bytes()==src.image
    assert all(src.image[p:p+src.bs]==b"!"*src.bs for places in src.places.values() for p in places.values())
    print("ET05b.2",src.bs,"three files",sum(map(len,src.want.values())),
          "bytes, original locations overwritten, checked every journal slice, target, index",flush=True)


def controls(exe,src):
    from xfsdevices import write_at

    b = src.bs
    p = src.pages
    h = src.head
    count = 0
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe,root,"ext4",src.image)
        path = root/"source"
        def trial(name,edits=(),extra=(),accepted=False,incomplete=False):
            nonlocal count
            new = bytearray(src.image)
            for pos,value in edits:
                new[pos:pos+len(value)]=value
                write_at(path,pos,value)
            try:
                r,files = j.run(*METHOD,*extra)
                if accepted:
                    verify(src,r,files,new,partial=incomplete)
                else:
                    assert not files,(name,list(map(len,files)),r["filesystems"])
                count+=1
            finally:
                for pos,value in edits:
                    write_at(path,pos,src.image[pos:pos+len(value)])
        def patch(i,page):
            return src.slots[i],page
        def flip(i,off):
            pos = src.slots[i]+off
            return pos,bytes([src.image[pos]^1])
        def head(start=1,seq=src.sequence,anchor=0,edits=()):
            x = bytearray(p[0])
            for off,v in edits:
                put(x,off,v)
            pin(x,start,seq,anchor)
            return [patch(0,x)]
        for index in (0,1,2,h-2):
            trial("bad CRC", [flip(index,126)])
        for desc,edits in [
                ("idle contradiction",head(0)),("stale",head(1,src.sequence+1)),
                ("middle",head(2)),("head",head(1,src.sequence,3)),("short",head(edits=[(16,len(p)-1)])),
                ("unsupported",head(edits=[(40,0)])),("foreign",head(edits=[(48,0)])),
                ("owner",head(edits=[(64,2)])),("error",head(edits=[(32,1)]))]:
            trial(desc,edits)
        for k in (0,1,2,h-1,h,len(p)-1):
            trial("gap",extra=("--gap",f"{src.slots[k]+23}:1"))
        # Even if the old source has become unreadable, journal copies
        # remain independent physical evidence.
        trial("lost original",extra=("--gap",f"{src.places['stream'][0]+11}:1"),accepted=True)
        for i in (2,7):
            trial("duplicate", [patch(h+i,p[1])])
        desc = bytearray(p[1])
        put(desc,12,src.slots[0]//b)
        put(desc,b-4,0)
        put(desc,b-4,crc(desc,src.seed))
        trial("self reference",[patch(1,desc)])
        desc = bytearray(p[1])
        put(desc,12,len(src.image)//b)
        put(desc,b-4,0)
        put(desc,b-4,crc(desc,src.seed))
        trial("past volume",[patch(1,desc)])
        # Build an independent, authenticated trailing write and commit.
        seq = (be(p[h-1],8)+1)&0xffffffff
        def trailing(index,sequence,target):
            raw = bytes([73])*b
            d = bytearray(b)
            struct.pack_into(">7I",d,0,0xc03b3998,1,sequence,target,10,0,
                             crc(raw,crc(struct.pack(">I",sequence),src.seed)))
            put(d,b-4,crc(d,src.seed))
            c = bytearray(b)
            struct.pack_into(">III",c,0,0xc03b3998,2,sequence)
            put(c,16,crc(c,src.seed))
            return [patch(index,d),patch(index+1,raw),patch(index+2,c)]
        rows = trailing(h,seq,src.places["stream"][0]//b)
        trial("no final commit",rows[:2],accepted=True,incomplete=True)
        rows[-1][1][16]^=1
        trial("torn final commit",rows,accepted=True,incomplete=True)
        rows[-1][1][16]^=1
        trial("gap in active chain",trailing(h+1,seq+1,11))
        trial("bad allocated page",trailing(h,seq,u32(src.image,b)))
        trial("bad inode map",trailing(h,seq,u32(src.image,b+4)))
        trial("bad descriptor table",trailing(h,seq,1))
        trial("bad super",trailing(h,seq,0))
        for (at,mask) in ((1120,4),(1116,0x400),(1124,0x200)):
            tmp = bytearray(src.image[:2048])
            put32(tmp,at,u32(tmp,at)^mask)
            fix_super(tmp)
            trial("features",[(1024,tmp[1024:])])
        # Move intact records across the physical ring end.
        start = len(p)-3
        shift = p[:1]+p[4:]+p[1:4]
        wrap = src.compose(pages=shift,start=start,anchor=start)
        trial("wrap",[(a,wrap[a:a+b]) for a in src.slots if wrap[a:a+b]!=src.image[a:a+b]],accepted=True)
        assert path.read_bytes()==src.image
    print("ET05b.2",count,"active journal controls, torn tail, gaps, self-target, wrap and metadata",flush=True)

def main(exe):
    from xfsdevices import require_lab
    require_lab()
    for bs in (1024,2048,4096):
        src=Origin(bs)
        base(exe,src)
    controls(exe,src)


if __name__=="__main__":
    main(Path(sys.argv[1]).resolve())

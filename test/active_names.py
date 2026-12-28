"""Retired directory names require their own independent proof."""
import os
from pathlib import Path
import struct
import sys
from types import SimpleNamespace
import tempfile

from active import METHOD, create, pin
from extmeta import crc, fix_inode, fix_super, inode, inode_seed, put16, put32, u16, u32
from formerlog import log_blocks
from journalring import put
from orphanlog import B, Capture, MAGIC, block
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import require_lab


class Events:
    def __init__(self):
        self.raw,self.end,self.ids = create(B,"events")
        self.slots = log_blocks(self.raw)
        self.salt = crc(self.raw[1128:1144])
        self.parent = self.ids["parent"]
        pos = inode(self.raw,self.parent)
        assert u16(self.raw,pos+40)==0xf30a and u16(self.raw,pos+42)==1
        self.dir = u32(self.raw,pos+60)
        assert self.raw[block(self.dir)]==self.end[block(self.dir)]
        log = set(self.slots)
        self.changed = sorted({i//B for i in range(B,len(self.raw),B)
                               if i not in log and self.raw[i:i+B]!=self.end[i:i+B]})
        self.want = {f"entry-{i:02d}-long-test-filename":bytes([i+1])*(i+1) for i in range(24)}
        self.want.update(shrink=bytes((i*47+67)%256 for i in range(4257)),blank=b"")

    def image(self,problem="ok"):
        before = bytearray(self.raw)
        after = bytearray(self.end)
        start = self.dir*B
        loc = inode(before,self.parent)
        if problem=="parent":
            put32(before,start+12,19)
        if problem=="name":
            before[start+32]=ord("Z")
        if problem=="record":
            put16(before,start+28,10)
        if problem=="directory":
            put32(before,loc+60,self.dir+1)
            fix_inode(before,self.parent)
        if problem=="generation":
            after[loc+100]^=1
            fix_inode(after,self.parent)
        if problem=="parent" or problem=="record":
            put32(before,start+B-4,crc(before[start:start+B-12],inode_seed(before,self.parent)))
        if problem=="life":
            pos = inode(before,self.ids["shrink"])
            before[pos+100]^=1
            fix_inode(before,self.ids["shrink"])
        if problem=="blank":
            p = inode(before,self.ids["blank"])
            put32(before,p+4,1)
            fix_inode(before,self.ids["blank"])
        records=[(n,bytes(before[block(n)])) for n in [*self.changed,self.dir]]
        previous = Capture.seal(self,records,0xffffffff,"ok")
        end = Capture.seal(self,[(n,bytes(after[block(n)])) for n in self.changed],0,"ok")
        revoke = bytearray(B)
        struct.pack_into(">IIIIQ",revoke,0,MAGIC,5,0,24,self.dir)
        put(revoke,B-4,crc(revoke,self.salt))
        if problem=="revoke":
            revoke[B-3]^=1
        result = bytearray(self.raw)
        # The old directory block is gone from its original address. Only
        # the JBD2 page from before revocation still holds candidate names.
        result[block(self.dir)]=bytes(B)
        jsb = bytearray(self.raw[self.slots[0]:self.slots[0]+B])
        pin(jsb,1,0xffffffff)
        records = [jsb,*previous,revoke,*end]
        for i,at in enumerate(self.slots):
            result[at:at+B]=records[i] if i<len(records) else bytes(B)
        return bytes(result)


def check(src,r,b,names=True):
    assert sorted(b)==sorted(src.want.values()),(len(b),sorted(map(len,b)),str(r["filesystems"])[-380:])
    ix = {c["id"]:c for c in r["candidates"]}
    matched = 0
    for rec,body in zip(r["receipts"],b,strict=True):
        c = ix[rec["candidate_id"]]
        assert c["version"].startswith("replay-")
        assert c["file"]["key"]["object"]!=str(src.ids["stable"])
        for link in c["file"].get("links") or []:
            assert not link.get("proven")
            if "former directory" in link["reason"]:
                assert "revoked in 0" in link["reason"] and link["path"].startswith("entry-")
                assert src.want[link["path"]]==body
                matched+=1
    assert matched==(24 if names else 0),matched



def resume(exe,src,img):
    worker = Path(os.environ["DRE_RESTART_TEST"])
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root,b"!"*513+img+b"?"*((4<<20)-513),1<<20,4)
        ref = None
        for stage in ("direct","probe","filesystem-batch","validated","reserved","writing","intent","published"):
            job = Restart(exe,worker,root/stage,spec,("--driver","ext4"))
            p = job.plan(*METHOD,"--read",f"513:{len(img)}")
            if stage=="direct":
                job.call("run",p)
            else:
                job.stop(p,stage,after_empty=True)
                job.call("resume",p)
            r = job.report(p)
            check(src,r,job.files(p,r))
            if ref is None:
                ref = r
            compare(r,ref)
            job.call("resume",p)
            compare(job.report(p),ref)
    print("ET05b.2 four sources offset 513, 7 exits and repeated resume, former names and truncation",flush=True)


def held(exe,mode):
    from oldorphans import pages
    from orphans import snapshot,HELD

    raw,ids = snapshot(mode)
    buf = bytearray(raw)
    slots = log_blocks(raw)
    assert u16(raw,1024+88)==256
    # Clear each candidate and list page at home, never the journal inode.
    blocks = {0}
    for key in ("large","short","empty"):
        pos = inode(raw,ids[key])
        blocks.add(pos//B)
        buf[pos:pos+256]=bytes(256)
    if mode=="file":
        for n in pages(raw):
            if any(raw[n*B:n*B+B-8]):
                blocks.add(n)
                buf[block(n)] = bytes(B)
    else:
        assert u32(raw,1024+232)==ids["empty"]
        put32(buf,1024+232,0)
    put32(buf,1120,u32(buf,1120)|4)
    fix_super(buf)
    committed = bytearray(raw)
    put32(committed,1120,u32(committed,1120)|4)
    fix_super(committed)
    obj = SimpleNamespace(raw=raw,salt=crc(raw[1128:1144]))
    x = Capture.seal(obj,[(n,committed[block(n)]) for n in sorted(blocks)],47,"ok")
    sb = bytearray(raw[slots[0]:slots[0]+B])
    pin(sb,1,47)
    records = [sb,*x]
    for i,at in enumerate(slots):
        buf[at:at+B]=records[i] if i<len(records) else bytes(B)
    with tempfile.TemporaryDirectory() as tmp:
        j = Job(exe,Path(tmp),"ext4",bytes(buf))
        for method in ("replay","replay-orphan","replay-journal","orphan"):
            r,b = j.run("--method",method)
            assert sorted(b)==(sorted(HELD) if method in ("replay","replay-orphan") else []),(mode,method,list(map(len,b)),r["filesystems"])
        r,b = j.run("--method","replay-orphan","--gap",f"{slots[1]+50}:1")
        assert not b
    print("ET05b.2 replay-orphan",mode,"3 objects, list or inode locations cleared, bad descriptor",flush=True)


def main(exe):
    require_lab()
    for mode in ("file","chain"):
        held(exe,mode)
    src=Events()
    img=src.image()
    for fault in ("ok","parent","name","record","directory","generation","life","blank","revoke"):
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            job=Job(exe,root,"ext4",img if fault=="ok" else src.image(fault))
            r,b=job.run(*METHOD)
            if fault=="revoke":
                assert not b
            elif fault=="life":
                assert sorted(b)==sorted(v for k,v in src.want.items() if k!="shrink")
            elif fault=="blank":
                r,b=job.run("--method","replay-empty")
                assert b==[b""]
                assert r["candidates"][0]["file"]["key"]["object"]==str(src.ids["shrink"])
            else:
                check(src,r,b,fault=="ok")
            if fault=="ok":
                r,b=job.run(*METHOD,"--directory","former")
                assert not b
                r,b=job.run("--method","replay-empty")
                assert b==[b"",b""]
                assert {c["file"]["key"]["object"] for c in r["candidates"]}=={str(src.ids[k]) for k in ("blank","shrink")}
                r,b=job.run(*METHOD,"--include-live")
                assert sorted(b)==sorted([*src.want.values(),b"",b""])
    resume(exe,src,img)
    print("ET05b.2 26 objects 4557 bytes, 24 historical basenames, eight controls and empty-only",flush=True)


if __name__=="__main__":
    main(Path(sys.argv[1]).resolve())

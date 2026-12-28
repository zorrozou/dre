"""An uncommitted old JBD2 tail can contradict but cannot restore files."""
import os
import struct
from pathlib import Path
import sys
import tempfile

from extmeta import crc, fix_inode, inode, inode_seed, put32
from formerlog import args
from journalring import put
from oldorphans import pages
from orphanlog import B, Capture, block, install_ext4
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import write_at

METHOD = "prior-orphan-home"


class Home(Capture):
    def image(self):
        body = bytearray(self.raw)
        body[self.log*B:(self.log+self.length)*B] = self.journal()
        image = install_ext4(body,True)
        assert image[self.log*B:(self.log+self.length)*B]==body[self.log*B:(self.log+self.length)*B]
        return image

    def journal(self,problem="ok"):
        raw = self.raw
        data = bytearray(raw)
        sequence = 0 if problem=="wrap" else 88
        earlier = self.seal([(1,raw[block(1)])],(sequence-1)&0xffffffff,"ok")
        blocks = self.tables+self.changed
        if problem=="generation":
            data[inode(raw,self.short)+100]^=1
            fix_inode(data,self.short)
        if problem=="retired":
            pos = self.changed[0]
            blank = bytearray(B)
            put32(blank,B-8,0x0b10ca04)
            put32(blank,B-4,crc(blank[:-8],crc(struct.pack("<Q",pos),inode_seed(raw,self.listno))))
            data[block(pos)] = blank
        if problem=="no-table":
            blocks = self.changed
        if problem=="no-list":
            blocks = self.tables
        if problem=="duplicate":
            blocks = blocks+[blocks[-1]]
        final = self.seal([(n,data[block(n)])for n in blocks],sequence,problem)
        if problem!="committed":
            final[-1]=bytearray(B)
        if problem=="garbage":
            final[-1][1907]=31
        if problem=="no-prior":
            earlier=[]
        if problem=="hole":
            earlier.append(bytearray(B))
        if problem=="broken-prior":
            earlier[1] = bytearray(earlier[1])
            earlier[1][127]^=1
        buf = bytearray(self.length*B)
        ix = self.length-4 if problem=="wrap" else 7
        for pg in earlier+final:
            buf[block(ix)] = pg
            ix = ix%(self.length-1)+1
        if problem=="outside":
            buf[559*B+37]=1
        if problem=="clone":
            for j,page in enumerate(final):
                buf[block(301+j)] = page
        sb = bytearray(self.log_bytes()[:1024])
        put(sb,24,sequence+1+(problem=="sequence"))
        put(sb,88,0 if problem=="no-head" else ix+(problem=="head"))
        put(sb,252,0)
        put(sb,252,crc(sb))
        buf[:1024] = sb
        return bytes(buf)


def check(r,b,src):
    assert sorted(b)==sorted(src.want.values()),(list(map(len,b)),r["filesystems"])
    for x in r["candidates"]:
        f = x["file"]
        assert f["status"]=="historical" and x["version"]==METHOD and not f.get("links")
        assert any(e["check"]=="uncommitted tail" and e["result"]=="veto only" for e in f["evidence"])
        assert x["disposition"]==("fragments" if f["size"] else "mapped")
        assert not any(z.get("physical",0) in range(src.log*B,(src.log+src.length)*B) for z in f.get("runs") or [])


def faults(exe,src,img):
    count = 0
    opts = args(src.uuid,"ext4",METHOD)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        job = Job(exe,root,"ext4",img)
        path = root/"source"
        job.plan(*opts,*src.target(),fail=True)
        r,b = job.run(*opts)
        assert b==[b""]
        r,b = job.run(*opts,"--allow-partial")
        check(r,b,src)
        r,b = job.run(*args(src.uuid,"ext4","prior-orphan-log"),*src.target())
        assert not b
        def alter(label,patches=(),flags=(),success=False):
            nonlocal count
            for off,val in patches:
                write_at(path,off,val)
            try:
                r,b = job.run(*opts,"--allow-partial",*flags)
                if success:
                    check(r,b,src)
                else:
                    assert not b,(label,list(map(len,b)),r["filesystems"])
            finally:
                for off,val in patches:
                    write_at(path,off,img[off:off+len(val)])
            count+=1
        at = src.log*B
        for label in ("wrap","head","no-head","sequence","generation","retired","duplicate","garbage",
                      "hole","no-prior","broken-prior","no-list","no-table","outside","descriptor",
                      "tag","committed","clone"):
            alter(label,[(at,src.journal(label))],success=label=="wrap")
        for off in (at,at+8*B,at+10*B,at+559*B,inode(src.raw,src.listno),pages(src.raw)[0]*B,
                    pages(src.raw)[-1]*B):
            alter("unavailable",flags=("--gap",f"{off}:1"))
        for addr in (inode(src.raw,src.listno)+124,src.changed[0]*B,(pages(src.raw)[-1]+1)*B-1):
            alter("home-damage",[(addr,bytes([img[addr]^1]))])
        assert path.read_bytes()==img
    return count


def main(exe):
    src = Home()
    image = src.image()
    count = faults(exe,src,image)
    opts = args(src.uuid,"ext4",METHOD)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root,b"P"*513+image+b"S"*((4<<20)-513),1<<20,4)
        ref = None
        for stage in ("direct","probe","filesystem-batch","validated","writing","published"):
            j = Restart(exe,Path(os.environ["DRE_RESTART_TEST"]),root/stage,spec,("--driver","ext4"))
            p = j.plan(*opts,"--read",f"513:{len(image)}","--allow-partial")
            if stage=="direct":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r = j.report(p)
            check(r,j.files(p,r),src)
            if ref is None:
                ref = r
            compare(r,ref)
            j.call("resume",p)
            compare(j.report(p),ref)
    print("ET06b.8 uncommitted tail, 3 originals",sum(map(len,src.want.values())),count,
          "controls, four sources, offset 513, five stops",flush=True)


if __name__=="__main__":
    main(Path(sys.argv[1]).resolve())

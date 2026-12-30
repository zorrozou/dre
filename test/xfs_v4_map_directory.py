"""XF07w. Cross-check a directory held behind an external V4 extent tree."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from xfsbackup import field
from xfsdevices import require_lab, write_at
from xfs_v4_leaf import Audit, Sample

TAG = "XF07w"


class Mapped(Sample):
    mapped = True
    gone = {7,8,9,76,114,149,150,183,251,370,446}

    def oracle(self,path):
        super().oracle(path)
        x,b = self.raw,self.block
        size = x[self.ino+82]*8 or self.step-100
        cap = (size-4)//16
        self.pointer = self.ino+104+8*cap
        assert field(x,self.ino+100,2)==field(x,self.ino+102,2)==1
        assert not field(x,self.ino+104,8)
        def physical(number):
            return ((number>>x[124])*field(x,84)+number%(1<<x[124]))*b
        pos = physical(field(x,self.pointer,8))
        assert x[pos:pos+4]==b"BMAP" and not field(x,pos+4,2)
        assert field(x,self.ino+76)==field(x,pos+6,2)==33
        assert x[pos+8:pos+24]==bytes([255])*16
        for j,p in enumerate(self.pages+[self.index]):
            record = int.from_bytes(x[pos+24+16*j:pos+40+16*j],"big")
            assert record>>73==(j*self.page if j<len(self.pages) else 1<<35)//b
            assert (record%(1<<21))*b==self.page
            assert physical((record>>21)%(1<<52))==p
        self.mapping = dict(offset=pos,length=b,sha256=digest(x[pos:pos+b]))


class Review(Audit):
    tag = TAG

    def faults(self,baseline):
        s = self.s
        x,pos = s.raw,s.mapping["offset"]
        cases = 0

        def edit(at,data=None,root=False):
            nonlocal cases
            try:
                if data is None:
                    d,_ = self.run("--gap",f"{at}:1")
                else:
                    assert x[at:at+len(data)]!=data
                    write_at(self.path,at,data)
                    d,_ = self.run()
                assert not d.get("entries"),(cases,at)
                assert len(d.get("pages") or [])==int(root),(cases,at,d["issues"])
                if root:
                    assert d["unmatched_leaves"]==1
                else:
                    assert any("ownership not corroborated" in v["reason"] for v in d["issues"])
                cases += 1
            finally:
                if data is not None:
                    write_at(self.path,at,x[at:at+len(data)])

        for j in (0,5,7,8,15,16,23,24,30,39,40,46,24+15*16,24+32*16):
            edit(pos+j,bytes([x[pos+j]^0x80]))
        for j in (0,7,24,39,s.block-1):
            edit(pos+j)
        # Duplicate the first extent at a later position.
        edit(pos+40,x[pos+24:pos+40])
        edit(s.ino+100,b"\x00\x02")
        edit(s.ino+102,b"\x00\x00")
        edit(s.ino+104,(1).to_bytes(8,"big"))
        edit(s.pointer,bytes(8))
        edit(s.ino+76,(32).to_bytes(4,"big"))
        edit(s.ino+64,bytes(8))
        for p in s.pages:
            edit(p+7,root=True)
        for at in (s.index,s.index+4095):
            edit(at,root=True)
        for at in (s.pages[0],s.pages[-1],s.index):
            edit(at,b"XXXX",root=True)
        # A changed unused byte has no authority over an address. A fresh read
        # must report its new digest while returning exactly the same rows.
        at = pos+s.block-1
        try:
            write_at(self.path,at,bytes([x[at]^1]))
            d,_ = self.run()
            block, = d["pages"][1]["mapping"]["blocks"]
            assert block["sha256"]==digest(x[pos:at]+bytes([x[at]^1]))
            assert block["sha256"]!=s.mapping["sha256"]
            block["sha256"] = s.mapping["sha256"]
            assert d==baseline
        finally:
            write_at(self.path,at,x[at:at+1])
        assert self.run()[0]==baseline and self.path.read_bytes()==x
        for limit in (1,33,44):
            self.run("--max-candidates",limit,fail=True)
        assert self.run("--max-candidates",45)[0]==baseline
        self.run("--include-live","--max-candidates",506,fail=True)
        assert len(self.run("--include-live","--max-candidates",507)[0]["entries"])==473
        print(TAG,"faults",cases,"padding",1,"budgets",6)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for kind in ("mid","large","small"):
        with TemporaryDirectory() as td:
            q = Review(exe,Mapped(kind),Path(td))
            a,b = q.proof(prior)
            if kind=="mid":
                q.faults(a)
                if os.getenv("DRE_RESTART_TEST"):
                    q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),b)
            assert q.path.read_bytes()==q.s.raw
        del q

"""XF07x. Independently check V4 node-form directories and all 17 deletions."""
from collections import Counter
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from xfsbackup import field
from xfsdevices import require_lab, write_at
from xfs_v4_leaf import Audit, Sample, name_hash

TAG = "XF07x"


class Node(Sample):
    mapped = node = True
    gone = {7,8,9,76,114,149,150,183,251,370,446,600,771,909,1032,1169,1297}

    def routes(self,offsets):
        # All physical offsets are from xfs_db bmap. The kernel fixture
        # records names and inode numbers before the removal.
        x,b,p,at = self.raw,self.block,self.page,self.index
        self.locations = dict(offsets)
        self.locations[1<<35] = self.index
        self.free = free = offsets.pop(1<<36)

        def proof(pos):
            return dict(offset=pos,length=p,sha256=digest(x[pos:pos+p]))

        assert x[at:at+16]==bytes(8)+bytes.fromhex("febe000000040001")
        ids = [field(x,at+20+8*i) for i in range(4)]
        links = [0,*ids,0]
        assert len(set(ids))==4 and ids!=sorted(ids)
        self.routes_proof = dict(free=proof(free),leaves=[])
        self.children = []
        hashes,dead,active = [],[],set()
        self.stale_addresses = {}
        for i,n in enumerate(ids):
            a = offsets.pop(n*b)
            self.children.append(a)
            assert field(x,a)==links[i+2] and field(x,a+4)==links[i]
            assert field(x,a+8)==0xd2ff0000
            count,stale = field(x,a+12,2),field(x,a+14,2)
            rows = [(field(x,a+16+8*j),field(x,a+20+8*j)*8) for j in range(count)]
            assert rows[-1][0]==field(x,at+16+i*8)
            assert sum(pos==0 for _,pos in rows)==stale
            hashes.extend(h for h,_ in rows)
            for k,(h,pos) in enumerate(rows):
                if pos:
                    assert pos not in active
                    active.add(pos)
                else:
                    dead.append(h)
                    self.stale_addresses[h] = a+16+8*k
            self.routes_proof["leaves"].append(dict(**proof(a),logical=n*b,first_hash=rows[0][0],
                                               last_hash=rows[-1][0],entries=count,stale=stale))
        assert hashes==sorted(hashes) and len(hashes)==1314
        assert Counter(dead)==Counter(name_hash(self.names[i]) for i in self.gone)
        assert Counter(hashes)==Counter(name_hash(v) for v in [".","..",*self.names.values()])
        self.active = active
        assert x[free:free+4]==b"XD2F" and field(x,free+4)==0
        assert field(x,free+8)==field(x,free+12)==len(offsets)==88
        for j in range(len(offsets)):
            assert x[free+16+2*j:free+18+2*j]==x[offsets[j*p]+6:offsets[j*p]+8]

    def oracle(self,path):
        super().oracle(path)
        x,b = self.raw,self.block
        assert self.active=={16,32}|{j*self.page+pos-self.pages[j] for i,(j,pos) in self.refs.items() if i not in self.gone}
        # In this corpus the inode root points directly to the external
        # extent pages. A leaf can describe several directory blocks.
        slots = ((x[self.ino+82]*8 or self.step-100)-4)//16
        assert field(x,self.ino+100,2)==1
        count = field(x,self.ino+102,2)
        assert 1<=count<=slots

        def physical(num):
            return ((num>>x[124])*field(x,84)+num%(1<<x[124]))*b

        self.maps = []
        found = {}
        for i in range(count):
            a = physical(field(x,self.ino+104+8*(slots+i),8))
            assert x[a:a+6]==b"BMAP\0\0"
            self.maps.append(dict(offset=a,length=b,sha256=digest(x[a:a+b])))
            for j in range(field(x,a+6,2)):
                rec = int.from_bytes(x[a+24+j*16:a+40+j*16],"big")
                start = physical((rec>>21)%(1<<52))
                length = (rec%(1<<21))*b
                assert length%self.page==0
                for k in range(0,length,self.page):
                    logical = (rec>>73)*b+k
                    assert logical not in found
                    found[logical] = start+k
        assert found==self.locations


class Review(Audit):
    tag = TAG

    def faults(self,baseline):
        s,x = self.s,self.s.raw
        cases = 0
        def edit(at,raw=None,keep=None):
            nonlocal cases
            try:
                if raw is None:
                    d,_ = self.run("--gap",f"{at}:1")
                else:
                    assert raw!=x[at:at+len(raw)]
                    write_at(self.path,at,raw)
                    d,_ = self.run()
                if keep is None:
                    assert not d.get("entries") and len(d.get("pages") or [])==1 and d["unmatched_leaves"]==1,(cases,at,d["issues"])
                else:
                    assert {e["display"] for e in d["entries"]}=={s.names[i] for i in keep}
                cases+=1
            finally:
                if raw is not None:write_at(self.path,at,x[at:at+len(raw)])

        def flip(*indices):
            for k in indices:edit(k,bytes([x[k]^128]))

        # Force a missing byte in each selected address. A late gap must
        # also suppress hints collected before it was observed.
        for k in [s.index,*s.children,s.free,*s.pages]:edit(k+s.page-1)
        flip(*(s.index+j for j in (0,4,8,10,12,14,16,20,24,28,32,36,40,44)))
        edit(s.index+28,x[s.index+20:s.index+24])
        edit(s.index+20,bytes(4))
        edit(s.index+20,(s.free//s.block).to_bytes(4,"big"))
        for k in s.children:
            flip(*(k+j for j in (0,4,8,10,12,14,16,20)))
            count = field(x,k+12,2)
            flip(k+8+8*count)
        # An address collision across different hash buckets must never
        # be accepted by two locally valid leaf parsers.
        first,second = s.children[:2]
        edit(second+20,x[first+20:first+24])
        flip(*(s.free+j for j in (0,4,8,12,16,16+87*2)))
        flip(s.pages[0],s.pages[-1],s.pages[11]+6)
        # Delete just one stale hash correspondence, keeping the sorted
        # order. The unrelated sixteen names must remain visible.
        for i in sorted(s.gone):
            h = name_hash(s.names[i])
            at = s.stale_addresses[h]
            if field(x,at-8)<h-1 and field(x,at+8)>h and at not in {v+16 for v in s.children}:
                edit(at,(h-1).to_bytes(4,"big"),s.gone-{i})
                break
        else:raise AssertionError("no interior stale entry")
        assert self.run()[0]==baseline and self.path.read_bytes()==x
        need = 1+len(s.pages)+len(s.maps)+len(s.children)+1
        for live,total in ((False,len(s.gone)),(True,len(s.ids)+1)):
            args = ("--include-live",) if live else ()
            self.run(*args,"--max-candidates",need+total-1,fail=True)
            assert len(self.run(*args,"--max-candidates",need+total)[0]["entries"])==total
        print(TAG,"faults",cases,"budgets",4,flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for kind in ("mid","large","small"):
        with TemporaryDirectory() as td:
            q = Review(exe,Node(kind),Path(td))
            a,b = q.proof(prior)
            if kind=="mid":
                q.faults(a)
                if os.getenv("DRE_RESTART_TEST"):
                    q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),b)
            assert q.path.read_bytes()==q.s.raw
        del q

"""XF07y. A V4 directory with inode BMAP pages and two directory levels."""
from collections import Counter
import hashlib
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from directory import tree
from ext4 import kernel_image, tool
from xfsbackup import field
from xfsdevices import require_lab, write_at
from restart import Job as Restart
from storage import striped
from xfs_v4_catalog import ASK, Probe
from xfs_v4_leaf import name_hash

TAG="XF07y"
GONE={7,111,129,540,668,841,1056,1237,1544,1648,2422,3098,4019,4795,5502,5815,6224,
      7488,8172,8804,9165,9641,21868,73711,136086,92246,101010,137777,166666,185123,201199,207989}
AMBIGUOUS={21868,73711,136086,92246}


class Sample:
    def __init__(self):
        m={}
        x=self.raw=kernel_image("xfs-groups-v4-depth-mid",m)
        self.root,self.parent=m["roots"]
        self.ids=m["entries"]
        self.block=b=field(x,4)
        self.step=field(x,104,2)
        assert b==4096 and x[192]==0 and self.step==256
        k=field(x,48,8)
        self.log=((k>>x[124])*field(x,84)+k%(1<<x[124]))*b
        shift=x[123]+x[124]
        self.ino=(self.parent>>shift)*b*field(x,84)+(self.parent%(1<<shift))*self.step
        self.names=[hashlib.shake_256(str(i).encode()).hexdigest(5) for i in range(len(self.ids))]
        assert len(set(self.ids))==len(set(self.names))==len(self.names)==208000
        self.hashes=[name_hash(n) for n in self.names]
        freq=Counter(self.hashes)
        assert len(freq)==207994 and {i for i in GONE if freq[self.hashes[i]]!=1}==AMBIGUOUS

    def oracle(self,path):
        x,b=self.raw,self.block
        listing=tool("xfs_db","-f","-r","-c",f"inode {self.parent}","-c","bmap -d","-c","ls",path).decode()
        extents=re.findall(r"data offset (\d+) startblock \d+ \((\d+)/(\d+)\) count (\d+) flag 0",listing)
        assert len(extents)==field(x,self.ino+76)>257
        offsets={}
        for a,g,p,n in extents:
            start=(int(g)*field(x,84)+int(p))*b
            for j in range(int(n)):
                key=(int(a)+j)*b
                assert key not in offsets
                offsets[key]=start+j*b
        self.positions=offsets.copy()
        # xfs_db lists all still-live names. Check them against the
        # pre-delete inode list and the independent spelling recipe.
        live={int(v[1]):(v[-2],int(v[3],16)) for line in listing.splitlines()
              if (v:=line.split()) and v[-1]=="(good)"}
        assert live.pop(self.root)==("..",name_hash("..")) and live.pop(self.parent)==(".",name_hash("."))
        assert len(live)==len(self.ids)-len(GONE)
        for i,num in enumerate(self.ids):
            if i not in GONE:
                assert live.pop(num)==(self.names[i],self.hashes[i])
        assert not live
        del live,listing
        self.index=root=offsets.pop(1<<35)
        self.free=free=offsets.pop(1<<36)

        def proof(pos):
            return dict(offset=pos,length=b,sha256=digest(x[pos:pos+b]))

        def siblings(pos,prev,nxt):
            assert field(x,pos)==nxt and field(x,pos+4)==prev

        def items(pos,level):
            assert field(x,pos+8)==0xfebe0000 and field(x,pos+14,2)==level
            return [(field(x,pos+16+i*8),field(x,pos+20+i*8)) for i in range(field(x,pos+12,2))]

        siblings(root,0,0)
        branches=items(root,2)
        assert len(branches)>=2
        self.routes_proof=dict(free=proof(free),leaves=[],branches=[])
        links=[0,*[v for _,v in branches],0]
        leaves=[]
        self.inner=[]
        for i,(high,num) in enumerate(branches):
            pos=offsets.pop(num*b)
            self.inner.append(pos)
            siblings(pos,links[i],links[i+2])
            row=items(pos,1)
            assert row[-1][0]==high
            self.routes_proof["branches"].append(dict(**proof(pos),logical=num*b,leaves=len(row),last_hash=high))
            leaves.extend(row)
        assert len(leaves)>510
        links=[0,*[v for _,v in leaves],0]
        self.children=[]
        hashes=[]
        dead=[]
        active={}
        for i,(high,num) in enumerate(leaves):
            pos=offsets.pop(num*b)
            self.children.append(pos)
            siblings(pos,links[i],links[i+2])
            assert field(x,pos+8)==0xd2ff0000
            count,stale=field(x,pos+12,2),field(x,pos+14,2)
            entries=[(field(x,pos+16+8*j),field(x,pos+20+8*j)*8) for j in range(count)]
            assert entries[-1][0]==high and sum(a==0 for _,a in entries)==stale
            hashes.extend(h for h,_ in entries)
            for h,a in entries:
                if not a:
                    dead.append(h)
                else:
                    assert a not in active
                    active[a]=h
            self.routes_proof["leaves"].append(dict(**proof(pos),logical=num*b,first_hash=entries[0][0],
                                                    last_hash=high,entries=count,stale=stale))
        assert hashes==sorted([*self.hashes,name_hash("."),name_hash("..")])
        assert Counter(dead)==Counter(self.hashes[i] for i in GONE)
        assert x[free:free+8]==b"XD2F"+bytes(4)
        assert field(x,free+8)==field(x,free+12)==len(offsets)==1224
        self.pages=[offsets[i*b] for i in range(len(offsets))]
        assert active.pop(16)==name_hash(".") and active.pop(32)==name_hash("..")
        self.slots={}
        for i,at in enumerate(self.pages):
            assert x[at:at+4]==b"XD2D" and field(x,free+16+i*2,2)==field(x,at+6,2)
            # All generated names have a 24-byte slot including tag.
            # '..' ends at 48 in the first block. Other blocks start at 16.
            start=48 if i==0 else 16
            while start<b:
                p=at+start
                if field(x,p,2)==65535:
                    length=field(x,p+2,2)
                    assert 8<=length<=b-start and length%8==0
                    start+=length
                    continue
                assert x[p+8]==10 and field(x,p+22,2)==start
                name=x[p+9:p+19].decode()
                assert active.pop(i*b+start)==name_hash(name)
                start+=24
            for j in GONE:
                at_name=x.find(self.names[j].encode(),at,at+b)
                if at_name!=-1:
                    p=at_name-9
                    assert j not in self.slots and field(x,p+4)==self.ids[j] and x[p+8]==10
                    self.slots[j]=(i,p)
        assert not active and set(self.slots)==GONE
        self.maps=[]

        def descend(at,depth,capacity):
            head=4 if at==self.ino+100 else 24
            n=field(x,at+head-2,2) if head==4 else field(x,at+6,2)
            assert 1<=n<=capacity
            for j in range(n):
                rec=at+head+16*j
                if depth:
                    ref=field(x,at+head+(capacity+j)*8,8)
                    child=((ref>>x[124])*field(x,84)+ref%(1<<x[124]))*b
                    assert x[child:child+4]==b"BMAP" and field(x,child+4,2)==depth-1
                    self.maps.append(proof(child))
                    descend(child,depth-1,(b-24)//16)
                else:
                    value=int.from_bytes(x[rec:rec+16],"big")
                    ref=(value>>21)%(1<<52)
                    start=((ref>>x[124])*field(x,84)+ref%(1<<x[124]))*b
                    for k in range(value%(1<<21)):
                        assert self.positions.pop(((value>>73)+k)*b)==start+k*b
        descend(self.ino+100,field(x,self.ino+100,2),((x[self.ino+82]*8 or self.step-100)-4)//16)
        assert not self.positions
        print(TAG,"oracle",len(self.ids),len(self.ids)-len(GONE),len(self.pages),len(branches),len(leaves))


class Audit(Probe):
    tag=TAG

    def faults(self,baseline):
        s,x=self.s,self.s.raw
        cases=0
        def mismatch(at,raw=None):
            nonlocal cases
            try:
                if raw is None:
                    d,_=self.run("--gap",f"{at}:1")
                else:
                    assert raw!=x[at:at+len(raw)]
                    write_at(self.path,at,raw)
                    d,_=self.run()
                assert not d.get("entries") and len(d.get("pages") or [])==1 and d["unmatched_leaves"]==1,(cases,at,d["issues"])
                cases+=1
            finally:
                if raw is not None:
                    write_at(self.path,at,x[at:at+len(raw)])
        for pos in [s.index,*s.inner,s.children[0],s.children[-1],s.free,s.pages[-1]]:
            mismatch(pos+s.block-1)
        for pos in [s.index,*s.inner]:
            for off in (0,4,8,10,12,14,16,20):
                mismatch(pos+off,bytes([x[pos+off]^128]))
        a,b=s.inner
        mismatch(a+20,x[s.index+20:s.index+24])
        mismatch(b+20,x[a+20:a+24])
        mismatch(s.index+28,x[s.index+20:s.index+24])
        mismatch(s.children[-1]+4,bytes(4))
        mismatch(s.pages[-1],b"XD2B")
        assert self.run()[0]==baseline
        cost=len(s.pages)+1+len(s.maps)+len(s.inner)+len(s.children)+1+len(GONE-AMBIGUOUS)
        self.run("--max-candidates",cost-1,fail=True)
        assert self.run("--max-candidates",cost)[0]==baseline
        print(TAG,"faults",cases,"budget",2,flush=True)

    def restart(self,worker,baseline):
        s=self.s
        lead=513
        packed=bytes(lead)+s.raw+bytes(-(lead+len(s.raw))%(4<<20))
        doc=striped(self.root,packed,1<<20,4)
        args=(*ASK,"--read",f"{lead}:{len(s.raw)}")
        for stage in ("created","done"):
            j=Restart(self.exe,worker,self.root/stage,doc,args)
            p=j.plan()
            j.stop(p,stage)
            for _ in range(2):
                j.call("resume",p)
                result=j.report(p)
                assert result["directories"]==baseline
                assert result["summary"]["written"]==0 and not list(j.out.iterdir())
        print(self.tag,"restart",4,lead,2,2,flush=True)

    def browse(self,ref,d,live):
        s=self.s
        stats,rows=tree(self.exe,ref,d)
        assert d["suppressed_names"]==len(AMBIGUOUS)+(len(s.ids)-len(GONE) if live else 0)
        if live:
            assert any("207968 live names withheld" in i["reason"] for i in d["issues"])
        assert d["unmatched_leaves"]==0 and d["status"]=="partial"
        folder,=[r for r in rows if r["kind"]=="directory" and r["object"]==str(s.parent)]
        assert folder["page_refs"]==list(range(1,len(s.pages)+1))
        assert stats["directories"]==2 and stats["observations"]==len(GONE-AMBIGUOUS)+int(live)
        root,*pages=d["pages"]
        assert root["owner"]==str(s.root) and len(pages)==len(s.pages)
        for i,(p,addr) in enumerate(zip(pages,s.pages,strict=True)):
            assert p["offset"]==addr and p["kind"]=="leaf-data" and p["owner"]==str(s.parent)
            assert p["parent"]==str(s.root) and p["length"]==s.block
            assert p["leaf"]==dict(index=dict(offset=s.index,length=s.block),
                index_sha256=digest(s.raw[s.index:s.index+s.block]),ordinal=i,pages=len(pages),
                entries=len(s.ids)+2,stale=len(GONE),node_leaves=len(s.children),
                node_branches=len(s.inner),mapping_pages=len(s.maps))
            if i==0:
                assert p["node"]==s.routes_proof and p["mapping"]==dict(blocks=s.maps)
            else:
                assert "node" not in p and "mapping" not in p
        observed={e["display"]:e for e in d["entries"]}
        if live:
            assert observed.pop("catalog")["object"]==str(s.parent)
            assert folder["display_path"]=="catalog"
        assert set(observed)=={s.names[i] for i in GONE-AMBIGUOUS}
        for i in GONE-AMBIGUOUS:
            e=observed[s.names[i]]
            page,pos=s.slots[i]
            assert e["page"]==page+1 and e["offset"]==pos and e["object"]==str(s.ids[i])
            assert e["target"]=="deleted" and e["evidence"]=="slack" and e["kind"]=="file"
            assert e["slot"]["name_hash"]==f"{s.hashes[i]:08x}"
        if live:
            assert all(e["display_path"].startswith("catalog/") for e in rows if e["kind"]=="file")
            print(TAG,"parent",len(observed),d["suppressed_names"])
        else:
            print(TAG,"hints",len(GONE),len(AMBIGUOUS),len(observed))


def check(exe,old,root):
    s=Sample()
    q=Audit(exe,s,root)
    if old:
        q.exe=old
        old_report,_=q.run(*q.log)
        assert not old_report.get("entries") and old_report["unmatched_leaves"]==1
        q.exe=exe
        print("earlier depth observations",0)
    d,n=q.run(*q.log,review=True)
    assert 0<n<64<<20
    print("depth read",n,len(s.maps))
    q.run(*q.log,"--include-live",review=True)
    q.faults(d)
    if os.getenv("DRE_RESTART_TEST"):
        q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),d)
    assert q.path.read_bytes()==s.raw


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as td:
        check(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None,Path(td))

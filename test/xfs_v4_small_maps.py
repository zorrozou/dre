"""XF07z.1. Small-block V4 BMAPs in larger-than-report directories."""
from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
import re
import os
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from ext4 import tool
from xfsbackup import field
from xfsdevices import require_lab,write_at
from xfs_v4_folder_links import Check, Sample, NAMES

TAG="XF07z.1"


class Volume(Sample):
    def oracle(self,path):
        super().oracle(path)
        b,x=self.block,self.raw
        assert b in (1024,2048) and b<<x[192]==4096
        listing=tool("xfs_db","-f","-r","-c",f"inode {self.parent}","-c","bmap -d",path).decode()
        ranges=re.findall(r"data offset (\d+) startblock \d+ \((\d+)/(\d+)\) count (\d+) flag 0",listing)
        self.count=len(ranges)
        shift=x[123]+x[124]
        step=field(x,104,2)
        self.ino=(self.parent>>shift)*b*field(x,84)+(self.parent%(1<<shift))*step
        assert self.count==field(x,self.ino+76)
        print("block maps", b,self.count)
        def physical(ref):
            return ((ref>>x[124])*field(x,84)+ref%(1<<x[124]))*b
        self.maps=[]
        self.ranges=[]
        def descend(at,depth,capacity):
            head=4 if at==self.ino+100 else 24
            n=field(x,at+head-2,2) if head==4 else field(x,at+6,2)
            assert 1<=n<=capacity
            for j in range(n):
                rec=at+head+16*j
                if depth:
                    child=physical(field(x,at+head+(capacity+j)*8,8))
                    assert x[child:child+4]==b"BMAP" and field(x,child+4,2)==depth-1
                    self.maps.append(dict(offset=child,length=b,sha256=digest(x[child:child+b])))
                    descend(child,depth-1,(b-24)//16)
                else:
                    value=int.from_bytes(x[rec:rec+16],"big")
                    self.ranges.append((value>>73,physical((value>>21)%(1<<52)),value%(1<<21)))
        descend(self.ino+100,field(x,self.ino+100,2),((x[self.ino+82]*8 or step-100)-4)//16)
        assert [(int(a),(int(g)*field(x,84)+int(start))*b,int(n)) for a,g,start,n in ranges]==self.ranges
        assert len({m["offset"] for m in self.maps})==len(self.maps)


class Review(Check):
    def compare_small(self, prior):
        s = self.s
        hidden,only = self.run(*self.log,review=True)
        live,total = self.run(*self.log,"--include-live",review=True)
        for d in (hidden,live):
            assert d["block_size"]==s.block
            mapped, = [p for p in d["pages"] if "mapping" in p]
            assert mapped["owner"]==str(s.parent)
            assert mapped["mapping"]["blocks"]==s.maps
            starts = {origin*s.block+i*s.block: first+i*s.block for origin,first,n in s.ranges for i in range(n)}
            folder = [p for p in d["pages"] if p["owner"]==str(s.parent)]
            for i,p in enumerate(folder):
                assert p["offset"]==starts[4096*i] and p["length"]==4096
                assert p["leaf"]["mapping_pages"]==len(s.maps)
            for link in d["entries"]:
                if link["target"]=="deleted":
                    assert link["kind"]==("unknown" if s.block==1024 else "file")
        assert 257<s.count and 1<=len(s.maps)<=64
        if prior:
            current = self.exe
            self.exe = prior
            small,n = self.run(*self.log)
            before,m = self.run(*self.log,"--include-live")
            self.exe = current
            assert small["unmatched_leaves"]==before["unmatched_leaves"]==1
            for old,new,count in ((small,hidden,4),(before,live,49)):
                assert len(old["pages"])==3 and len(old["entries"])==count
                assert all(x["display"] not in NAMES for x in old["entries"])
                def originals(r):
                    return sorted((x["object"],x["offset"],x["name_hex"],x["kind"],x["target"],x["evidence"])
                                  for x in r["entries"] if x["display"] not in NAMES)
                assert originals(new)==originals(old)
            print("small previous",s.block,n,only,m,total,s.count,len(s.maps),flush=True)
        print(TAG,"mapped",s.block,len(live["pages"]),len(live["entries"]),len(hidden["entries"]),len(s.labels))
        return live,hidden

    def faults(self,baseline,hidden):
        s=self.s
        n=0
        for m in s.maps:
            for k in (0,6,s.block-1):
                at=m["offset"]+k
                d,_=self.run("--include-live","--gap",f"{at}:1")
                assert not d.get("entries") and not d.get("pages")
                n+=1
        for m in (s.maps[0],s.maps[-1]):
            for k in (0,4,6,8,16):
                at=m["offset"]+k
                try:
                    write_at(self.path,at,bytes([s.raw[at]^128]))
                    d,_=self.run("--include-live")
                    assert not d.get("entries") and not d.get("pages")
                    n+=1
                finally:
                    write_at(self.path,at,s.raw[at:at+1])
        need=len(hidden["entries"])+len(hidden["pages"])+len(s.maps)
        node,=[p["node"] for p in hidden["pages"] if "node" in p]
        need+=len(node["leaves"])+len(node.get("branches",[]))+1
        assert self.run(*self.log,"--max-candidates",need)[0]==hidden
        self.run(*self.log,"--max-candidates",need-1,fail=True)
        assert self.run(*self.log,"--include-live")[0]==baseline
        print("small faults",s.block,n,len(s.maps),need,flush=True)
        print(TAG,"limits_checked",s.block,2,10)

if __name__=="__main__":
    require_lab()
    current_binary=Path(sys.argv[1]).resolve(strict=True)
    prior=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for kind in ("small","2k"):
        with TemporaryDirectory() as td:
            q=Review(current_binary,Volume(kind),Path(td))
            baseline,hidden=q.compare_small(prior)
            q.faults(baseline,hidden)
            if os.getenv("DRE_RESTART_TEST"):
                with redirect_stdout(StringIO()):
                    q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(),baseline)
                print(TAG,"restart",q.s.block,4,513,2,2)
            assert q.path.read_bytes()==q.s.raw
        del q

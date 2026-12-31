"""XF07z.2. Independent XFS V4 directory free tables across a boundary."""
from contextlib import redirect_stdout
from io import StringIO
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from ext4 import tool
from xfsbackup import field
from xfsdevices import require_lab,write_at
from xfs_v4_folder_links import Check, Sample, NAMES

TAG="XF07z.2"


class Tables(Sample):
    def __init__(self):
        super().__init__("tables")
        self.ordinary=[k+"x"*210 for k in self.ordinary]

    def oracle(self,path):
        super().oracle(path)
        s=self
        b,x=s.block,s.raw
        assert b==4096 and x[192]==0
        listing=tool("xfs_db","-f","-r","-c",f"inode {s.parent}","-c","bmap -d",path).decode()
        ranges=re.findall(r"data offset (\d+) startblock \d+ \((\d+)/(\d+)\) count (\d+) flag 0",listing)
        positions={}
        for key,g,p,count in ranges:
            start=(int(g)*field(x,84)+int(p))*b
            for j in range(int(count)):
                logical=(int(key)+j)*b
                assert logical not in positions
                positions[logical]=start+j*b
        data={k:v for k,v in positions.items() if k<1<<35}
        self.data=[data[i*b] for i in range(len(data))]
        free=sorted((k,v) for k,v in positions.items() if k>=1<<36)
        assert len(self.data)==2059 and [k-(1<<36) for k,v in free]==[0,b]
        assert abs(free[0][1]-free[1][1])>b
        self.tables=[]
        first=0
        for key,pos in free:
            raw=x[pos:pos+b]
            assert raw[:4]==b"XD2F" and field(raw,4)==first
            n=field(raw,8)
            assert n==field(raw,12)==min(len(data)-first,2040)
            for j in range(n):
                page=self.data[first+j]
                assert x[page:page+4]==b"XD2D"
                assert field(raw,16+j*2,2)==field(x,page+6,2)
            self.tables.append(dict(offset=pos,length=b,sha256=digest(raw)))
            first+=n
        assert first==len(data)
        print(TAG,"oracle",len(data),len(free),first-2040)


class Review(Check):
    @staticmethod
    def records(d):
        return sorted((e["object"],e["offset"],e["name_hex"],e["kind"],e["target"],e["evidence"])
                      for e in d["entries"] if e["display"] not in NAMES)

    @staticmethod
    def node(d):
        one,=[p["node"] for p in d["pages"] if "node" in p]
        return one

    def compare_tables(self,prior):
        s=self.s
        hidden,first=self.run(*self.log,review=True)
        live,last=self.run(*self.log,"--include-live",review=True)
        for d in (hidden,live):
            data=[p for p in d["pages"] if p["owner"]==str(s.parent)]
            assert [p["offset"] for p in data]==s.data
            assert [p["leaf"]["ordinal"] for p in data]==list(range(len(s.data)))
            node=self.node(d)
            assert [node["free"],*node["more_free"]]==s.tables
        if prior:
            cur=self.exe
            self.exe=prior
            small,n=self.run(*self.log)
            old,m=self.run(*self.log,"--include-live")
            self.exe=cur
            for before,after,count in ((small,hidden,4),(old,live,49)):
                assert before["unmatched_leaves"]==1 and len(before["pages"])==3
                assert len(before["entries"])==count and all(e["display"] not in NAMES for e in before["entries"])
                assert self.records(before)==self.records(after)
            print("tables previous",n,first,m,last,flush=True)
        print(TAG,"mapped",len(live["pages"]),len(live["entries"]),len(hidden["entries"]),len(s.labels))
        return live,hidden

    def controls_tables(self,baseline,hidden):
        s=self.s
        changes=0
        def withheld(*extra):
            d,_=self.run("--include-live",*extra)
            assert d["unmatched_leaves"]==1 and len(d["pages"])==3
            assert len(d["entries"])==49 and self.records(d)==self.records(baseline)
        for m in s.tables:
            start=m["offset"]
            for k in (0,s.block-1):
                withheld("--gap",f"{start+k}:1")
                changes+=1
            used=field(s.raw,start+8)
            for k in (0,7,11,15,17,15+2*used):
                at=start+k
                try:
                    write_at(self.path,at,bytes([s.raw[at]^(8 if k>=16 else 1)]))
                    withheld()
                    changes+=1
                finally:
                    write_at(self.path,at,s.raw[at:at+1])
        # Unused padding cannot turn into another active entry. It still changes
        # the proof of the corresponding table, not the first table or the rows.
        start=s.tables[1]["offset"]
        at=start+s.block-1
        changed=bytes([s.raw[at]^1])
        try:
            write_at(self.path,at,changed)
            d,_=self.run(*self.log,"--include-live")
            other=self.node(d)["more_free"][0]
            assert other["sha256"]==digest(s.raw[start:at]+changed)!=s.tables[1]["sha256"]
            other["sha256"]=s.tables[1]["sha256"]
            assert d==baseline
        finally:
            write_at(self.path,at,s.raw[at:at+1])
        node=self.node(hidden)
        need=len(hidden["pages"])+len(hidden["entries"])+len(node["leaves"])+len(node.get("branches",[]))+2
        need+=sum(len(p["mapping"]["blocks"]) for p in hidden["pages"] if "mapping" in p)
        assert self.run(*self.log,"--max-candidates",need)[0]==hidden
        self.run(*self.log,"--max-candidates",need-1,fail=True)
        assert self.run(*self.log,"--include-live")[0]==baseline
        print(TAG,"controls",changes,1,2,4)
        print("tables budget",need,flush=True)


if __name__=="__main__":
    require_lab()
    current=Path(sys.argv[1]).resolve(strict=True)
    prior=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    with TemporaryDirectory() as td:
        q=Review(current,Tables(),Path(td))
        baseline,hidden=q.compare_tables(prior)
        q.controls_tables(baseline,hidden)
        if os.getenv("DRE_RESTART_TEST"):
            with redirect_stdout(StringIO()):
                q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(),baseline)
            print(TAG,"restart",4,513,2,2)
        assert q.path.read_bytes()==q.s.raw

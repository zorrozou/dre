"""XF07z.3. XFS V4 mapped data on both sides of whole deleted pages."""
from contextlib import redirect_stdout
from io import StringIO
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
from xfs_v4_folder_links import Check, Sample
from xfs_v4_leaf import Sample as Original, name_hash

TAG="XF07z.3"


def verify_map(s,path):
    x,b=s.raw,s.block
    assert b==4096 and not x[192]
    text=tool("xfs_db","-f","-r","-c",f"inode {s.parent}","-c","bmap -d",path).decode()
    mapping={}
    for a,g,p,count in re.findall(r"data offset (\d+) startblock \d+ \((\d+)/(\d+)\) count (\d+) flag 0",text):
        pos=(int(g)*field(x,84)+int(p))*b
        for j in range(int(count)):
            key=(int(a)+j)*b
            assert key not in mapping
            mapping[key]=pos+j*b
    s.data={k//b:mapping[k] for k in sorted(mapping) if k<1<<35}
    s.index=mapping[1<<35]
    s.length=1+max(s.data)
    s.holes=sorted(set(range(s.length))-s.data.keys())
    s.tables=[]
    s.slots=[]
    leaves=[]
    if s.kind=="leaf":
        assert field(x,s.index+8,2)==0xd2f1 and field(x,s.index+b-4)==s.length
        s.slots=list(range(s.index+b-4-2*s.length,s.index+b-4,2))
        leaves.append(s.index)
    else:
        for off,pos in sorted(mapping.items()):
            if 1<<35<off<1<<36 and field(x,pos+8,2)==0xd2ff:
                leaves.append(pos)
            if off<1<<36:
                continue
            assert off==(1<<36)+len(s.tables)*b
            assert x[pos:pos+4]==b"XD2F"
            base=len(s.slots)
            n=min(2040,s.length-base)
            assert field(x,pos+4)==base and field(x,pos+8)==n
            assert field(x,pos+12)==sum(i in s.data for i in range(base,base+n))
            s.slots.extend(range(pos+16,pos+16+2*n,2))
            s.tables.append(dict(offset=pos,length=b,sha256=digest(x[pos:pos+b])))
    assert len(s.slots)==s.length and s.holes
    for j,address in enumerate(s.slots):
        if j in s.data:
            pos=s.data[j]
            assert x[pos:pos+4]==b"XD2D"
            assert field(x,address,2)==field(x,pos+6,2)!=65535
        else:
            assert field(x,address,2)==65535
    s.pointers={}
    for pos in leaves:
        for j in range(field(x,pos+12,2)):
            addr=pos+20+8*j
            value=field(x,addr)*8
            if not value:
                continue
            assert value//b in s.data
            s.pointers.setdefault(value//b,addr)
    assert set(s.pointers)==s.data.keys()


class Leaf(Original):
    kind="leaf"
    gone={7,8,9,*range(63,126),149,150,183}

    def oracle(self,path):
        verify_map(self,path)
        assert self.holes==[1] and self.length==4
        text=tool("xfs_db","-f","-r","-c",f"inode {self.parent}","-c","ls",path).decode()
        live={v[-2]:(int(v[1]),int(v[3],16)) for line in text.splitlines() if (v:=line.split()) and v[-1]=="(good)"}
        records={self.names[i]:(n,name_hash(self.names[i])) for i,n in self.ids.items() if i not in self.gone}
        assert live=={".":(self.parent,name_hash(".")),"..":(self.root,name_hash("..")),**records}
        self.old={self.names[i]:self.ids[i] for i in self.gone}
        self.labels={}


class Sparse(Sample):
    def __init__(self,kind):
        self.kind=kind
        m={}
        x=self.raw=kernel_image("xfs-groups-v4-links-"+kind,m)
        self.root,self.parent,*self.children=m["roots"]
        self.ids,self.invoices=m["entries"],m["invoices"]
        suffix="x"*210 if kind=="twoholes" else ""
        def name(i):
            return f"live-{i:05d}"+suffix
        removed=sorted({*range(500,1012),*range(34720,35232)})
        self.ordinary=[name(i) for i in range(36026) if i not in {37,35700}]
        self.old=dict(zip(map(name,removed),m["removed"],strict=True))
        self.ordinary=[n for n in self.ordinary if n not in self.old]
        assert len(self.old)==1024 and len(self.ordinary)==35000
        self.block=field(x,4)
        k=field(x,48,8)
        self.log=((k>>x[124])*field(x,84)+k%(1<<x[124]))*self.block

    def oracle(self,path):
        super().oracle(path)
        verify_map(self,path)
        assert (self.length,len(self.holes),len(self.tables))==((2120,58,2) if self.kind=="twoholes" else (212,4,1))


class Review(Check):
    def browse(self,ref,d,live):
        s=self.s
        assert d["unmatched_leaves"]==0 and d["status"]=="partial"
        info,rows=tree(self.exe,ref,d)
        assert info["detached"]==0
        pages=[p for p in d["pages"] if p["owner"]==str(s.parent)]
        assert [(p["leaf"]["ordinal"],p["offset"]) for p in pages]==list(s.data.items())
        for p in pages:
            assert p["leaf"]["pages"]==len(s.data) and p["leaf"]["logical_pages"]==s.length
            assert p["leaf"]["index"]["offset"]==s.index
        if s.tables:
            node=pages[0]["node"]
            assert [node["free"],*node.get("more_free",[])]==s.tables
        else:
            assert "node" not in pages[0]
        names={}
        for e in d["entries"]:
            if d["pages"][e["page"]]["owner"]!=str(s.parent) or e["target"]!="deleted":
                continue
            n=bytes.fromhex(e["name_hex"]).decode("ascii")
            assert n not in names and s.old[n]==int(e["object"])
            assert e["slot"]["name_hash"]==f"{name_hash(n):08x}" and e["evidence"]=="slack"
            a=e["offset"]
            assert s.raw[a+9:a+9+len(n)]==n.encode() and field(s.raw,a+4)==s.old[n]
            names[n]=s.old[n]
        assert len(names)=={"leaf":6,"sparse":119,"twoholes":36}[s.kind],(s.kind,len(names))
        deleted=[r for r in rows if r["state"]=="deleted"]
        assert len(deleted)==len(names)+len(s.labels)
        assert len({r["object"] for r in deleted})==len(deleted)
        if live:
            expected={"catalog/"+k:v for k,v in names.items()}
            assert {r["display_path"]:int(r["object"]) for r in deleted}=={**expected,**s.labels}
        else:
            assert all(r["display_path"].startswith("[directory-") for r in deleted)
        self.count=len(names)

    def compare(self,prior):
        s=self.s
        hidden,a=self.run(*self.log,review=True)
        full,b=self.run(*self.log,"--include-live",review=True)
        if prior:
            now=self.exe
            self.exe=prior
            small,n=self.run(*self.log)
            old,m=self.run(*self.log,"--include-live")
            self.exe=now
            def others(r):
                return sorted((e["object"],e["offset"],e["name_hex"],e["kind"],e["target"],e["evidence"])
                              for e in r.get("entries",[]) or [] if r["pages"][e["page"]]["owner"]!=str(s.parent))
            for earlier,later in ((small,hidden),(old,full)):
                assert earlier["unmatched_leaves"]==1 and others(earlier)==others(later)
                assert all(p["owner"]!=str(s.parent) for p in earlier["pages"])
            print("sparse previous",s.kind,n,a,m,b,flush=True)
        print(TAG,"records",s.kind,s.length,len(s.holes),len(s.old),self.count,len(s.labels),len(full["entries"]))
        return hidden,full

    def controls(self,hidden,full):
        s=self.s
        def withheld(*extra):
            d,_=self.run("--include-live",*extra)
            assert d["unmatched_leaves"]==1 and all(p["owner"]!=str(s.parent) for p in d["pages"])
            assert sum(e["target"]=="deleted" for e in d["entries"])==len(s.labels)
        changes=0
        for hole in sorted({s.holes[0],s.holes[-1]}):
            slot=s.slots[hole]
            page=next(k for k in s.data if k>hole)
            live=s.slots[page]
            # Moving the unused marker preserves the aggregate used count.
            for patch in (
                [(slot,b"\x00\x00")],
                [(slot,s.raw[live:live+2]),(live,b"\xff\xff")],
                [(s.pointers[page],((hole*s.block+16)//8).to_bytes(4,"big"))],
            ):
                try:
                    for at,v in patch:
                        assert s.raw[at:at+len(v)]!=v
                        write_at(self.path,at,v)
                    withheld()
                    changes+=1
                finally:
                    for at,v in patch:
                        write_at(self.path,at,s.raw[at:at+len(v)])
            for at in (slot,s.data[page]+s.block-1):
                withheld("--gap",f"{at}:1")
                changes+=1
        need=len(hidden["pages"])+len(hidden["entries"])
        for p in hidden["pages"]:
            if "mapping" in p:
                need+=len(p["mapping"]["blocks"])
            if "node" in p:
                need+=len(p["node"]["leaves"])+len(p["node"].get("branches",[]))+len(s.tables)
        assert self.run(*self.log,"--max-candidates",need)[0]==hidden
        self.run(*self.log,"--max-candidates",need-1,fail=True)
        assert self.run(*self.log,"--include-live")[0]==full
        print(TAG,"controls",s.kind,changes,2)
        print("sparse budget",s.kind,need,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    prior=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for kind in ("leaf","sparse","twoholes"):
        with TemporaryDirectory() as td:
            q=Review(exe,Leaf("holes") if kind=="leaf" else Sparse(kind),Path(td))
            hidden,full=q.compare(prior)
            q.controls(hidden,full)
            if os.getenv("DRE_RESTART_TEST"):
                with redirect_stdout(StringIO()):
                    q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(),full)
                print(TAG,"restart",kind,4,513,2,2)
            assert q.path.read_bytes()==q.s.raw
        del q

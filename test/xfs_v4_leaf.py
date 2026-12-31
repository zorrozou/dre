"""XF07v. Known names and positions across fragmented V4 leaf directories."""
import hashlib
import json
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from directory import tree
from ext4 import kernel_image, tool
from xfsbackup import field
from xfsdevices import listing, require_lab, write_at
from xfs_v4_catalog import ASK, Probe
from restart import Job as Restart
from storage import striped
from xfs_v4_directory import ALL

TAG = "XF07v"
GONE = {7,8,9,76,114,149,150,183}


def name_hash(name):
    h = 0
    for ch in name.encode():
        h = ((h<<7)&0xffffffff)^(h>>25)^ch
    return h


class Sample:
    mapped = False
    node = False
    gone = GONE

    def __init__(self,kind):
        self.name = ("xfs-groups-v4-node-" if self.node else "xfs-groups-v4-mapleaf-" if self.mapped else "xfs-groups-v4-leaf-")+kind
        m = {}
        x = self.raw = kernel_image(self.name,m)
        self.root, self.parent = m["roots"]
        self.ids = dict(enumerate(m["entries"]))
        self.names = {i:"leaf-%03d-"%i+hashlib.sha256(str(i).encode()).hexdigest()[:32]+".bin"
                      for i in self.ids}
        if self.mapped:
            self.names = {i:("tree-%04d-" if self.node else "deep-%03d-")%i+hashlib.shake_256(str(i).encode()).hexdigest(115)+".bin"
                          for i in self.ids}
        assert len(set(self.ids.values())) == len(set(map(name_hash,self.names.values()))) == (1312 if self.node else 472 if self.mapped else 204)
        self.block = b = field(x,4)
        self.page = b<<x[192]
        log = field(x,48,8)
        self.log = ((log>>x[124])*field(x,84)+log%(1<<x[124]))*b
        self.step = size = field(x,104,2)
        shift = x[123]+x[124]
        self.ino = (self.parent>>shift)*b*field(x,84)+(self.parent%(1<<shift))*size
        self.width = 256 if self.mapped else (56 if b==1024 else 64)
        assert self.page==4096 and x[self.ino+5]==(3 if self.mapped else 2)

    def oracle(self,path):
        x,b = self.raw,self.block
        text = tool("xfs_db","-f","-r","-c",f"inode {self.parent}","-c","bmap -d","-c","ls",path).decode()
        extents = re.findall(r"data offset (\d+) startblock \d+ \((\d+)/(\d+)\) count (\d+) flag 0",text)
        assert len(extents)==field(x,self.ino+76)>=3
        offsets = {}
        for a,group,first,count in extents:
            pos = (int(group)*field(x,84)+int(first))*b
            for j in range(0,int(count)*b,self.page):
                key = int(a)*b+j
                assert key not in offsets
                offsets[key] = pos+j
        self.index = offsets.pop(1<<35)
        if self.node:self.routes(offsets)
        self.pages = [offsets[i*self.page] for i in range(len(offsets))]
        assert len(self.pages)==(88 if self.node else 32 if self.mapped else (3 if b==1024 else 4))
        assert all(x[pos:pos+4]==b"XD2D" for pos in self.pages)
        assert any(a+self.page!=c for a,c in zip(self.pages,self.pages[1:]))
        live = {int(v[1]):(v[-2],int(v[3],16)) for line in text.splitlines()
                if (v:=line.split()) and v[-1]=="(good)"}
        expected = {n:(self.names[i],name_hash(self.names[i])) for i,n in self.ids.items() if i not in self.gone}
        assert live=={self.root:("..",name_hash("..")),self.parent:(".",name_hash(".")),**expected}
        self.refs = {}
        for i,name in self.names.items():
            where = [(j,x.index(name.encode(),p,p+self.page)-9) for j,p in enumerate(self.pages)
                     if name.encode() in x[p:p+self.page]]
            (j,start), = where
            assert field(x,start+4)==self.ids[i] and x[start+8]==len(name)
            self.refs[i] = (j,start)
        assert len({self.refs[i][0] for i in self.gone})==(15 if self.node else 9 if self.mapped else 3)


class Audit(Probe):
    tag = TAG

    def browse(self,ref,d,live):
        s = self.s
        stats,rows = tree(self.exe,ref,d)
        count,lost = len(s.ids),len(s.gone)
        root,*pages = d["pages"]
        assert root["owner"]==root["parent"]==str(s.root) and root["kind"]=="short"
        assert d["suppressed_names"]==d["unmatched_leaves"]==0 and len(pages)==len(s.pages)
        for i,(page,at) in enumerate(zip(pages,s.pages,strict=True)):
            assert page["offset"]==at and page["length"]==s.page and page["kind"]=="leaf-data"
            assert page["inode_record"]==dict(offset=s.ino,length=s.step)
            assert page["owner"]==str(s.parent) and page["parent"]==str(s.root)
            assert page["state"]=="active" and page["checksum"]=="unavailable" and "journal" not in page
            proof = dict(ordinal=i,pages=len(pages),entries=count+2,stale=lost,
                                      index=dict(offset=s.index,length=s.page),
                                      index_sha256=digest(s.raw[s.index:s.index+s.page]))
            if s.mapped:
                proof["mapping_pages"] = len(s.maps) if s.node else 1
                if i == 0:
                    assert page["mapping"]==dict(blocks=s.maps if s.node else [s.mapping])
                else:
                    assert "mapping" not in page
            else:
                assert "mapping" not in page
            if s.node:
                proof["node_leaves"] = len(s.routes_proof["leaves"])
                if i==0:assert page["node"]==s.routes_proof
                else:assert "node" not in page
            else:assert "node" not in page
            assert page["leaf"]==proof
        folder, = [r for r in rows if r["kind"]=="directory" and r["object"]==str(s.parent)]
        assert folder["page_refs"]==list(range(1,len(pages)+1))
        assert stats["directories"]==2 and stats["rows"]==(count+2 if live else lost+2)
        unknown = lost if s.block==1024 else 0
        assert stats.get("unknown_names",0)==unknown and stats["file_names"]==(count if live else lost)-unknown
        assert stats["observations"]==(count+1 if live else lost)
        present = set(s.ids) if live else s.gone
        entries = {e["display"]:e for e in d["entries"]}
        assert set(entries)=={s.names[i] for i in present}|({"catalog"} if live else set())
        bypath = {e["display_path"]:e for e in rows}
        prefix = "catalog" if live else f"[directory-{s.parent}]"
        for i in present:
            label = s.names[i]
            row,e = bypath[prefix+"/"+label],entries[label]
            assert row["object"]==e["object"]==str(s.ids[i]) and row["parent"]==str(s.parent)
            assert e["name_hex"]==label.encode().hex()
            assert e["kind"]==row["kind"]==("unknown" if unknown and i in s.gone else "file")
            assert e["target"]==row["state"]==("deleted" if i in s.gone else "allocated")
            j,at = s.refs[i]
            assert e["page"]==j+1 and e["offset"]==at
            slot = e["slot"]
            assert slot["length"]==s.width and slot["name_hash"]==f"{name_hash(label):08x}"
            assert slot["object_bytes"]==(4 if i in s.gone and (i-1 not in s.gone or s.refs[i-1][0]!=j) else 8)
            assert slot["tag_offset"]==s.pages[j]+field(s.raw,at+s.width-2,2)
            if i in s.gone:
                head = next(k for k in range(i,-1,-1) if k-1 not in s.gone or s.refs[k-1][0]!=j)
                length = next(k for k in range(head+1,count+1) if k not in s.gone or s.refs[k][0]!=j)-head
                assert e["evidence"]=="slack"
                base = s.refs[head][1]
                length *= s.width
                if s.mapped and 0<s.pages[j]+s.page-base-length<s.width:
                    length = s.pages[j]+s.page-base
                assert slot["unused"]==dict(offset=base,length=length),(i,slot,base,length)
            else:
                assert "unused" not in slot and e["evidence"]=="row"
        if not live:
            assert b"catalog" not in json.dumps(d).encode()
        args = ("query",*ref,"--directory-tree")
        hits = []
        for offset in range(0,lost,3):
            page = cli(self.exe,*args,"--hint-evidence","slack","--limit",3,"--offset",offset)
            assert page["rows"]==lost
            hits.extend(v["display_path"] for v in page["entries"])
        assert hits==[prefix+"/"+s.names[i] for i in sorted(s.gone)]
        assert cli(self.exe,*args,"--hint-kind","unknown")["rows"]==unknown
        assert cli(self.exe,*args,"--hint-name-hex",s.names[149].encode().hex(),"--hint-parent",s.parent)["rows"]==1

    def proof(self,before):
        s = self.s
        if before:
            exe,self.exe = self.exe,before
            report,_ = self.run(*self.log)
            self.exe = exe
            assert len(report["pages"])==1 and not report.get("entries") and report["unmatched_leaves"]==1
            print("V4 leaf previous",s.name,1,0)
        blank,a = self.run(*self.log,review=True)
        full,b = self.run(*self.log,"--include-live",review=True)
        assert self.run()[0]==blank and self.run("--include-live")[0]==full
        assert 0<a<b<(4<<20 if s.node else 1<<20)
        doc = dict(members=[dict(id="data",path=str(self.path),gaps=[dict(offset=s.log,length=field(s.raw,96)*s.block)])],
                   views=[],target="data")
        assert not listing(self.exe,self.root,doc,*ALL).get("candidates")
        print("V4 leaf I/O",s.name,a,b)
        print(self.tag,"pages",s.name,len(s.pages),len(s.gone),len(s.ids)+1,len(s.gone) if s.block==1024 else 0)
        return blank,full

    def faults(self,baseline):
        s,x = self.s,self.s.raw
        n = 0

        def edit(at,data,keep=None):
            nonlocal n
            try:
                if data is None:
                    d,_ = self.run("--gap",f"{at}:1")
                else:
                    write_at(self.path,at,data)
                    d,_ = self.run()
                r = d.get("entries") or []
                if keep is None:
                    assert not r and len(d.get("pages") or [])==1 and d["unmatched_leaves"]==1,(n,at,d["issues"])
                else:
                    assert {v["display"] for v in r}=={s.names[i] for i in keep} and len(r)==len(keep),(n,at,len(r))
                n += 1
            finally:
                if data is not None:
                    write_at(self.path,at,x[at:at+len(data)])

        pos = s.index
        for offset in (0,4,8,10,12,14,16,20,28,4084,4086,4088,4090,4092):
            edit(pos+offset,bytes([x[pos+offset]^0x80]))
        for offset in (0,15,1000,4095):
            edit(pos+offset,None)
        for page in s.pages:
            edit(page,b"XD2B")
            edit(page+5,bytes([x[page+5]^1]))
            edit(page+16,None)
            edit(page+4095,None)
        for i in (0,75,113,148,184,203):
            p = s.refs[i][1]
            edit(p+9,b"U")
            edit(p+s.width-2,b"\x7f\xff")
        for i in sorted(GONE):
            p = s.refs[i][1]
            edit(p+9,b"U",GONE-{i})
        # Duplicate in a different free region and a different page.
        for i,j in ((7,149),(150,114),(76,8)):
            p = s.refs[i][1]
            assert s.refs[i][0]!=s.refs[j][0]
            edit(p+9,s.names[j].encode(),GONE-{i,j})
        edit(s.refs[149][1]+4,s.ids[3].to_bytes(4,"big"),GONE-{149})
        edit(s.refs[8][1]+8,b"\xff",GONE-{8,9})
        assert self.run()[0]==baseline and self.path.read_bytes()==x
        for limit in (1,4,12):
            self.run("--max-candidates",limit,fail=True)
        print(TAG,"faults",n,3)

    def restart(self,worker,baseline):
        s=self.s
        lead=513
        packed=bytes(lead)+s.raw+bytes(-(lead+len(s.raw))%(4<<20))
        doc=striped(self.root,packed,1<<20,4)
        args=(*ASK,"--include-live","--read",f"{lead}:{len(s.raw)}")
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



if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for kind in ("mid","large","small"):
        with TemporaryDirectory() as td:
            q = Audit(exe,Sample(kind),Path(td))
            a,b = q.proof(prior)
            if kind=="mid":
                q.faults(a)
                if os.getenv("DRE_RESTART_TEST"):
                    q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),b)
            assert q.path.read_bytes()==q.s.raw
        del q

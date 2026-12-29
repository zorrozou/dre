"""Independent XFS AG loss tests. Only run in the remote lab."""
import hashlib
import os
import struct
import sys
import tempfile
from pathlib import Path

from acceptance import cli, digest
from backups import run as survey
from ext4 import kernel_image
from extmeta import crc
from indexed import deny
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsbackup import field
from xfsdevices import CURRENT_XFS
from xfsdevices import require_lab, listing, write_at

METHOD = ("--method", "surviving-groups")
ALL = (*METHOD, "--include-live")


class Image:
    def __init__(self,name):
        self.name = name
        maps = {}
        x = self.raw = kernel_image(name,maps)
        self.sector = field(x,102,2)
        self.block = field(x,4)
        self.stride = self.block * field(x,84)
        self.groups = field(x,88)
        self.shift = x[123]+x[124]
        self.log = field(x,48,8) >> x[124]
        self.uid = x[32:48].hex()
        self.alias = maps['05-live'][0] if 'child' in maps else None
        if self.alias:
            self.child,=maps['child']
            assert self.child>>self.shift and self.alias>>self.shift
        self.want = {}
        self.by_group = [set() for _ in range(self.groups)]
        for i in range(10):
            for kind,size in (("prior",16390+i*103), ("live",4221+i*3), ("empty",0)):
                tag = "%02d-%s"%(i,kind)
                body = hashlib.shake_256(tag.encode()).digest(size)
                n,parent = maps[tag]
                group = n >> self.shift
                assert n not in self.want and group == parent >> self.shift
                address = x.find(body) if body else None
                if body:
                    assert address >= 0 and address//self.stride == group
                self.want[n] = (parent,kind,body,address)
                self.by_group[group].add(n)
        assert all(self.by_group) and len(self.want)==30
        self.survive = set(self.want) - self.by_group[0]
        self.data = bytes(self.stride)+x[self.stride:]

    def outputs(self,ids):
        return sorted(self.want[n][2] for n in ids)

    def verify(self,report,files,ids,data,shift=0):
        assert report["summary"]["status"]=="partial"
        candidates = {c["id"]:c for c in report["candidates"]}
        assert len(candidates)==len(ids)==len(report["receipts"])
        seen = set()
        for receipt,body in zip(report["receipts"],files,strict=True):
            item=candidates[receipt["candidate_id"]]
            obj=item["file"]
            n=int(obj["key"]["object"])
            assert n in ids and n not in seen and obj["key"]["volume"]==self.uid
            seen.add(n)
            parent,name,original,address = self.want[n]
            assert obj["status"]==("live" if name=="live" else "deleted")
            assert obj["size"]==len(body) and body==original
            assert any(e["check"]=="XFS namespace" and e["result"]=="incomplete" for e in item["evidence"])
            if name!="live":
                assert obj["key"]["snapshot"].startswith("xlog-")
                assert any(e["check"]=="XFS log" and e["result"]=="matched" for e in item["evidence"])
            link,=[l for l in obj["links"] if l["path"]==name]
            if n==self.alias:
                alias,=[l for l in obj["links"] if l["path"]=="child/sample"]
                assert alias["parent"]==str(self.child) and not alias["proven"]
            assert len(obj["links"])==1+(n==self.alias)
            assert link["path"]==name and link["parent"]==str(parent) and not link["proven"]
            for run in obj.get("runs") or []:
                start=run["offset"]
                at=run["physical"]
                assert run["state"]=="data" and at==shift+address+start
                assert data[at:at+run["length"]]==body[start:start+run["length"]]
        assert seen==ids

    def inventory(self,exe):
        for intact,x in [(True,self.raw),(False,self.data)]:
            rows,summary,_=survey(exe,x,driver="xfs")
            assert len(rows)==1 and summary["complete"] and summary["corroborated"]==1,(rows,summary)
            row=rows[0]
            assert ("primary" in row)==intact
            assert row["size"]==len(x) and row["volume_id"]==self.uid
            assert row["block_size"]==self.block and row["fields"]["sector_size"]==self.sector
            assert row["fields"]["blocks_per_group"]*self.block==self.stride
            assert row["fields"]["groups"]==self.groups
            assert len(row["copies"])==self.groups-1
            if intact:
                assert row["primary"]["offset"]==0 and row["primary"]["page_sha256"]==digest(x[:self.sector])
                key=row["layout_sha256"]
            else:
                assert row["layout_sha256"]==key
            for i,copy in enumerate(row["copies"],1):
                at=i*self.stride
                assert copy==dict(slot=i,offset=at,length=self.sector,page_sha256=digest(x[at:at+self.sector]))

    def recover(self,exe):
        self.inventory(exe)
        with tempfile.TemporaryDirectory() as tmp:
            job=Job(exe,Path(tmp),"xfs",self.data)
            r,b=job.run(*ALL)
            self.verify(r,b,self.survive,self.data)
            print("XF06c.2",self.name,self.groups-1,"pairs",len(b),"verified",sum(map(len,b)),"bytes, empty",b.count(b""),flush=True)
            ids={n for n in self.survive if self.want[n][1]!="live"}
            r,b=job.run(*METHOD)
            self.verify(r,b,ids,self.data)
            for arg in ("live","set-01","child") if self.alias else ("live","set-01"):
                r,b=job.run(*ALL,"--directory",arg)
                assert not b and r["summary"]["withheld"]==len(self.survive)
                r,b=job.run(*ALL,"--list-only","--directory",arg)
                assert not b and not r.get("candidates")
            assert (Path(tmp)/"source").read_bytes()==self.data

    def edit(self,i,at,value):
        start=i*self.stride
        b=bytearray(self.raw[start:start+self.sector])
        b[at:at+len(value)]=value
        b[224:228]=bytes(4)
        struct.pack_into("<I",b,224,crc(b)^0xffffffff)
        return start,b

    def controls(self,exe):
        first=self.data
        step=self.stride
        b=self.block
        s=self.sector
        count=0
        assert self.log==2 and self.groups==4 and step*4==len(first)
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            data=root/"xfs"
            data.write_bytes(first)
            data.chmod(0o400)
            member=dict(id="data",path=str(data))
            doc=dict(members=[member],views=[],target="data")
            def inject(changes,expected=(),why="",opts=ALL):
                nonlocal count
                for at,body in changes:
                    write_at(data,at,body)
                try:
                    report=listing(exe,root,doc,*opts)
                    seen={int(c["file"]["key"]["object"]) for c in report.get("candidates") or []}
                    assert seen==set(expected) and why in str(report["filesystems"]),(count,expected,seen,why,str(report["filesystems"])[:400])
                    count+=1
                finally:
                    for at,body in changes:
                        write_at(data,at,first[at:at+len(body)])
            inject([],opts=("--include-live",))
            inject([],opts=("--include-live","--method","backup"))
            for other in ("standard","backup","residue","residue-trim","surviving-groups"):
                listing(exe,root,doc,*METHOD,"--method",other,invalid=True)
            inject([(0,self.raw[:3*s])])
            inject([(0,b"NTFS")],why="occupied group zero")
            inject([(2*s+71,b"!")],why="occupied group zero")
            inject([(step,bytes(4)),(3*step,bytes(4))])
            inject([(2*step+2*s+312,bytes(4))],why="log group")
            left=self.survive-self.by_group[1]
            inject([(step,bytes(s))],left)
            inject([(step+s,first[3*step+s:3*step+2*s])],left)
            inject([(step+2*s,first[3*step+2*s:3*step+3*s])],left)
            tree=step+field(first,step+2*s+20)*b
            inject([(tree,b"BAD!")],left)
            inject([self.edit(3,32,b"u"*16)],why="inconsistent secondary")
            inject([self.edit(3,56,(field(self.raw,56,8)+1).to_bytes(8,"big"))])
            inject([self.edit(i,56,b"\xff"*8) for i in (1,2,3)])
            inject([self.edit(3,176,b"\0\1")])
            inject([self.edit(i,48,bytes(8)) for i in (1,2,3)])
            inject([self.edit(3,144,b"!\x10"*4)],self.survive)
            inject([self.edit(3,192,b"\x01")])
            inject([self.edit(3,8,(field(self.raw,8,8)-1).to_bytes(8,"big"))])
            # A copied header in unrelated slack is not a geometry witness.
            at=step+32*(1<<20)
            assert not any(first[at:at+3*s])
            inject([(at,first[step:step+3*s])],self.survive)
            # Damaging a leaf directory prevents positive identification of
            # its live entry. A different deleted slot remains independent.
            parent=min(self.by_group[1])-1
            pos=step+(parent%(1<<self.shift))*field(self.raw,104,2)
            assert first[pos:pos+2]==b"IN" and self.want[parent+2][1]=="live"
            inject([(pos,b"XX")],self.survive-{parent+2})
            log=self.log*step+(field(self.raw,48,8)%(1<<self.raw[124]))*b
            assert first[log:log+4]==bytes.fromhex("feedbabe")
            inject([(log+304,bytes(16))],why="clean log")
            member["gaps"]=[dict(offset=0,length=step)]
            inject([(0,self.raw[:3*s])],self.survive)
            member["gaps"].append(dict(offset=step+s+66,length=1))
            inject([],left)
            member["gaps"].append(dict(offset=3*step+8,length=1))
            inject([])
            del member["gaps"]
            member["read"]=dict(offset=0,length=len(first)-1)
            inject([])
            assert data.read_bytes()==first
        x=bytearray(first)
        at,v=self.edit(3,192,b"\x01")
        x[at:at+len(v)]=v
        rows,summary,_=survey(exe,bytes(x),driver="xfs")
        assert len(rows)==2 and summary["conflicts"]==2 and summary["corroborated"]==0
        survey(exe,first,"--max-candidates",2,driver="xfs",denied=True)
        survey(exe,first,"--max-read",len(first)+step,driver="xfs",denied=True)
        print("XF06c.2",count,"group controls, five invalid methods, conflicting survey and two budgets",flush=True)

    def reservations(self,exe):
        # Corrupt only the data fork; preserve a valid on-disk inode CRC.
        # Independently check standard, missing primary and entire-AG loss.
        g=self.stride
        x=self.raw
        b=self.block
        s=self.sector
        ino=field(x,104,2)
        n=next(n for n in sorted(self.by_group[1]) if self.want[n][1]=="live")
        at=g+(n%(1<<self.shift))*ino
        row=x[at:at+ino]
        assert row[:2]==b"IN" and row[5]==2
        body=self.want[n][2]
        original=self.want[n][3]
        assert b<len(body)<2*b and original%b==0
        first=int.from_bytes(row[176:192],"big")
        assert first&((1<<21)-1)==2 and first>>73==0
        def changed(physical,mixed=False):
            r=bytearray(row)
            fsb=(1<<x[124])+physical
            if mixed:
                # The first block still belongs to the original file.
                r[176:192]=(first-1).to_bytes(16,"big")
                r[192:208]=((1<<73)|(fsb<<21)|1).to_bytes(16,"big")
                if field(r,120,8)&16:
                    struct.pack_into(">Q",r,24,2)
                else:
                    struct.pack_into(">I",r,76,2)
            else:
                r[176:192]=((fsb<<21)|2).to_bytes(16,"big")
            r[100:104]=bytes(4)
            struct.pack_into("<I",r,100,crc(r)^0xffffffff)
            return r
        block=[0,field(x,g+s+16),field(x,g+s+20),field(x,g+2*s+20),field(x,g+2*s+328),field(x,g+s+88)]
        index=field(x,g+s+40)
        assert field(x,g+s+48)>1 and x[g+3*s:g+3*s+4]==b"XAFL"
        block.extend([field(x,g+3*s+36+4*index),(at-g)//b])
        assert len(block)==len(set(block))
        total=0
        for raw,flags in ((x,()), (bytes(s)+x[s:],("--method","backup")), (self.data,METHOD)):
            with tempfile.TemporaryDirectory() as tmp:
                root=Path(tmp)
                job=Job(exe,root,"xfs",raw)
                path=root/"source"
                args=(*flags,"--object",str(n),"--include-live")
                for k in block:
                    write_at(path,at,changed(k))
                    # The last cell of an internal tree might precede a
                    # data block. The first block must still be missing.
                    report,bodies=job.run(*args)
                    c,=report["candidates"]
                    assert not bodies and c["content"][0]["state"]=="missing",(flags,k)
                    assert "reserved XFS allocation metadata" in str(c)
                    total+=1
                write_at(path,at,changed(block[-1],True))
                report,bodies=job.run(*args)
                c,=report["candidates"]
                assert not bodies and c["readable"]==b
                report,bodies=job.run(*args,"--allow-partial")
                assert bodies==[body[:b]]
                c,=report["candidates"]
                assert [(r["offset"],r["length"],r["state"]) for r in c["content"]]==[(0,b,"data"),(b,len(body)-b,"missing")]
                write_at(path,at,row)
                report,bodies=job.run(*args)
                assert bodies==[body]
        print("XF06c.2",total,"metadata aliases withheld, three mixed files deliver only their original first block, three restored controls",flush=True)

    def restart(self,exe,worker,opts=ALL,label="XF06c.2"):
        shift=513
        data=b"s"*shift+self.data+b"!"*((4<<20)-shift)
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            spec=striped(root,data,1<<20,4)
            args=("--driver","xfs",*opts,"--read",f"{shift}:{len(self.data)}")
            def recover(stage):
                j=Restart(exe,worker,root/(stage or "direct"),spec,args)
                p=j.plan("--save-index")
                if stage:
                    j.stop(p,stage)
                    j.call("resume",p)
                else:
                    j.call("run",p)
                r=j.report(p)
                assert sorted(j.files(p,r))==self.outputs(self.survive)
                j.call("resume",p)
                compare(j.report(p),r)
                return j,r
            j,ref=recover(None)
            for stage in ("probe","filesystem-batch","validated","reserved","writing","published","index-ready"):
                compare(recover(stage)[1],ref)
            idx=ref["summary"]["index_id"]
            p=j.plan("--from-index",idx)
            j.call("run",p)
            assert sorted(j.files(p,j.report(p)))==self.outputs(self.survive)
            p=j.plan("--max-read",len(data)+self.stride)
            j.call("run",p,fail=True)
            assert not j.output(p).exists() and j.report(p)["summary"]["status"]=="budget_exhausted"
        print(label,"four members offset 513, seven exits, repeated resume, index reuse, denied budget",flush=True)

    def upgrade(self,exe,older):
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            job=Job(exe,root,"xfs",self.raw)
            keys=[]
            for owner,other,version in ((older,exe,"7"),(exe,older,CURRENT_XFS)):
                job.exe=owner
                r,none=job.run("--include-live","--list-only","--save-index")
                assert not none and r["filesystems"][0]["driver"]["version"]==version
                key=r["summary"]["index_id"]
                keys.append(key)
                job.exe=other
                cli(other,"resume","--plan",root/"plan","--approve",r["summary"]["job_id"],fail=True)
                deny(job,"--include-live","--from-index",key)
                job.exe=owner
                report,bodies=job.run("--include-live","--from-index",key)
                assert report["summary"]["reused_index"]==key
                assert sorted(bodies)==self.outputs(self.want)
            assert keys[0]!=keys[1]
        print("XF06c.2 XFS 7/12 reject other plans and indexes, own index yields all 30 originals",flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    for name in ("xfs-groups-small","xfs-groups-large","xfs-groups"):
        image=Image(name)
        image.recover(exe)
    image.controls(exe)
    image.reservations(exe)
    image.restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve())
    if os.getenv("DRE_BEFORE_LOST_GROUP"):
        image.upgrade(exe,Path(os.environ["DRE_BEFORE_LOST_GROUP"]).resolve())

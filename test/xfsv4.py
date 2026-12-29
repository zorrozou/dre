"""Old XFS V4 images and V5 dense inode clusters in a private Linux lab."""
import os
from pathlib import Path
import sys
import tempfile

from acceptance import cli, digest
from indexed import deny
from selectfiles import Job
from xfsbackup import field
from xfsdevices import CURRENT_XFS
from xfsdevices import listing, require_lab, seal_xlog, trial, write_at
from xfsgroups import Image

MODE=("--method","v4")
ALL=(*MODE,"--include-live")


class Classic(Image):
    def verify_result(self,r,files,data,ids,detached):
        assert r["summary"]["status"]=="partial"
        fs,=r["filesystems"]
        assert fs["probe"]["volume_id"]==self.uid and "v4 without metadata CRCs" in fs["probe"]["reason"]
        seen=set()
        rows={c["id"]:c for c in r["candidates"]}
        assert len(ids)==len(rows)==len(files)
        for receipt,body in zip(r["receipts"],files,strict=True):
            c=rows[receipt["candidate_id"]]
            o=c["file"]
            n=int(o["key"]["object"])
            assert n not in seen and n in ids and self.uid==o["key"]["volume"]
            seen.add(n)
            parent,name,original,at=self.want[n]
            assert o["size"]==len(body) and body==original and receipt["sha256"]==digest(body)
            assert o["status"]==("live" if name=="live" else "deleted")
            evidence=c["evidence"]
            assert any(e["check"]=="XFS V4" and e["result"]=="corroborated" for e in evidence)
            assert not any(e["check"]=="metadata CRC32C" or "same creation time" in e["reason"] for e in evidence)
            if name!="live":
                assert any(e["check"]=="XFS log" and "V2 retirement" in e["reason"] for e in evidence)
                assert o["key"]["snapshot"].startswith("xlog-")
            prefix="" if detached else "set-%02d/"%self.folder_index[parent]
            links={(link["path"],int(link["parent"]))for link in o["links"]}
            want={(prefix+name,parent)}
            if n==self.alias:
                want.add((prefix+"child/sample",self.child))
            assert links==want,(n,links,want)
            assert all(l["proven"]==(not detached and name=="live") for l in o["links"])
            for run in o.get("runs") or []:
                offset,size=run["offset"],run["length"]
                pos=run["physical"]
                assert run["state"]=="data" and pos==at+offset
                assert data[pos:pos+size]==body[offset:offset+size]
        assert seen==ids

    def check(self,exe):
        x=self.raw
        assert field(x,100,2)&15==4 and not any(x[208:self.sector])
        self.folder_index={parent:(len(body)-4221)//3 for parent,name,body,at in self.want.values() if name=="live"}
        assert len(self.folder_index)==10
        if self.sector==4096:
            assert field(x,56,8)%64!=0
        for typ,k in (("intact",0),("primary",self.sector),("group",self.stride)):
            data=bytes(k)+x[k:]
            detached=typ=="group"
            ids=self.survive if detached else set(self.want)
            with tempfile.TemporaryDirectory() as tmp:
                job=Job(exe,Path(tmp),"xfs",data)
                r,b=job.run(*ALL,"--save-index")
                self.verify_result(r,b,data,ids,detached)
                key=r["summary"]["index_id"]
                selected=[v[2] for n,v in self.want.items() if n in ids and v[1]=="live" and self.folder_index[v[0]]==1]
                _,folder=job.run(*ALL,"--from-index",key,"--directory","set-01")
                assert folder==([] if detached else selected)
                deny(job,*MODE,"--from-index",key)
                _,dead=job.run(*MODE)
                assert sorted(dead)==self.outputs(n for n in ids if self.want[n][1]!="live")
                deny(job,"--include-live","--from-index",key)
                assert (Path(tmp)/"source").read_bytes()==data
            print("XF06c.2d",self.name,typ,len(b),sum(map(len,b)),"bytes",b.count(b""),"empty, links and source bytes checked",flush=True)

    def controls(self,exe):
        x=self.raw
        b,s,g=self.block,self.sector,self.stride
        assert self.groups==4 and self.log==2
        skip=set(self.want)-self.by_group[1]
        log=self.log*g+(field(x,48,8)%(1<<x[124]))*b
        log_end=log+field(x,96)*b
        counter=0
        def flip(pos):
            return (pos,bytes([x[pos]^1]))
        def be32(pos,k):
            return (pos,k.to_bytes(4,"big"))
        def address(n):
            return (n>>self.shift)*g+(n%(1<<self.shift))*field(x,104,2)
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            p=root/"input"
            p.write_bytes(x)
            p.chmod(0o400)
            member=dict(id="data",path=str(p))
            doc=dict(members=[member],views=[],target="data")
            def check(*changes,expect=(),args=ALL,gaps=()):
                nonlocal counter
                member["gaps"]=[dict(offset=a,length=n) for a,n in gaps]
                try:
                    for a,h in changes:
                        write_at(p,a,h)
                    report=listing(exe,root,doc,*args)
                    got=[int(c["file"]["key"]["object"]) for c in report.get("candidates") or []]
                    assert len(got)==len(expect) and set(got)==set(expect),(counter,set(got)^set(expect),str(report["filesystems"])[:242])
                    counter+=1
                finally:
                    for a,h in changes:
                        write_at(p,a,x[a:a+len(h)])
                    member.pop("gaps")
            check(args=("--include-live",))
            for other in ("standard","residue","residue-trim","backup","surviving-groups","truncated","v4"):
                listing(exe,root,doc,*MODE,"--method",other,invalid=True)
            check((0,b"NTFS"))
            check((0,bytes(s)),(s,b"BAD!"))
            check((0,bytes(s)),(2*s,b"BAD!"))
            check(flip(32))
            check(flip(63))
            check(flip(101))
            check(flip(205))
            check(flip(224))
            check(flip(g+32))
            check(flip(g+63))
            check(flip(g+11))
            check(flip(g+101))
            check((g+56,b"\xff"*8))
            check(flip(g+196))
            check(flip(g+201))
            check(flip(g+204))
            check(flip(g+224))
            check((g,b"BAD!"),(3*g,b"BAD!"))
            check(gaps=[(g+3,1),(3*g+3,1)])
            check(gaps=[(0,s)],expect=self.want)
            check(gaps=[(0,g)],expect=self.survive)
            print("XF06c.2d",counter,"geometry and scope checks plus seven invalid methods",flush=True)
            # Damage only a non-log AG. The rest can still be proved.
            agf,agi,fl=g+s,g+2*s,g+3*s
            pos=g+field(x,agf+16)*b
            bylen=g+field(x,agf+20)*b
            ibt=g+field(x,agi+20)*b
            assert x[pos:pos+4]==b"ABTB" and x[bylen:bylen+4]==b"ABTC" and x[ibt:ibt+4]==b"IABT"
            begin=counter
            for at in (pos,bylen,ibt):
                check(flip(at),expect=skip)
                check(flip(at+8),expect=skip)
                check(flip(at+19),expect=skip)
            for at in (agf+52,agf+56,agi+16,agi+28,ibt+23,ibt+27):
                check(flip(at),expect=skip)
            first=fl+field(x,agf+40)*4
            check(be32(first,field(x,agf+16)),expect=skip)
            check(be32(first,field(x,first+4)),expect=skip)
            check(be32(first,field(x,bylen+16)),expect=skip)
            check(gaps=[(bylen+13,1)],expect=skip)
            check(gaps=[(fl+1,1)],expect=skip)
            print("XF06c.2d",counter-begin,"allocation and reservation faults isolated to one group",flush=True)
            begin=counter
            for kind in ("live","prior","empty"):
                n=min(j for j in self.by_group[1] if self.want[j][1]==kind)
                slot=address(n)
                for i in (0,2,4,8,16,22,30,31,43,52,63,76,82,92,94,99):
                    check(flip(slot+i),expect=set(self.want)-{n})
                if kind=="live":
                    check(flip(slot+108),expect=set(self.want)-{n})
                    check(gaps=[(slot+113,1)],expect=set(self.want)-{n})
            root_slot=address(field(x,56,8))
            check(flip(root_slot+92))
            check(flip(root_slot+108))
            print("XF06c.2d",counter-begin,"terminal slot, flush, fork, directory and deletion faults",flush=True)
            begin=counter
            check(gaps=[(log+516,1)])
            check(flip(log+407))
            check(flip(log+534))
            at=log+max(s,1024)
            end=at+512+field(x,at+12)
            assert log<at<end<log_end
            block=x[at:end]
            seal=seal_xlog(block)
            check(flip(at+32))
            check(flip(at+559))
            for i in (4,20,36,304,320,520):
                copy=bytearray(block)
                copy[i]^=1
                seal(copy)
                check((at,copy))
            print("XF06c.2d",counter-begin,"log faults including resealed first record, total",counter,flush=True)
            assert p.read_bytes()==x
            check(expect=self.want)


def dense(exe,older):
    x=Image("xfs-groups-dense")
    assert not field(x.raw,216)&2 and field(x.raw,56,8)%64!=0
    args=("--include-live",)
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        job=Job(exe,root,"xfs",x.raw)
        r,files=job.run(*args,"--save-index")
        assert sorted(files)==x.outputs(x.want) and not r["filesystems"][0].get("issues")
        assert all(any(e["check"]=="metadata CRC32C" and e["result"]=="passed" for e in c["evidence"]) for c in r["candidates"])
        _,none=job.run(*ALL)
        assert not none
        print("XF06c.2d dense V5",len(files),sum(map(len,files)),"bytes, first chunk",field(x.raw,56,8),flush=True)
        if not older:
            return
        for owner,other,version in ((older,exe,"9"),(exe,older,CURRENT_XFS)):
            job.exe=owner
            report,none=job.run(*args,"--list-only","--save-index")
            assert not none and report["filesystems"][0]["driver"]["version"]==version
            key=report["summary"]["index_id"]
            job.exe=other
            cli(other,"resume","--plan",root/"plan","--approve",report["summary"]["job_id"],fail=True)
            deny(job,*args,"--from-index",key)
            job.exe=owner
            _,got=job.run(*args,"--from-index",key)
            assert sorted(got)==([] if version=="9" else x.outputs(x.want))
    print("XF06c.2d XFS 9/12 reject foreign plans and indexes, dense layout from zero to 30",flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    for key in ("xfs-groups-v4-small","xfs-groups-v4-large","xfs-groups-v4"):
        sample=Classic(key)
        sample.check(exe)
    sample.controls(exe)
    sample.restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(),ALL,"XF06c.2d")
    dense(exe,Path(os.environ["DRE_BEFORE_V4"]).resolve() if os.getenv("DRE_BEFORE_V4") else None)

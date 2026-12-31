"""Short XFS captures, with or without an independently verified root."""
from collections import Counter
import os
from pathlib import Path
import sys
import tempfile

from acceptance import cli, digest
from indexed import deny
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsbackup import field
from xfsdevices import CURRENT_XFS
from xfsdevices import listing, require_lab, trial, write_at
from xfsgroups import Image

METHOD=("--method","truncated")
ALL=(*METHOD,"--include-live")
PART=(*ALL,"--allow-partial")


class Prefix(Image):
    def cut(self,which,mode):
        last=(self.groups-1)*self.stride
        if which=="last":
            edge=last
        else:
            pos=max(self.want[n][3] for n in self.by_group[-1] if self.want[n][1]==which)
            edge=pos+self.block+29
            assert pos>=last and edge%512==29
        ids=set(self.survive) if mode=="lost" else set(self.want)
        if which=="last":
            ids-=self.by_group[-1]
        start=dict(main=0,header=self.sector,lost=self.stride)[mode]
        return bytes(start)+self.raw[start:edge],ids

    def check(self,r,bodies,raw,ids,lost):
        assert r["summary"]["status"]=="partial"
        p=r["filesystems"][0]["probe"]
        assert p["volume_id"]==self.uid and f"supplied prefix {len(raw)} of {len(self.raw)}" in p["reason"]
        candidates={c["id"]:c for c in r["candidates"]}
        assert {int(c["file"]["key"]["object"]) for c in candidates.values()}==ids
        got=set()
        total=Counter()
        for receipt,b in zip(r["receipts"] or [],bodies,strict=True):
            c=candidates[receipt["candidate_id"]]
            obj=c["file"]
            n=int(obj["key"]["object"])
            parent,name,want,pos=self.want[n]
            assert n not in got and obj["size"]==len(want)
            got.add(n)
            live=name=="live"
            assert obj["status"]==("live" if live else "deleted")
            assert obj["links"] and all(link["proven"]==(not lost and live) for link in obj["links"])
            assert any(link["parent"]==str(parent) and link["path"].split("/")[-1]==name for link in obj["links"])
            if not want:
                assert not b and not live and obj["key"]["snapshot"].startswith("xlog-")
                total["empty"]+=1
                continue
            expected=want[:max(0,len(raw)-pos)]
            assert b==expected and b and digest(b)==receipt["sha256"]
            total["bytes"]+=len(b)
            if b!=want:
                assert c["grade"]=="partial" and len(b)==self.block+29
                a,z=obj["runs"]
                assert a["length"]==len(b) and a["physical"]==pos
                assert z["state"]=="missing" and z["offset"]==len(b) and z["length"]==len(want)-len(b)
                assert "truncated member suffix" in z["reason"] and not z.get("member")
                assert receipt["logical"]==dict(offset=0,length=len(b))
                total["prefix"]+=1
            else:
                total["whole"]+=1
            for run in obj["runs"]:
                if run["state"]!="data":
                    continue
                at,length,i=run["physical"],run["length"],run["offset"]
                assert at==pos+i and at+length<=len(raw) and raw[at:at+length]==b[i:i+length]
        assert got=={n for n in ids if not self.want[n][2] or self.want[n][3]<len(raw)}
        return total

    def exercise(self,exe):
        total=Counter()
        for which in ("prior","live","last"):
            for mode in ("main","header","lost"):
                data,ids=self.cut(which,mode)
                with tempfile.TemporaryDirectory() as d:
                    job=Job(exe,Path(d),"xfs",data)
                    r,b=job.run(*PART,"--save-index")
                    total+=self.check(r,b,data,ids,mode=="lost")
                    idx=r["summary"]["index_id"]
                    restored,whole=job.run(*ALL,"--from-index",idx)
                    assert restored["summary"]["reused_index"]==idx
                    want=[self.want[n][2] for n in ids if not self.want[n][2] or self.want[n][3]+len(self.want[n][2])<=len(data)]
                    assert sorted(whole)==sorted(want)
                    if which!="last":
                        c,=[a for a in r["candidates"] if a["grade"]=="partial" and a["readable"]]
                        body=self.want[int(c["file"]["key"]["object"])][2]
                        _,deny_prefix=job.run(*PART,"--from-index",idx,"--candidate",c["id"],"--match-sha256",digest(body[:self.block+29]))
                        assert not deny_prefix
                    if which=="live":
                        # Only the checked full namespace can authorize a subtree.
                        _,folder=job.run(*PART,"--from-index",idx,"--directory","set-01")
                        expected=[self.want[n][2] for n in ids if self.want[n][0]==self.folder1 and self.want[n][1]=="live"]
                        assert sorted(folder)==([] if mode=="lost" else sorted(expected)),(mode,list(map(len,folder)))
                    assert (Path(d)/"source").read_bytes()==data
        assert total["prefix"]==6
        print("XF06c.2c",self.name,"nine cuts",dict(total),"default, explicit fragments, original addresses and directory selection",flush=True)
        return total

    def __init__(self,name):
        super().__init__(name)
        self.folder1=next(parent for parent,kind,body,pos in self.want.values() if kind=="live" and len(body)==4224)

    def boundaries(self,exe):
        x=self.raw
        g=self.stride
        s=self.sector
        b=self.block
        assert self.groups==4 and self.log==2
        edge=len(self.cut("prior","main")[0])
        log=(self.log*g+(field(x,48,8)%(1<<x[124]))*b)
        end=log+field(x,96)*b
        assert 2*g+3*s<log<end<3*g
        last=self.by_group[-1]
        count=0
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            path=root/"image"
            path.write_bytes(x)
            path.chmod(0o400)
            member=dict(id="data",path=str(path))
            doc=dict(members=[member],views=[],target="data")
            def check(length,expected=(),edits=(),gaps=(),why="",opts=ALL):
                nonlocal count
                member["read"]=dict(offset=0,length=length)
                member["gaps"]=[dict(offset=a,length=n) for a,n in gaps]
                for at,c in edits:
                    write_at(path,at,c)
                try:
                    report=listing(exe,root,doc,*opts)
                    got={int(c["file"]["key"]["object"]) for c in report.get("candidates") or []}
                    assert got==set(expected) and why in str(report["filesystems"]),(count,len(expected),got,str(report["filesystems"])[:374])
                    count+=1
                    return report
                finally:
                    for at,c in edits:
                        write_at(path,at,x[at:at+len(c)])
            check(len(x),why="incomplete volume")
            check(len(x)-1,self.want)
            check(3*g,set(self.want)-last)
            check(3*g+3*s-1,set(self.want)-last)
            check(3*g+3*s,set(self.want)-last)
            check(end-1,why="incomplete internal log")
            # On some images the log group keeps its own inode records
            # after the log. A full log alone cannot prove those slots.
            def present(n):
                offset=(n>>self.shift)*g+(n%(1<<self.shift))*field(x,104,2)
                return offset+field(x,104,2)<=end
            check(end,{n for n in self.want if present(n)})
            check(2*g+2*s)
            check(edge,self.want,[(224,bytes([x[224]^1]))],why="primary checksum invalid")
            check(edge,self.want,gaps=[(0,s)])
            check(edge,self.survive,gaps=[(0,g)])
            check(edge,edits=[(0,b"NTFS")])
            check(edge,edits=[(32,b"z"*16)])
            check(edge,edits=[self.edit(0,56,(field(x,56,8)+1).to_bytes(8,"big"))])
            check(edge,edits=[self.edit(1,8,(field(x,8,8)-1).to_bytes(8,"big"))])
            check(edge,edits=[self.edit(1,48,bytes(8))])
            check(edge,edits=[self.edit(3,32,b"X"*16)])
            check(edge,edits=[(g,b"BAD!"),(3*g,b"BAD!")])
            check(edge,edits=[(0,bytes(s)),(s,b"BAD!")])
            check(edge,edits=[(0,bytes(s)),(2*s,b"BAD!")])
            check(edge,edits=[(field(x,56,8)*field(x,104,2),b"XX")])
            check(edge,gaps=[(log+511,1)])
            check(edge,gaps=[(g+4,1),(3*g+4,1)])
            check(edge,opts=("--include-live",))
            check(edge,edits=[(0,bytes(s))],opts=("--include-live","--method","backup"))
            check(edge,gaps=[(0,g)],opts=("--include-live","--method","surviving-groups"))
            for other in ("standard","residue","residue-trim","backup","surviving-groups","truncated"):
                listing(exe,root,doc,*METHOD,"--method",other,invalid=True)
            assert path.read_bytes()==x
        print("XF06c.2c",count,"input boundaries and conflicts, six invalid combinations",flush=True)

    def edge_bytes(self,exe,*,method=METHOD,tag="XF06c.2c"):
        all_files=(*method,"--include-live")
        # The neighboring suffix actually exists in the source but the
        # reader is granted only an exact prefix, even for the last byte.
        n=max((n for n in self.by_group[-1] if self.want[n][1]=="prior"),key=lambda n:self.want[n][3])
        _,_,original,pos=self.want[n]
        shift=137
        data=b"!"*shift+self.raw+b"?"*73
        with tempfile.TemporaryDirectory() as tmp:
            job=Job(exe,Path(tmp),"xfs",data)
            for length in (0,1,self.sector-1,self.sector,self.block-1,self.block,self.block+1,len(original)-1,len(original)):
                args=(*all_files,"--allow-partial","--read",f"{shift}:{pos+length}","--object",str(n))
                report,files=job.run(*args)
                assert files==([original[:length]] if length else []),(length,list(map(len,files)))
                [item]=report["candidates"]
                assert item["readable"]==length
                if length<len(original):
                    missing=item["file"]["runs"][-1]
                    assert missing["state"]=="missing" and missing["offset"]==length
                if length:
                    assert item["content"][0]["physical"]==shift+pos
            path=Path(tmp)/"source"
            length=self.block+29
            member=dict(id="disk",path=str(path),read=dict(offset=shift,length=pos+length),
                        gaps=[dict(offset=shift+pos+511,length=2)])
            doc=dict(members=[member],views=[],target="disk")
            req=(*all_files,"--object",str(n))
            r,files=trial(exe,Path(tmp),doc,*req)
            assert not files and r["candidates"][0]["disposition"]=="withheld"
            r,files=trial(exe,Path(tmp),doc,*req,"--allow-partial")
            assert files==[original[:511],original[513:length]]
            [c]=r["candidates"]
            assert c["readable"]==length-2 and c["grade"]=="partial"
            assert [(p["offset"],p["length"],p["state"]) for p in c["content"]]==[
                (0,511,"data"),(511,2,"missing"),(513,length-513,"data"),(length,len(original)-length,"missing")]
            for p in c["content"]:
                if p["state"]=="data":
                    assert p["source_id"]=="disk" and p["physical"]==shift+pos+p["offset"]
            assert [rec["logical"]["offset"] for rec in r["receipts"]]==[0,513]
            assert path.read_bytes()==data
        print(tag,"nine byte boundaries with offset 137, two-byte interior gap plus absent tail, withheld neighbors intact",flush=True)

    def restart_short(self,exe,worker,*,method=METHOD,tag="XF06c.2c"):
        shift=513
        data,ids=self.cut("prior","lost")
        # Leave all removed bytes in the storage graph but outside the grant.
        raw=b"x"*shift+self.data+b"!"*((4<<20)-shift)
        want=[self.want[n][2] for n in ids if not self.want[n][2] or self.want[n][3]+len(self.want[n][2])<=len(data)]
        part=next(body[:len(data)-pos] for n,(_,_,body,pos) in self.want.items() if n in ids and body and pos<len(data)<pos+len(body))
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            spec=striped(root,raw,1<<20,4)
            args=("--driver","xfs",*method,"--include-live","--allow-partial","--read",f"{shift}:{len(data)}")
            def execute(stage):
                job=Restart(exe,worker,root/(stage or "plain"),spec,args)
                p=job.plan("--save-index")
                if stage:
                    job.stop(p,stage)
                    job.call("resume",p)
                else:
                    job.call("run",p)
                r=job.report(p)
                assert sorted(job.files(p,r))==sorted(want+[part])
                job.call("resume",p)
                compare(job.report(p),r)
                return job,r
            job,reference=execute(None)
            for stage in ("probe","filesystem-batch","validated","reserved","writing","published","index-ready"):
                compare(execute(stage)[1],reference)
            key=reference["summary"]["index_id"]
            job.args=(*args[:-1],f"{shift}:{len(data)+1}")
            plan=job.plan("--from-index",key)
            job.call("run",plan,fail=True)
            assert not job.output(plan).exists()
            job.args=args
            plan=job.plan("--max-read",len(raw)+self.stride)
            job.call("run",plan,fail=True)
            assert job.report(plan)["summary"]["status"]=="budget_exhausted"
            assert not job.output(plan).exists()
        print(tag,"four sources shift 513, seven exits, one byte wider grant refused old index, budget stopped",flush=True)

    def versions(self,exe,older):
        args=("--method","surviving-groups","--include-live")
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            job=Job(exe,root,"xfs",self.data)
            for owner,other,version in ((older,exe,"8"),(exe,older,CURRENT_XFS)):
                job.exe=owner
                report,none=job.run(*args,"--list-only","--save-index")
                assert not none and report["filesystems"][0]["driver"]["version"]==version
                key=report["summary"]["index_id"]
                job.exe=other
                cli(other,"resume","--plan",root/"plan","--approve",report["summary"]["job_id"],fail=True)
                deny(job,*args,"--from-index",key)
                job.exe=owner
                _,files=job.run(*args,"--from-index",key)
                assert sorted(files)==self.outputs(self.survive)
        print("XF06c.2c XFS 8/12 reject foreign plans and indexes, own index matches intact remainder",flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    result=Counter()
    for name in ("xfs-groups-small","xfs-groups-large","xfs-groups"):
        image=Prefix(name)
        result+=image.exercise(exe)
    print("XF06c.2c total",dict(result),flush=True)
    image.boundaries(exe)
    image.edge_bytes(exe)
    image.restart_short(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve())
    if os.getenv("DRE_BEFORE_TRUNCATED"):
        image.versions(exe,Path(os.environ["DRE_BEFORE_TRUNCATED"]).resolve())

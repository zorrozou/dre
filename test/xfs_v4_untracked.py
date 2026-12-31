"""XF07z.4. Distinguish a confirmed free record block from an indexed free inode."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from types import SimpleNamespace
from trace_reads import complete_copy, capture
from acceptance import cli
from directory import tree
from ext4 import tool
from restart import Job as Restart
from storage import striped
from xfsbackup import field
from xfsdevices import require_lab, write_at
from xfs_v4_catalog import ASK, BASE, Probe
from xfs_v4_sparse import Leaf, Sparse

TAG="XF07z.4"
METHOD="v4-released-names"
EXTRA=(*BASE,"--method",METHOD)


class Check(Probe):
    ask=EXTRA


    def oracle(self):
        s=self.s
        x,b=s.raw,s.block
        step=field(x,84)
        self.free=set()
        lines=tool("xfs_db","-f","-r","-c","freesp -d",self.path).decode().splitlines()
        assert lines[0].split()==["agno","agbno","len"]
        for row in lines[1:]:
            if row.lstrip().startswith("from"):
                break
            ag,pos,count=map(int,row.split())
            self.free.update(range(ag*step+pos,ag*step+pos+count))
        sector=field(x,102,2)
        # freesp includes active free-list entries; do not classify them
        # as ordinary vacant record locations.
        for g in range(field(x,88)):
            start=g*step*b
            first=field(x,start+sector+40)
            for j in range(field(x,start+sector+48)):
                pos=start+3*sector+4*((first+j)%(sector//4))
                self.free.remove(g*step+field(x,pos))
        assert len(self.free)==sum(field(x,g*step*b+sector+52) for g in range(field(x,88)))
        self.expected={"leaf":0,"sparse":217,"twoholes":2}[s.kind]

    def browse(self,ref,d,live):
        s=self.s
        stats,rows=tree(self.exe,ref,d)
        assert stats.get("untracked_names",0)==self.expected
        extra=[e for e in d["entries"] if e["target"]=="untracked"]
        assert len(extra)==self.expected and len(set(e["object"] for e in extra))==self.expected
        assert any("no indexed inode slot" in i["reason"] for i in d["issues"])
        x,b=s.raw,s.block
        size=field(x,104,2)
        shift=x[123]+x[124]
        for e in extra:
            name=bytes.fromhex(e["name_hex"]).decode("ascii")
            number=s.old[name]
            assert int(e["object"])==number and e["evidence"]=="slack"
            start=(number>>shift)*field(x,84)*b+(number%(1<<shift))*size
            assert start//b in self.free and e["slot"]["untracked_record"]==dict(offset=start,length=size)
            at=e["offset"]
            assert field(x,at+4)==number and x[at+9:at+9+len(name)]==name.encode()
            assert d["pages"][e["page"]]["owner"]==str(s.parent)
        q=("query",*ref,"--directory-tree","--hint-under",s.parent,"--hint-evidence","slack")
        selected=cli(self.exe,*q,"--hint-state","untracked","--limit",256,
                     "--hint-chain","rooted" if live else "gapped")
        assert selected["rows"]==self.expected
        assert selected.get("entries",[])==[r for r in rows if r["state"]=="untracked"]
        trusted=cli(self.exe,*q,"--hint-state","deleted","--summary")
        assert trusted["rows"]==len(d["entries"])-sum(e["target"]!="deleted" for e in d["entries"])
        assert not trusted.get("untracked_names")
        if extra:
            first=extra[0]
            assert not cli(self.exe,*q,"--hint-object",first["object"],"--hint-state","deleted")["rows"]
            assert cli(self.exe,*q,"--hint-object",first["object"],"--hint-state","untracked")["rows"]==1

    def check(self,prior):
        results=[]
        for args in ((),("--include-live",)):
            self.ask=ASK
            before,a=self.run(*self.log,*args)
            if prior:
                current=self.exe
                self.exe=prior
                old,n=self.run(*self.log,*args)
                assert old["driver"]["name"]==before["driver"]["name"]=="xfs"
                old["driver"]["version"]=before["driver"]["version"]
                assert (old,n)==(before,a),[k for k in before if before[k]!=old.get(k)]
                self.exe=current
            self.ask=EXTRA
            after,b=self.run(*self.log,*args,review=True)
            assert a==b and before["pages"]==after["pages"]
            assert before["entries"]==[e for e in after["entries"] if e["target"]!="untracked"]
            assert before["suppressed_names"]==after["suppressed_names"]+self.expected
            results.append(after)
        hidden,live=results
        print(TAG,"records",self.s.kind,len(hidden["entries"])-self.expected,self.expected,len(live["entries"]),b)
        return hidden,live

    def check_reads(self,live):
        s=self.s
        b=s.block
        missing=sorted({e["slot"]["untracked_record"]["offset"]//b for e in live["entries"] if e["target"]=="untracked"})
        assert missing and all(k in self.free for k in missing)
        args=[]
        windows=[]
        before=0
        for k in missing:
            if before<k*b:
                windows.append((before,k*b))
            before=(k+1)*b
            args.extend(("--gap",f"{k*b}:{b}"))
        if before<len(s.raw):
            windows.append((before,len(s.raw)))
        assert self.run(*self.log,"--include-live",*args)[0]==live
        print(TAG,"unreadable",s.kind,len(missing))
        if os.getenv("DRE_XFS_UNTRACKED_IO")=="1":
            def check():
                with TemporaryDirectory(dir=self.root) as td:
                    root=Path(td)
                    work,out=root/"work",root/"out"
                    work.mkdir()
                    out.mkdir()
                    p=cli(self.exe,"plan","--source",self.path,"--work",work,"--output",out,*EXTRA,"--include-live",*self.log)
                    j=SimpleNamespace(exe=self.exe,src=self.path,root=root,ref=lambda v:("--work",work,"--job",v["id"]))
                    info,total,count=capture(j,p,windows,0)
                    assert info["directories"]==live and not list(out.iterdir())
                    print("untracked I/O",s.kind,len(missing),total,count,flush=True)
            complete_copy(check)

    def controls(self,hidden,live):
        s=self.s
        rows=[e for e in live["entries"] if e["target"]=="untracked"]
        if not rows:
            return
        # Gaps where the absent record would have been do not change the
        # report. An unreadable current allocation index must withhold it.
        self.check_reads(live)
        root=field(s.raw,field(s.raw,102,2)+20)*s.block
        assert s.raw[root:root+4]==b"ABTC"
        bad,_=self.run("--include-live","--gap",f"{root}:1")
        assert not bad.get("pages") and not bad.get("entries")
        row=rows[0]
        pos=row["offset"]+4
        for wrong in (0,s.root,s.parent,0xffffffff):
            try:
                write_at(self.path,pos,wrong.to_bytes(4,"big"))
                bad,_=self.run(*self.log,"--include-live")
                assert all(e["offset"]!=row["offset"] for e in bad["entries"])
                assert sum(e["target"]=="untracked" for e in bad["entries"])==len(rows)-1
            finally:
                write_at(self.path,pos,s.raw[pos:pos+4])
        need=len(hidden["pages"])+len(hidden["entries"])
        for p in hidden["pages"]:
            if "mapping" in p:
                need+=len(p["mapping"]["blocks"])
            if "node" in p:
                need+=len(p["node"]["leaves"])+len(p["node"].get("branches",[]))+len(s.tables)
        assert self.run(*self.log,"--max-candidates",need)[0]==hidden
        self.run(*self.log,"--max-candidates",need-1,fail=True)
        assert self.run(*self.log,"--include-live")[0]==live
        print(TAG,"controls",s.kind,4,2,need)

    def denied(self):
        with TemporaryDirectory(dir=self.root) as td:
            path=Path(td)
            work,out=path/"work",path/"out"
            work.mkdir()
            out.mkdir()
            cmd=("plan","--source",self.path,"--work",work,"--output",out,"--driver","xfs","--method",METHOD)
            for args in ((),("--list-only",),("--inspect-allocation",),("--inspect-directories","--directory-history"),
                         ("--inspect-directories","--method","v4-owners"),("--inspect-directories","--save-index")):
                cli(self.exe,*cmd,*args,fail=True)
            assert not list(out.iterdir()) and not list(work.iterdir())
        print(TAG,"isolated",6)


    def restart(self,worker,baseline):
        s=self.s
        lead=513
        packed=bytes(lead)+s.raw+bytes(-(lead+len(s.raw))%(4<<20))
        doc=striped(self.root,packed,1<<20,4)
        args=(*EXTRA,"--include-live","--read",f"{lead}:{len(s.raw)}")
        for stage in ("created","done"):
            j=Restart(self.exe,worker,self.root/stage,doc,args)
            p=j.plan()
            j.stop(p,stage)
            for _ in range(2):
                j.call("resume",p)
                result=j.report(p)
                assert result["directories"]==baseline
                assert result["summary"]["written"]==0 and not list(j.out.iterdir())
        print(TAG,"restart",self.s.kind,4,lead,2,2,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    earlier=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for kind in ("leaf","sparse","twoholes"):
        with TemporaryDirectory() as td:
            q=Check(exe,Leaf("holes") if kind=="leaf" else Sparse(kind),Path(td))
            q.oracle()
            hidden,live=q.check(earlier)
            q.controls(hidden,live)
            if kind=="sparse":
                q.denied()
            if q.expected and os.getenv("DRE_RESTART_TEST"):
                q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(),live)
            assert q.path.read_bytes()==q.s.raw
        del q

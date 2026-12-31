"""XF07u. Current XFS V4 directory observations with no usable log."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from directory import tree
from restart import Job as Restart
from storage import striped
from xfsbackup import field
from xfsdevices import listing, require_lab, write_at
from xfs_v4_directory import ALL, Catalog, GONE

TAG="XF07u"
BASE=("--driver","xfs","--inspect-directories")
ASK=(*BASE,"--method","v4-owners")


class Probe:
    ask=ASK

    def __init__(self,exe,s,root):
        self.exe,self.s,self.root=exe,s,root
        self.path=root/"image"
        self.path.write_bytes(s.raw)
        self.path.chmod(0o400)
        s.oracle(self.path)
        self.log=("--gap",f"{s.log}:{field(s.raw,96)*s.block}")

    def run(self,*extra,review=False,fail=False):
        with TemporaryDirectory(dir=self.root) as temp:
            path=Path(temp)
            work,out=path/"work",path/"out"
            work.mkdir()
            out.mkdir()
            plan=path/"plan"
            p=cli(self.exe,"plan","--source",self.path,"--work",work,"--output",out,*self.ask,*extra)
            assert "+directory-slots/1" in p["algorithm"] and p["request"]["inspect_directories"]
            assert not list(out.iterdir()) and not list(work.iterdir())
            plan.write_text(json.dumps(p))
            auth=("--plan",plan,"--approve",p["id"])
            result=cli(self.exe,"run",*auth,fail=fail)
            assert not list(out.iterdir())
            if fail:
                return
            ref=("--work",work,"--job",p["id"])
            r=cli(self.exe,"query",*ref)
            assert result==r["summary"] and result["status"]=="partial"
            assert result["written"]==result["delivered"]==result["candidates"]==0
            assert not r.get("receipts") and not r.get("candidates") and not r.get("filesystems")
            d=r["directories"]
            if review:
                self.browse(ref,d,"--include-live" in extra)
                cli(self.exe,"resume",*auth)
                assert cli(self.exe,"query",*ref)["directories"]==d
                assert not list(out.iterdir())
            return d,result["read_bytes"]

    def browse(self,ref,d,live):
        s=self.s
        stats,rows=tree(self.exe,ref,d)
        assert d["status"]=="partial" and d["block_size"]==s.block
        root,block=d["pages"]
        assert root["owner"]==root["parent"]==str(s.root) and root["kind"]=="short"
        assert block["owner"]==str(s.parent) and block["parent"]==str(s.root)
        assert block["kind"]=="block" and block["offset"]==s.at and block["length"]==s.page
        assert all(p["state"]=="active" and p["checksum"]=="unavailable" and "journal" not in p for p in d["pages"])
        assert d["free_blocks_inspected"]==d["unreadable_blocks"]==d["suppressed_names"]==0
        assert len(d["entries"])==(19 if live else 4)
        want={i for i in s.ids if live or i in GONE}
        unknown=(s.block==1024)
        assert stats["observations"]==(19 if live else 4)
        assert stats["directories"]==2 and stats.get("unknown_names",0)==(4 if unknown else 0)
        assert stats["file_names"]==len(want)-(4 if unknown else 0)
        assert stats["rows"]==len(want)+2==len(rows)
        byname={x["display"]:x for x in d["entries"]}
        assert set(byname)=={s.names[i] for i in want}|({"catalog"} if live else set())
        prefix="catalog" if live else f"[directory-{s.parent}]"
        files={row["display_path"]:row for row in rows if row["kind"]!="directory"}
        for i in want:
            name=s.names[i]
            row=files[prefix+"/"+name]
            assert row["object"]==str(s.ids[i]) and row["parent"]==str(s.parent)
            assert row["state"]==("deleted" if i in GONE else "allocated")
            entry=byname[name]
            assert entry["display"]==name and entry["name_hex"]==name.encode().hex()
            assert entry["object"]==row["object"] and entry["target"]==row["state"]
            assert row["kind"]==entry["kind"]==("unknown" if i in GONE and unknown else "file")
            pos=s.at+48+32*i
            slot=entry["slot"]
            assert entry["page"]==1 and entry["offset"]==pos and slot["length"]==32
            assert s.raw[pos+9:pos+9+len(name)]==name.encode()
            h=0
            for ch in name.encode():
                h=((h<<7)&0xffffffff)^(h>>25)^ch
            assert slot["name_hash"]==f"{h:08x}"
            assert slot["object_bytes"]==(4 if i in (6,14) else 8)
            assert slot["tag_offset"]==s.at+field(s.raw,pos+30,2)
            if i in GONE:
                gap,n=(496,32) if i==14 else (240,96)
                assert slot["unused"]==dict(offset=s.at+gap,length=n) and entry["evidence"]=="slack"
            else:
                assert "unused" not in slot and entry["evidence"]=="row"

        args=("query",*ref,"--directory-tree")
        chain="rooted" if live else "gapped"
        from directory_scope import check_xfs
        check_xfs(self.exe,args,chain,s.root,s.parent,len(want),unknown)
        old=cli(self.exe,*args,"--hint-evidence","slack","--limit",2)
        after=cli(self.exe,*args,"--hint-evidence","slack","--limit",2,"--offset",old["next"])
        assert old["next"]==2 and old["rows"]==after["rows"]==4 and not after.get("next")
        assert [e["display_path"] for e in old["entries"]+after["entries"]]==[prefix+"/"+s.names[i] for i in sorted(GONE)]
        assert cli(self.exe,*args,"--hint-name-hex",s.names[7].encode().hex(),"--hint-parent",s.parent)["rows"]==1
        assert cli(self.exe,*args,"--hint-kind","unknown")["rows"]==(4 if unknown else 0)
        assert cli(self.exe,*args,"--hint-evidence","journal")["rows"]==0
        assert cli(self.exe,*args,"--hint-state","allocated","--hint-kind","file")["rows"]==(14 if live else 0)
        if not live:
            assert b"catalog" not in json.dumps(d).encode()
        return d

    def positive(self,before):
        s=self.s
        if before:
            with TemporaryDirectory(dir=self.root) as tmp:
                r=Path(tmp)
                (r/"out").mkdir()
                (r/"work").mkdir()
                cli(before,"plan","--source",self.path,"--work",r/"work","--output",r/"out",*ASK,fail=True)
                assert not list((r/"out").iterdir()) and not list((r/"work").iterdir())
            print("catalog previous denied",s.name,flush=True)
        a,read=self.run(*self.log,review=True)
        b,full=self.run(*self.log,"--include-live",review=True)
        assert 0<read<full<1<<20
        assert self.run()[0]==a
        assert self.run("--include-live")[0]==b
        doc=dict(members=[dict(id="data",path=str(self.path),gaps=[dict(offset=s.log,length=field(s.raw,96)*s.block)])],views=[],target="data")
        result=listing(self.exe,self.root,doc,*ALL)
        assert not result.get("candidates")
        print("catalog I/O",s.name,read,full,flush=True)
        print(TAG,"pages",s.name,2,4,19,4 if s.block==1024 else 0,flush=True)
        return a,b

    def controls(self,baseline):
        s,x=self.s,self.s.raw
        with TemporaryDirectory(dir=self.root) as tmp:
            r=Path(tmp)
            out,work=r/"out",r/"work"
            out.mkdir()
            work.mkdir()
            invalid=[BASE,(*BASE,"--method","v4"),(*BASE,"--method","v4-primary"),
                     (*BASE,"--method","v4-free"),(*BASE,"--method","current"),
                     (*ASK,"--method","v4-owners"),(*ASK,"--directory-history"),(*ASK,"--save-index"),
                     (*ASK,"--object",s.ids[6]),(*ASK,"--directory","catalog"),
                     (*ASK,"--inspect-allocation","0:512"),(*ASK,"--allow-partial"),
                     (*ASK,"--list-only"),(*ASK,"--match-sha256","f"*64),
                     ("--driver","ext4","--inspect-directories","--method","normal")]
            for extra in invalid:
                cli(self.exe,"plan","--source",self.path,"--work",work,"--output",out,*extra,fail=True)
            assert not list(work.iterdir()) and not list(out.iterdir())
        for opt,n in [("--max-candidates",1),("--max-candidates",5),("--max-read",2048)]:
            self.run(opt,n,fail=True)
        print(TAG,"grants",len(invalid),3,flush=True)
        count=0

        def changed(at,edit,want=(),pages=2):
            nonlocal count
            try:
                if edit is None:
                    d=self.run("--gap",f"{at}:1")[0]
                else:
                    write_at(self.path,at,edit)
                    d=self.run()[0]
                assert len(d.get("pages") or [])==pages,(count,d.get("issues"))
                items=d.get("entries") or []
                assert {v["display"] for v in items}=={s.names[i] for i in want} and len(items)==len(want),(count,items)
                count+=1
            finally:
                if edit is not None:
                    write_at(self.path,at,x[at:at+len(edit)])

        p=s.at
        for i in (0,8,24,32,47,56,79,241,243,335,627,4088,4092):
            changed(p+i,bytes([x[p+i]^1]),pages=1)
        changed(p+283,None,pages=1)
        changed(p+240+9,b"X",{7,8,14})
        changed(p+272+9,b"X",{6,8,14})
        changed(p+304+9,b"X",{6,7,14})
        changed(p+496+9,b"X",{6,7,8})
        changed(p+272+8,b"\xff",{6,14})
        changed(p+272+30,b"\xff\xff",{6,14})
        changed(p+240+4,s.ids[1].to_bytes(4,"big"),{7,8,14})
        changed(p+272,s.ids[1].to_bytes(8,"big"),{6,8,14})
        changed(p+304,(1<<48).to_bytes(8,"big"),{6,7,14})
        changed(p+272+9,s.names[8].encode(),{6,14})
        changed(p+272+28,b"\x09",{6,8,14})
        changed(p+240+4,bytes(90),{14})
        changed(p+496+4,bytes(26),{6,7,8})
        i=baseline["pages"][1]["inode_record"]["offset"]
        changed(i+55,None,pages=0)
        # Affect a different allocation group.
        stride=s.block*field(x,84)
        changed(stride+field(x,102,2)+56,None,pages=0)
        changed(stride+field(x,102,2)+56,b"\xff",pages=0)
        assert self.run()[0]==baseline and self.path.read_bytes()==x
        print(TAG,"changes",count,flush=True)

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
        print(TAG,"restart",4,lead,2,2,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    prior=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for kind in ("mid","large","small"):
        with TemporaryDirectory() as tmp:
            q=Probe(exe,Catalog(kind),Path(tmp))
            a,b=q.positive(prior)
            if kind=="mid":
                q.controls(a)
                if os.getenv("DRE_RESTART_TEST"):
                    q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),b)
            assert q.path.read_bytes()==q.s.raw
        del q

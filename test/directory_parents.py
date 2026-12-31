"""RU04l. Keep current directory names under a narrower metadata grant."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from directory import make
from directory_hints import HISTORY, TREE, job, output, state, pages
from directory_snapshot import INIT, PIN
from ext4 import kernel_image,tool
from restart import Job,encoded
from storage import striped
from xfs_v4_catalog import ASK,BASE
from xfs_v4_folder_links import Sample
from xfs_v4_untracked import EXTRA
from xfs_v4_sparse import Sparse
from xfsdevices import require_lab

TAG="RU04l"
NARROW="--include-live-directories"
WIDE="--include-live"
EXT=("--driver","ext4","--inspect-directories")
CAP="--max-candidates"


def run(exe,x,args,expect=False):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src,work,out,plan=(root/name for name in ("disk","work","out","plan"))
        src.write_bytes(x)
        src.chmod(0o400)
        work.mkdir()
        out.mkdir()
        p=cli(exe,"plan","--source",src,"--work",work,"--output",out,*args)
        assert ("directory-parents/1" in p["algorithm"])==(NARROW in args)
        assert p["request"].get("include_live_directories",False)==(NARROW in args)
        assert p["request"].get("include_live",False)==(WIDE in args)
        plan.write_text(json.dumps(p))
        proc=subprocess.run([exe,"run","--plan",plan,"--approve",p["id"]],capture_output=True,timeout=90)
        assert not list(out.iterdir())
        if expect:
            assert proc.returncode and b"budget" in proc.stderr.lower(),(args,proc.stderr[-180:])
            return
        assert not proc.returncode,(args,proc.stderr[-180:])
        assert json.loads(proc.stdout)["written"]==0
        r=cli(exe,"query","--work",work,"--job",p["id"])
        assert r["summary"]["delivered"]==0 and not r.get("candidates") and not r.get("receipts")
        return r["directories"],r["summary"]["read_bytes"]


def allowed(d):
    for e in d.get("entries",[]):
        if e["target"]!="allocated":
            yield e
            continue
        p=d["pages"][e["page"]]
        if e["kind"]=="directory" and e["evidence"]=="row" and p["state"]=="active" and not p.get("journal"):
            yield e


def inspect(exe,source,args):
    with job(exe,source,*args,NARROW) as ref:
        before=state(ref)
        d=cli(exe,"query",*ref)["directories"]
        live=[e for e in d["entries"] if e["target"]=="allocated"]
        assert live and list(allowed(d))==d["entries"]
        q=("query",*ref,TREE)
        info=cli(exe,*q,INIT,"--summary")
        seal=info["snapshot"]
        _,deleted,_=pages(exe,ref,PIN,seal,"--hint-state","deleted","--hint-chain","rooted",limit=32)
        assert not cli(exe,*q,PIN,seal,"--hint-kind","file","--hint-state","allocated")["rows"]
        assert before==state(ref)
        if deleted:
            i=deleted[0]["entry_refs"][0]
            detail=cli(exe,"query",*ref,PIN,seal,"--directory-entry",i)
            assert detail["chain"]=="rooted" and detail["entry"]["target"]=="deleted"
        return d,deleted,len(live)


def controls(exe,raw):
    with TemporaryDirectory() as t:
        root=Path(t)
        w,o,x=(root/name for name in ("work","out","image"))
        w.mkdir()
        o.mkdir()
        x.write_bytes(raw)
        cmd=("plan","--source",x,"--output",o,"--work",w)
        wrong=(("--driver","ext4"),(*EXT,WIDE),(*EXT,"--save-index"),(*EXT,"--list-only"),
               (*BASE,),(*ASK,HISTORY),(*EXTRA,WIDE),("--driver","ntfs","--inspect-directories"))
        for args in wrong:output(exe,*cmd,*args,NARROW,fail=True)
        plans=[cli(exe,*cmd,*EXT,*a) for a in ((),(WIDE,),(NARROW,))]
        assert len({p["id"] for p in plans})==3
        plan=root/"p"
        plan.write_text(json.dumps(plans[2]))
        for p in plans[:2]:
            output(exe,"run","--plan",plan,"--approve",p["id"],fail=True)
        assert not list(w.iterdir()) and not list(o.iterdir())
        cli(exe,"run","--plan",plan,"--approve",plans[2]["id"])
        ref=("--work",w,"--job",plans[2]["id"])
        path=w/("job-"+ref[3])/"state.json"
        saved=path.read_bytes()
        env=json.loads(saved)
        b=env["body"]
        d=b["report"]["directories"]
        e=next(x for x in d["entries"] if x["target"]=="allocated")
        e["kind"]="file"
        b["source_digest"]=digest(encoded(d))
        env["digest"]=digest(encoded(b))
        try:
            path.write_bytes(encoded(env))
            output(exe,"query",*ref,TREE,INIT,fail=True)
            output(exe,"resume","--plan",plan,"--approve",ref[3],fail=True)
        finally:
            path.write_bytes(saved)
        assert not list(o.iterdir())
        print(TAG,"negative",len(wrong),2,2,flush=True)


def ext(exe,old):
    for size,large in ((1024,False),(2048,False),(4096,False),(1024,True)):
        x,truth=make(size,"parent-node-history" if large else "small")
        args=(*EXT,*([HISTORY] if large else []))
        d,deleted,n=inspect(exe,x,args)
        all_names,reads=run(exe,x,(*args,WIDE))
        hidden,_=run(exe,x,args)
        assert list(allowed(all_names))==d["entries"]
        assert d["pages"]==all_names["pages"]
        assert [e for e in d["entries"] if e["target"]!="allocated"]==hidden["entries"]
        if old:
            assert run(old,x,(*args,WIDE))==(all_names,reads)
        if large:
            assert sum(e["evidence"]=="journal" for e in d["entries"])==3
            assert len([r for r in deleted if r["display_path"].endswith("/member.dat")])==3
            need=len(d["entries"])+len(d["pages"])
            assert run(exe,x,(*args,NARROW,CAP,need))[0]==d
            run(exe,x,(*args,NARROW,CAP,need-1),True)
            run(exe,x,(*args,WIDE,CAP,need),True)
            print(TAG,"budget",need,flush=True)
        elif size==1024:controls(exe,x)
        print(TAG,"ext4",size,len(all_names["entries"]),len(d["entries"]),n,len(deleted),flush=True)


def split_image():
    facts={}
    raw=kernel_image("xfs-groups-v4-links-split",facts)
    root,parent,*children=facts["roots"]
    known={}
    with TemporaryDirectory() as tmp:
        image=Path(tmp)/"xfs"
        image.write_bytes(raw)
        image.chmod(0o400)
        def names(ino):
            rows=tool("xfs_db","-f","-r","-c",f"inode {ino}","-c","ls",image).decode()
            return {v[-2]:int(v[1]) for line in rows.splitlines() if (v:=line.split()) and v[-1]=="(good)"}
        assert names(root)["catalog"]==parent
        group=names(parent)
        assert group[".."]==root
        for child,folder,ids,numbers in zip(children,("north","south"),facts["ordinary"],facts["invoices"],strict=True):
            assert group[folder]==child
            entries=names(child)
            assert entries.pop("..")==parent and entries.pop(".")==child
            assert len(ids)==17500 and len(numbers)==24
            for i,n in enumerate(ids):assert entries.pop(f"live-{i:05d}")==n
            for i,n in enumerate(numbers):
                label=f"invoice-{i:03d}.csv"
                if i in (7,16):
                    assert label not in entries
                    known[f"catalog/{folder}/{label}"]=str(n)
                else:assert entries.pop(label)==n
            assert not entries
    return raw,known


def xfs(exe,old,worker):
    x,truth=split_image()
    d,rows,n=inspect(exe,x,ASK)
    assert {a["display_path"]:a["object"] for a in rows}==truth,(rows,truth)
    assert n==3 and len(d["entries"])==7 and d["suppressed_names"]==35044
    assert not any("live-" in e["display"] for e in d["entries"])
    run(exe,x,(*ASK,WIDE,CAP,32768),True)
    if old:run(old,x,(*ASK,WIDE,CAP,32768),True)
    hidden,_=run(exe,x,ASK)
    assert [e for e in d["entries"] if e["target"]!="allocated"]==hidden["entries"]
    assert d["pages"]==hidden["pages"]
    print(TAG,"split",len(d["pages"]),len(d["entries"]),len(rows),d["suppressed_names"],flush=True)
    if worker:
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            lead=513
            packed=bytes(lead)+x+bytes(-(lead+len(x))%(4<<20))
            doc=striped(root,packed,1<<20,4)
            args=(*ASK,NARROW,"--read",f"{lead}:{len(x)}")
            for stage in ("created","done"):
                j=Job(exe,worker,root/stage,doc,args)
                p=j.plan()
                j.stop(p,stage)
                for _ in range(2):
                    j.call("resume",p)
                    assert j.report(p)["directories"]==d and not list(j.out.iterdir())
            print(TAG,"restart",4,lead,2,2,flush=True)
    del x
    for mode in ("mid","sparse"):
        sample=Sample(mode) if mode=="mid" else Sparse(mode)
        args=ASK if mode=="mid" else EXTRA
        d,rows,n=inspect(exe,sample.raw,args)
        full,_=run(exe,sample.raw,(*args,WIDE))
        assert list(allowed(full))==d["entries"]
        assert sum(e["target"]=="untracked" for e in d["entries"])==(217 if mode=="sparse" else 0)
        wanted={f"catalog/{name}/invoice-{i:03d}.csv":str(ids[i]) for name,ids in zip(("north","south"),sample.invoices,strict=True) for i in (7,16)}
        assert {r["display_path"]:r["object"] for r in rows if "invoice-" in r["display_path"]}==wanted
        assert n==3 and len(rows)==(123 if mode=="sparse" else 4),(n,len(rows))
        assert sum(e["target"]=="deleted" for e in d["entries"])==len(rows)
        if old:assert run(old,sample.raw,(*args,WIDE))[0]==full
        print(TAG,mode,len(full["entries"]),len(d["entries"]),n,flush=True)
        del sample


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    ext(exe,old)
    xfs(exe,old,os.getenv("DRE_RESTART_TEST"))

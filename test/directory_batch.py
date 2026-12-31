"""RU04k. Reconstruct every individual witness from a shared response."""
import json
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from directory import make
from directory_entry import DETAIL, HISTORY, OPTIONS, PIN, job, output, read, state
from querytokens import offline
from restart import Job, snapshot
from storage import gpt_ext4_disk, striped
from trace_reads import DETACHED, IncompleteTrace, complete_copy, records, trace_command
from xfs_v4_sparse import Sparse
from xfs_v4_untracked import EXTRA
from xfsdevices import require_lab

TAG="RU04k"
GROUP="--directory-entries"


def expand(b):
    common=dict(b)
    pages=common.pop("pages")
    owners=common.pop("ancestors")
    items=common.pop("items")
    byid={v["page_ref"]:{k:a for k,a in v.items() if k!="page_ref"} for v in pages}
    assert len(byid)==len(pages) and len({o["object"] for o in owners})==len(owners)
    refs={}
    used={}
    out=[]
    for item in items:
        x=dict(item)
        ids=x.pop("ancestor_indexes")
        assert ids and all(0<=i<len(owners) for i in ids)
        num=x["entry"]["page"]
        refs[num]=None
        used.update(dict.fromkeys(ids))
        out.append(dict(common,**x,page=byid[num],ancestors=[owners[i] for i in ids]))
    assert list(refs)==list(byid) and list(used)==list(range(len(owners)))
    return out


def observe(exe,cmd,ref,raw):
    path=ref[1]/("job-"+ref[-1])/"state.json"
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        p=trace_command(root,[path],[exe,*map(str,cmd)])
        assert not p.returncode and p.stdout==raw,p.stderr[-180:]
        total=count=0
        for line in records(root):
            if line==DETACHED:
                raise IncompleteTrace("checkpoint")
            match=re.fullmatch(r'read\(\d+, ""(?:\.\.\.)?, (\d+)\)\s+= (\d+)',line)
            assert match,line[:170]
            n,got=map(int,match.groups())
            assert 0<=got<=n
            total+=got
            count+=1
        assert total==path.stat().st_size and count,(total,count)
        print("checkpoint bytes",total,count,flush=True)


def compare(exe,ref,old,select,tag,measure=None,audit=False):
    before=state(ref)
    trace,seal,d,_=read(exe,ref,old)
    ids=select(d)
    assert 1<=len(ids)<=64
    cmd=("query",*ref,PIN,seal)
    whole=(*cmd,GROUP,",".join(map(str,ids)))
    raw=output(exe,*whole)
    b=json.loads(raw)
    assert output(exe,*whole)==raw
    copies=expand(b)
    assert [x["entry_ref"] for x in copies]==ids
    individual=[]
    for i,x in zip(ids,copies,strict=True):
        v,single=trace(i)
        assert v==x,(v,x)
        if old:assert output(old,*cmd,DETAIL,i)==single
        individual.append(single)
    if audit:observe(exe,whole,ref,raw)
    if measure:
        count,trial=measure
        for n in (1,8,64):
            chunk=output(exe,*cmd,GROUP,",".join(map(str,ids[:n])))
            assert expand(json.loads(chunk))==copies[:n]
            print("batch tokens",trial,n,sum(count(s) for s in individual[:n]),count(chunk),flush=True)
    else:
        print(TAG,*tag,len(ids),len(b["pages"]),len(b["ancestors"]),flush=True)
    assert before==state(ref)
    return seal,len(d["entries"])


def invalid(exe,ref,old,pin,n):
    opts=[(GROUP,v,PIN,pin) for v in ("","-1","1,",",1","0,,1","0, 1","0,01","0,0","0x1","0,+1",
                                          "1,32768",f"0,{n}","0,"*220+"1",",".join(map(str,range(65))))]
    opts.extend([(GROUP,"1,0"),(GROUP,"1,0",PIN,"a"*64)])
    for x in ((DETAIL,1),("--limit",1),("--tree",),("--with-snapshot",),(GROUP,"0"),("--hint-name","x")):
        opts.append((GROUP,"0,1",PIN,pin,*x))
    for arg in opts:output(exe,"query",*ref,*arg,fail=True)
    if old:output(old,"query",*ref,GROUP,"1,0",PIN,pin,fail=True)
    print(TAG,"invalid",len(opts),flush=True)


def ext(exe,old,large,measure=None):
    data,_=make(1024,"parent-node-history" if large else "small")
    with job(old or exe,data,*OPTIONS,*([HISTORY] if large else [])) as ref:
        def select(d):
            if not large:return list(reversed(range(len(d["entries"]))))
            # Use different pages and preserve several journal observations.
            journal=[i for i,e in enumerate(d["entries"]) if e.get("release")]
            assert len(journal)==3
            ordinary=[i for i in range(len(d["entries"])) if i not in journal]
            return journal[::-1]+ordinary[::12][:61]
        pin,n=compare(exe,ref,old,select,("history" if large else "small",),measure,
                      large and os.getenv("DRE_DIRECTORY_BATCH_IO")=="1" and not measure)
        if large and not measure:invalid(exe,ref,old,pin,n)


def xfs(exe,old):
    s=Sparse("sparse")
    for live in (True,False):
        with job(old or exe,s.raw,*EXTRA,*(["--include-live"] if live else [])) as ref:
            def select(d):
                weak=[i for i,e in enumerate(d["entries"]) if e["target"]=="untracked"]
                known=[i for i,e in enumerate(d["entries"]) if e["target"]=="deleted"]
                return known[:4]+weak[:2]+weak[-2:]
            compare(exe,ref,old,select,("xfs",int(live)))


def layout(exe):
    disk,_=gpt_ext4_disk()
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        j=Job(exe,None,root,striped(root,disk,4096,2),[*OPTIONS,"--partition",1])
        p=j.plan()
        ref=("--work",j.work,"--job",p["id"])
        j.call("run",p)
        mark=snapshot(j.work)
        trace,seal,_,_=read(exe,ref)
        args=("query",*ref,GROUP,"1,0",PIN)
        rows=expand(json.loads(output(exe,*args,seal)))
        assert rows==[trace(1)[0],trace(0)[0]] and snapshot(j.work)==mark
        assert all(item["partition"]==1 for item in rows)
        j.call("resume",p)
        output(exe,*args,seal,fail=True)
        assert not list(j.out.iterdir())
        print(TAG,"striped",len(rows),1,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    if sys.argv[2:]==["--tokens"]:
        import tiktoken
        import tiktoken.load
        tiktoken.load.read_file=offline
        assert tiktoken.__version__=="0.12.0"
        enc=tiktoken.get_encoding("o200k_base")
        for trial in range(1,4):
            ext(exe,None,True,(lambda b:len(enc.encode_ordinary(b.decode())),trial))
    else:
        old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
        ext(exe,old,False)
        complete_copy(lambda:ext(exe,old,True))
        layout(exe)
        xfs(exe,old)

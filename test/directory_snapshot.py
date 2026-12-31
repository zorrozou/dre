"""RU04i. Preserve one diagnostic checkpoint across offline queries."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from directory import make
from directory_hints import HISTORY, OPTIONS, TREE, job, output, state
from restart import Job, encoded, snapshot
from storage import MIB, gpt_ext4_disk, striped
from xfs_v4_sparse import Sparse
from xfs_v4_untracked import EXTRA
from xfs_v4_catalog import ASK
from xfsdevices import require_lab

TAG="RU04i"
INIT="--with-snapshot"
PIN="--snapshot"


def compare(exe,ref,old=None,extra=()):
    base=("query",*ref,TREE)
    initial=cli(exe,*base,INIT,"--summary")
    seal=initial.pop("snapshot")
    assert len(seal)==64 and initial==cli(exe,*base,"--summary")
    assert initial["job_id"]==ref[3]
    offset=count=0
    while True:
        args=(*extra,"--offset",offset,"--limit",64)
        original=output(exe,*base,*args)
        if old:
            assert original==output(old,*base,*args)
        page=cli(exe,*base,PIN,seal,*args)
        assert page.pop("snapshot")==seal and page==json.loads(original)
        count+=1
        offset+=len(page.get("entries",[]))
        if not page.get("next"):
            assert offset==page["rows"]
            break
        assert offset==page["next"] and page.get("entries")
    return seal,count,offset


def invalid(exe,ref,seal):
    opts=((PIN,seal,PIN,seal),(PIN,"0"*64,PIN,seal),(PIN,""),(PIN,"a"),(PIN,"0"*64),(INIT,PIN,seal),(INIT,"--summary","--offset",0),
          (INIT,"--limit",0),(INIT,"--limit",257),(INIT,"--offset",-1),(INIT+"=false",),
          (INIT,"--allocation-brief=false"),(INIT,"--jsonl"),(INIT,"--tree"),(INIT,"--driver","ext4"),
          (INIT,"--compare",ref[-1]),(INIT,"--receipt-sha256","1"*64))
    for args in opts:
        output(exe,"query",*ref,TREE,*args,fail=True)
    output(exe,"query",*ref,INIT,fail=True)
    return len(opts)+1


def corrupt(exe,ref):
    path=ref[1]/("job-"+ref[3])/"state.json"
    raw=path.read_bytes()
    keys=("driver","job","written","count","phase","plan","status","digest","position",
          "page","kind","evidence","ref","name","geometry","bounds","unscanned","stopped","delivery","list","raw","trim")
    try:
        for key in keys:
            env=json.loads(raw)
            body=env["body"]
            report=body["report"]
            a=report["directories"]
            s=report["summary"]
            e=a["entries"][0]
            assert digest(encoded(a))==body["source_digest"]
            if key=="driver":a["driver"]["version"]="999999"
            if key=="job":s["job_id"]="e"*64
            if key=="written":s["written"]=1
            if key=="count":s["candidates"]=1
            if key=="phase":body["phase"]="scan"
            if key=="plan":body["plan"]["request"]["include_live"]=False
            if key=="status":s["status"]="unknown"
            if key=="digest":body["source_digest"]="0"*64
            if key=="unscanned":s["unscanned"]=1
            if key=="stopped":s["stop_code"]="stopped"
            if key=="delivery":s["delivered"]=1
            if key=="list":s["list_only"]=True
            if key=="raw":s["raw_written"]=1
            if key=="trim":body["trim_count"]=1
            if key=="position":body["cursor"]=1
            if key=="page":a["pages"][0]["offset"]=1<<55
            if key=="kind":a["pages"][0]["kind"]=""
            if key=="evidence":e["evidence"]="unknown"
            if key=="ref":e["page"]=len(a["pages"])
            if key=="name":e["name_hex"]="g"
            if key=="geometry":a["block_size"]=0
            if key=="bounds":e["offset"]=1<<55
            if key!="digest":body["source_digest"]=digest(encoded(a))
            env["digest"]=digest(encoded(body))
            changed=encoded(env)
            assert changed!=raw,key
            path.write_bytes(changed)
            try:
                output(exe,"query",*ref,TREE,INIT,"--summary",fail=True)
            except AssertionError as err:
                raise AssertionError(key) from err
            assert path.read_bytes()==changed
    finally:
        path.write_bytes(raw)
    return len(keys)


def direct(exe,prior):
    for size,large in ((1024,False),(2048,False),(4096,False),(1024,True)):
        data,_=make(size,"parent-node-history" if large else "small")
        with job(prior or exe,data,*OPTIONS,*([HISTORY] if large else [])) as ref:
            saved=state(ref)
            seal,n,rows=compare(exe,ref,prior)
            assert rows==(714 if large else 14)
            if large:
                assert compare(exe,ref,prior,("--hint-folder-contains","oved-1","--hint-name-contains","ember.d"))==(seal,1,1)
            assert state(ref)==saved
            print(TAG,"ext4",size,n,rows,flush=True)
            if size==1024 and not large:
                if prior:output(prior,"query",*ref,TREE,INIT,fail=True)
                print(TAG,"negative",invalid(exe,ref,seal),corrupt(exe,ref),flush=True)
                assert compare(exe,ref)==(seal,n,rows)
    for opts in (("--driver","ext4","--inspect-allocation","0:8192"),("--driver","ext4","--include-live")):
        with job(exe,data,*opts) as ref:
            output(exe,"query",*ref,TREE,INIT,fail=True)
    for opts in (OPTIONS,EXTRA):
        with job(exe,bytes(32768),*opts) as ref:
            assert compare(exe,ref)[1:]==(1,0)
    print(TAG,"other",2,"no-match",2,flush=True)


def xfs(exe,prior):
    s=Sparse("sparse")
    with job(prior or exe,s.raw,*ASK,"--include-live") as ref:
        old=compare(exe,ref,prior)
        assert compare(exe,ref,prior,("--hint-state","untracked"))==(old[0],1,0)
        print(TAG,"owners",*old[1:],flush=True)
    for live in (True,False):
        with job(prior or exe,s.raw,*EXTRA,*(["--include-live"] if live else [])) as ref:
            saved=state(ref)
            seal,n,rows=compare(exe,ref,prior)
            assert compare(exe,ref,prior,("--hint-state","untracked"))==(seal,4,217)
            assert saved==state(ref)
            print(TAG,"xfs",int(live),n,rows,flush=True)


def layout(exe,worker):
    disk,body=gpt_ext4_disk()
    for cut in (None,"created","done"):
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            args=[*OPTIONS,"--partition",1]
            if cut=="done":args+=["--member-sha256","data="+digest(disk[MIB:33*MIB])]
            j=Job(exe,worker,root,striped(root,disk,4096,2),args)
            p=j.plan()
            ref=("--work",j.work,"--job",p["id"])
            if cut and worker:
                j.stop(p,cut)
                if cut=="created":
                    output(exe,"query",*ref,TREE,INIT,fail=True)
                    j.call("resume",p)
            else:j.call("run",p)
            mark=snapshot(j.work)
            first=compare(exe,ref)
            assert mark==snapshot(j.work)
            j.call("resume",p)
            output(exe,"query",*ref,TREE,PIN,first[0],fail=True)
            second=compare(exe,ref)
            assert first[0]!=second[0] and first[1:]==second[1:] and first[2]>0
            assert not list(j.out.iterdir())
    print(TAG,"partition",3,len(body),"expired",3,"restart",int(bool(worker))*2,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    prior=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    direct(exe,prior)
    layout(exe,os.getenv("DRE_RESTART_TEST"))
    xfs(exe,prior)

"""XF03j. Compare successive batches to a fresh open of the same attribute fork."""
from collections import Counter
import json
import os
from pathlib import Path
import re
import struct
import sys
from tempfile import TemporaryDirectory

from restart import Job, snapshot
from trace_reads import CALL, audit, complete_copy, records, trace, trace_command
from xfsattrs import JOBS, sources
from xfsattrtree import expected, layout as tree_layout, verify as tree_verify
from xfsattrbmap import entries, layout as map_layout, verify as map_verify
from xfsdatareleased import xfs_info
from xfsdevices import create, require_lab, spec
from xfsrefcount import headers, read_at


def expected_reads(image,unit,num):
    rows = xfs_info(image,"inode "+str(num),"bmap -a")
    own = Counter({(num*512,512):1})
    for block,n in re.findall(r"attr offset \d+ startblock (\d+) \(0/\d+\) count (\d+) flag 0",rows):
        for i in range(int(n)):
            own[((int(block)+i)*unit,unit)] += 1
    slot = read_at(image,num*512,512)
    if slot[83]==3:
        start = 176+8*slot[82]
        depth,numrec = struct.unpack_from(">HH",slot,start)
        assert depth==1
        pointers = start+4+(512-start-4)//16*8
        for i in range(numrec):
            page, = struct.unpack_from(">Q",slot,pointers+8*i)
            own[(page*unit,unit)] += 1
    assert len(own)>2 and set(own.values())=={1}
    return own


def measured(j,plan,image):
    r = trace(j.exe,j.root,j.root/(plan["id"]+".json"),plan["id"],[image])
    r.check_returncode()
    report = j.report(plan)
    assert json.loads(r.stdout)==report["summary"]
    lines = list(records(j.root))
    used,calls = audit(lines,[(0,image.stat().st_size)],report["summary"]["read_bytes"],0)
    observed = Counter()
    for line in lines:
        n,pos,got = map(int,CALL.fullmatch(line).groups())
        assert n==got
        observed[(pos,n)] += 1
    assert calls==sum(observed.values())
    return report,observed,used


def run(exe,prior,root,mode):
    create(root,mode)
    image = root/"image"
    doc = spec(root,None)
    unit = headers(image)[0]
    bmap = mode=="xbma1k"
    original = entries(92) if bmap else expected(mode)
    truth,ids = sources(root,entries=original)
    spans = {}
    if bmap:
        for name in ("values","sibling"):
            _,part = map_layout(image,unit,ids[name],original[name])
            spans.update(part)
    else:
        _,_,_,spans = tree_layout(image,ids["values"],unit,original["values"])

    def check(j,p,r):
        f = j.files(p,r)
        if bmap:
            map_verify(r,f,truth,ids,spans)
        else:
            tree_verify(r,f,truth,ids["values"],spans)

    branches = ("values","sibling") if bmap else ("values",)
    claims = {name:expected_reads(image,unit,ids[name]) for name in branches}
    missed = {"xnode":0,"xnodedeep1k":2,"xbma1k":1}[mode]
    difference = Counter()
    for _ in range(missed):
        difference.update(claims[branches[-1]])
    job = Job(exe,None,root/"listing",doc,JOBS)
    p = job.plan("--list-only","--save-index")
    after,reads,used = measured(job,p,image)
    assert not list(job.out.iterdir()) and len(after["candidates"])==len(truth)
    for claim in claims.values():
        assert all(reads[key]>=1 for key in claim)
        assert all(reads[key]==1 for key in claim if key[1]==unit)
    if prior:
        old = Job(prior,None,root/"prior",doc,JOBS)
        before,prev,amount = measured(old,old.plan("--list-only","--save-index"),image)
        assert before["filesystems"]==after["filesystems"]
        assert before["candidates"]==after["candidates"]
        assert reads+difference==prev,(mode, (prev-reads-difference).most_common(3),(reads+difference-prev).most_common(3))
        assert amount-used==sum(length*n for (_,length),n in difference.items())
        print("XF03j previous",mode,amount,used,sum(prev.values()),sum(reads.values()),flush=True)
    def quota(binary,label,budget,fails):
        j = Job(binary,None,root/label,doc,JOBS)
        plan = j.plan("--list-only","--save-index","--max-read",budget)
        j.call("run",plan,fail=fails)
        r = j.report(plan)
        assert not list(j.out.iterdir()) and not r.get("receipts")
        assert r["summary"]["read_bytes"]<=budget
        if fails:
            assert r["summary"]["status"]=="budget_exhausted" and not r["summary"].get("index_id")
        else:
            assert r["candidates"]==after["candidates"] and r["summary"]["index_id"]
    quota(exe,"exact",used,False)
    quota(exe,"short",used-1,True)
    if prior:
        quota(prior,"before",used,missed>0)
    if missed and (worker:=os.getenv("DRE_RESTART_TEST")):
        control = Job(exe,None,root/"delivery",doc,JOBS)
        planned = control.plan("--save-index")
        control.call("run",planned)
        full = control.report(planned)
        check(control,planned,full)
        assert full["summary"]["index_id"]
        assert [(x["id"],x["file"]) for x in full["candidates"]]==[(x["id"],x["file"]) for x in after["candidates"]]
        again = Job(exe,worker,root/"stopped",doc,JOBS)
        # Only a real delivery checkpoints the filesystem cursor.
        plan = again.plan("--save-index")
        interrupted = again.stop(plan,"filesystem-batch")
        assert len(interrupted["candidates"])==128
        def resume():
            with TemporaryDirectory(dir=root) as tmp:
                work = Path(tmp)
                result = trace_command(work,[image],[exe,"resume","--plan",again.root/(plan["id"]+".json"),"--approve",plan["id"]])
                result.check_returncode()
                resumed = again.report(plan)
                assert resumed["candidates"]==full["candidates"] and resumed["summary"]["index_id"]
                lines = list(records(work))
                audit(lines,[(0,image.stat().st_size)],None,0)
                calls = Counter()
                for line in lines:
                    n,pos,got = map(int,CALL.fullmatch(line).groups())
                    calls[(pos,n)] += 1
                claim = claims[branches[-1]]
                assert all(calls[k]>=1 for k in claim)
                assert all(calls[k]==1 for k in claim if k[1]==unit)
                return len(claim)
        fresh = resume()
        check(again,plan,again.report(plan))
        saved = snapshot(again.output(plan))
        again.call("resume",plan)
        assert again.report(plan)["candidates"]==full["candidates"] and snapshot(again.output(plan))==saved
        print("XF03j reopened",mode,128,fresh,flush=True)
    key = after["summary"]["index_id"]
    selected = job.plan("--from-index",key)
    job.call("run",selected)
    r = job.report(selected)
    assert r["summary"]["reused_index"]==key
    check(job,selected,r)
    print("XF03j selected",mode,len(truth),sum(map(len,truth.values())),after["filesystems"][0]["batches"],
          sum(difference.values()),sum(n*length for (_,length),n in difference.items()),flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    def once():
        with TemporaryDirectory() as tmp:
            run(exe,prior,Path(tmp),mode)
    for mode in ("xnode","xnodedeep1k","xbma1k"):
        complete_copy(once)

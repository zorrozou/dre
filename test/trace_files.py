"""Trace the input file descriptors of every FS05 driver on the Linux lab."""
from collections import Counter
from pathlib import Path
import json
import os
import re
import shutil
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from restart import Job
from trace_reads import DETACHED,IncompleteTrace,audit,complete_copy,records,thread_records,trace


# This exact line occurred twice in separate full lab runs. It carries
# no verifiable request or result. Never count an observation containing
# it as a pass, or infer which call (if any) produced it.
UNRESOLVED = "???()"+" "*35+"= ?"


def checked_reads(root, limits, expected):
    # Preserve thread boundaries. Only one final unresolved line in
    # one thread is eligible for a fresh run, after all ordinary checks.
    # A malformed, out-of-bounds, short or unaccounted read is fatal.
    paths = list(limits)
    unresolved = False

    def lines():
        nonlocal unresolved
        for thread in thread_records(root):
            if thread and thread[-1] == UNRESOLVED:
                assert not unresolved
                unresolved = True
                yield from thread[:-1]
            else:
                yield from thread

    by, detached = separate(lines(), paths)
    counts = [audit(by[path], limits[path], None, 1) for path in paths]
    total, calls = map(sum, zip(*counts, strict=True))
    assert total == expected, (total, expected)
    if unresolved:
        assert not detached
        raise IncompleteTrace("unresolved final record", len(paths), total, calls)
    if detached:
        raise IncompleteTrace
    return total, calls


def separate(lines,paths):
    by={path:[] for path in paths}
    detached=False
    for line in lines:
        if line==DETACHED:
            detached=True
            continue
        if len(paths)==1:
            by[paths[0]].append(line)
        else:
            call=re.fullmatch(r"(pread64\(\d+)<([^>]+)>(, .*)",line)
            assert call,line[:156]
            name=Path(call[2])
            assert name in by
            by[name].append(call[1]+call[3])
    return by,detached


def containers(root,spec,holes):
    members=[]
    limits={}
    for index,item in enumerate(spec["members"]):
        src=Path(item["path"])
        prefix=513+index
        size=src.stat().st_size
        path=root/("input"+str(index))
        with path.open("xb") as out,src.open("rb") as f:
            out.write(b"P"*prefix)
            shutil.copyfileobj(f,out,1<<20)
            out.write(b"T"*513)
        path.chmod(0o400)
        m=dict(item,path=str(path),read=dict(offset=prefix,length=size))
        gaps=holes.get(m["id"],[])
        if gaps:
            m["gaps"]=[dict(offset=prefix+pos,length=n) for pos,n in gaps]
        members.append(m)
        cursor=prefix
        spans=[]
        for pos,n in sorted(gaps):
            assert cursor<=prefix+pos<prefix+pos+n<=prefix+size
            if cursor<prefix+pos:
                spans.append((cursor,prefix+pos))
            cursor=prefix+pos+n
        if cursor<prefix+size:
            spans.append((cursor,prefix+size))
        limits[path]=spans
    return dict(spec,members=members),limits


def verify_parts(report,parts,sample):
    from fsquality import target
    key,original,_,expected=sample
    x=target(report,key)
    assert x["grade"]=="partial" and x["region"]["length"]==len(original)
    spans=[]
    holes=[]
    cursor=0
    for piece in x["content"]:
        a,n=piece["offset"],piece["length"]
        assert cursor==a and n>0
        cursor+=n
        if piece["state"] in ("missing","unreadable"):
            holes.append((a,n))
        else:
            assert piece["state"] in ("known_zero","data","decoded","rebuilt")
            spans.append((a,n,original[a:cursor]))
    assert cursor==len(original) and holes==expected
    delivered=[(rec["logical"]["offset"],rec["logical"]["length"],body)
               for rec,body in zip(report.get("receipts") or [],parts,strict=True)
               if rec["candidate_id"]==x["id"]]
    assert delivered==spans
    return len(spans),sum(n for _,n,_ in spans)


def run(exe,root,spec,driver,holes,ref,mode,sample):
    from fsquality import CASES,selection
    with TemporaryDirectory(dir=root) as tmp:
        here=Path(tmp)
        wrapped,limits=containers(here,spec,holes)
        args=["--driver",driver,"--include-live"]
        if holes:args.append("--allow-partial")
        if mode=="metadata":args.extend(selection(CASES[driver][:2]))
        job=Job(exe,None,here/"job",wrapped,args)
        p=job.plan()
        plan=job.root/(p["id"]+".json")
        paths=list(limits)
        result=trace(exe,here,plan,p["id"],paths)
        if mode=="metadata" and driver=="overlay":
            by,detached=separate(records(here),paths)
            assert result.returncode==1 and b"incomplete overlay layer manifest" in result.stderr
            assert not list(job.out.iterdir())
            counts=[audit(by[path],limits[path],None,1) for path in paths]
            if detached:raise IncompleteTrace
            print("PF01i manifest",len(paths),sum(b for b,_ in counts),sum(c for _,c in counts),flush=True)
            return
        result.check_returncode()
        report=job.report(p)
        assert json.loads(result.stdout)==report["summary"]
        parts=job.files(p,report)
        piece_count=piece_size=0
        if mode=="metadata":
            assert not parts and report["filesystems"][0]["status"] in ("not_matched","partial","unsupported")
        elif mode=="body":
            piece_count,piece_size=verify_parts(report,parts,sample)
        else:
            assert Counter(digest(x) for x in parts)==Counter(x["sha256"] for x in ref["receipts"])
        total,calls=checked_reads(here,limits,report["summary"]["read_bytes"])
        print("PF01i files",driver,mode,len(paths),sum(map(len,holes.values())),
              total,calls,len(parts),sum(map(len,parts)),piece_count,piece_size,flush=True)


def check(exe,root,driver,spec,report,sample):
    from fsquality import CASES
    holes=sample[2]
    metadata={m["id"]:CASES[driver][2] for m in spec["members"] if m["id"]=="data" or driver=="btrfs"}
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    assert os.getenv("DRE_PRIVATE_MOUNT")=="1" and holes and metadata
    for mode,mask in (("complete",{}),("body",holes),("metadata",metadata)):
        complete_copy(lambda:run(exe,root,spec,driver,mask,report,mode,sample))


if __name__=="__main__":
    from driverfixtures import fixtures
    from fsquality import sources,body_sample
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("DRE_PRIVATE_MOUNT")=="1"
    exe=Path(sys.argv[1]).resolve()
    with TemporaryDirectory() as td:
        root=Path(td)
        truth=fixtures(root)
        for driver in sorted(truth):
            print("PF01i start",driver,flush=True)
            spec=sources(root/driver)
            job=Job(exe,None,root/("job-"+driver),spec,["--driver",driver,"--include-live"])
            p=job.plan()
            job.call("run",p)
            report=job.report(p)
            sample=body_sample(spec,driver,report,truth[driver])
            check(exe,root,driver,spec,report,sample)

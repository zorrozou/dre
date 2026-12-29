"""PF01i. Independent source syscall audit for isolated Linux lab images."""
from collections import Counter
from contextlib import redirect_stdout
from io import StringIO
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli

CALL=re.compile(r'pread64\(\d+, ""(?:\.\.\.)?, (\d+), (\d+)\)\s+= (\d+)')
DETACHED="???( <detached ...>"


class IncompleteTrace(Exception):
    """Reject this whole observation. Never drop a line from a passing trace."""


def complete_copy(make):
    # Some tracer versions report a detached thread on process exit.
    # Never resume an observed job. Limit retries to one new fixture.
    for attempt in (1,2):
        try:
            with redirect_stdout(StringIO()) as buf:
                result=make()
            print(buf.getvalue(),end="",flush=True)
            return result
        except IncompleteTrace as exc:
            print("PF01i discarded incomplete trace",attempt,*exc.args,flush=True)
            if attempt==2:
                raise


def audit(lines,windows,expected,copies):
    assert windows and (expected is None or expected>0) and copies>=0
    prev=-1
    for a,b in windows:
        assert prev<a<b and a>=0
        prev=b
    total=0
    count=0
    detached=False
    changes=Counter()
    for line in lines:
        if line==DETACHED:
            detached=True
            continue
        m=CALL.fullmatch(line)
        assert m,line[:152]
        size,at,got=map(int,m.groups())
        assert size==got>0 and any(a<=at<at+size<=b for a,b in windows),(size,at,got)
        total+=got
        count+=1
        changes[at]+=1
        changes[at+size]-=1
    assert (expected is None or total==expected) and count,(total,expected,count)
    for a,b in windows:
        prev=a
        depth=0
        for pos in sorted(k for k in changes if a<=k<=b):
            assert pos==prev or depth>=copies,(prev,pos,depth,copies)
            depth+=changes[pos]
            assert depth>=0
            prev=pos
        assert depth==0 and (copies==0 or prev==b),(prev,depth,b)
    if detached:
        raise IncompleteTrace
    return total,count


def trace(exe,root,plan,approval,inputs):
    return trace_command(root,inputs,[exe,"run","--plan",plan,"--approve",approval])


def trace_command(root,inputs,command):
    # Separate trace for each thread avoids interleaved records from workers.
    # Only paths created by this test in its private fixture are passed.
    paths=[]
    for src in inputs:
        assert src.is_absolute() and src.is_file() and not src.is_symlink()
        paths.extend(["-P",src])
    return subprocess.run(["strace","-ff","-qq","-s","0",*(["-y"] if len(inputs)>1 else []),
            *paths,"-e","trace=read,readv,pread64,preadv,preadv2,sendfile,splice,copy_file_range,mmap",
            "-e","signal=none","-o",root/"reads",
            *command],timeout=100,capture_output=True)


def thread_records(root):
    files=list(root.glob("reads.*"))
    assert files
    for file in files:
        assert file.suffix[1:].isdigit() and file.is_file()
        buf=file.read_text()
        assert not buf or buf.endswith("\n")
        yield buf.splitlines()


def records(root):
    for thread in thread_records(root):
        yield from thread


def capture(j,p,windows,copies,*,budget=None):
    assert os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    assert j.src.is_file() and not j.src.is_symlink()
    with TemporaryDirectory(dir=j.root) as td:
        root=Path(td)
        plan=root/"observed.json"
        plan.write_text(json.dumps(p))
        result=trace(j.exe,root,plan,p["id"],[j.src])
        if budget is None:
            result.check_returncode()
            info=cli(j.exe,"query",*j.ref(p))
            assert json.loads(result.stdout)==info["summary"]
            used=info["summary"]["read_bytes"]
        else:
            assert result.returncode!=0
            info=cli(j.exe,"diagnose",*j.ref(p))
            assert info["stop_code"]=="read_bytes" and info["read_bytes"]==budget
            used=budget
        total,count=audit(records(root),windows,used,copies)
        return info,total,count

def modes(exe,hole):
    from preview import Pair
    from restart import compare,snapshot
    from large_image import M,T,payload,mark
    start=16*T+513
    n=8*M+31
    gap=start+3*M-19
    lost=M+37 if hole else 0
    windows=[(start,gap),(gap+lost,start+n)] if hole else [(start,start+n)]
    flags=["--driver","gzip","--read",f"{start}:{n}"]
    if hole:
        flags+=["--gap",f"{gap}:{lost}"]
    with TemporaryDirectory() as td:
        root=Path(td)
        j=Pair(exe,root,b"x")
        j.src.chmod(0o600)
        first,last=payload(6),payload(7)
        body=[first,last]
        with j.src.open("wb") as f:
            for pos,b in ((start-len(first),first),(start,first),(start+n-len(last),last),(start+n,last)):
                f.seek(pos)
                f.write(b)
            if hole:
                f.seek(gap+23)
                f.write(first)
        j.src.chmod(0o400)
        before=mark(j.src)
        ref=None
        key=None
        counts={}
        for label,extra,copies in (("standard",[],2),("together",["--scan-with-hash"],1),
                                   ("parallel",["--scan-with-hash","--scan-workers",3],1),
                                   ("reused",[],1)):
            if label=="reused":
                extra=["--from-index",key]
            else:
                extra=[*extra,"--save-index"]
            plan=j.plan(*flags,*extra)
            r,total,calls=capture(j,plan,windows,copies)
            counts[label]=total
            if ref is None:
                ref=r
            else:
                compare(ref,r)
            if label=="together":
                key=r["summary"]["index_id"]
            out=j.target/("job-"+plan["id"])
            assert [(out/b["file"]).read_bytes() for b in r["receipts"]]==body
            assert [v["content"][0]["physical"] for v in r["candidates"]]==[start,start+n-len(last)]
            print("PF01i mode",int(hole),label,total,calls,r["summary"]["written"],flush=True)
        assert counts["standard"]-counts["together"]>=n-lost
        assert counts["parallel"]==counts["together"]
        saved=snapshot(j.target)
        for both in (False,True):
            budget=n-lost+1
            extra=["--scan-with-hash"] if both else []
            p=j.plan(*flags,*extra,"--max-read",budget)
            d,total,calls=capture(j,p,windows,0,budget=budget)
            assert not d["output_files"] and not d["finished"] and snapshot(j.target)==saved
            print("PF01i stop",int(hole),int(both),total,calls,flush=True)
        assert before==mark(j.src)


def controls():
    def line(at,n,count=None):
        return f'pread64(6, ""..., {n}, {at}) = {n if count is None else count}'
    intervals=[(13,18),(20,23)]
    a,b,c=line(13,5),line(20,3),line(13,2)
    assert audit([b,a,c],intervals,10,1)==(10,3)
    assert audit([b,a,b,c,line(15,3)],intervals,16,2)==(16,5)
    def rejected(lines,expected=8,copies=1):
        try:
            audit(lines,intervals,expected,copies)
        except AssertionError:
            return
        raise AssertionError("accepted incomplete measurement")
    invalid=[
        ([line(12,5),b],8,1),([a,line(21,3)],8,1),([line(17,2),a,b],10,1),
        ([a,line(19,1),b],9,1),([a,line(18,3)],8,1),([line(13,5,4),b],7,1),
        ([a,b,line(15,0)],8,1),([c,c,c,c],8,1),([a,b],8,2),([a,b],9,1),
        ([a,b,"read(6, data, 2) = 2"],10,1),([a,b,"mmap(...) = 0"],8,1),
        ([a,b,"unknown"],8,1),([a,b,a+"junk"],13,1),([],8,0),
        ([a,b,DETACHED,line(11,1)],9,1),([a,DETACHED],8,1),
    ]
    for records_,expected,copies in invalid:
        rejected(records_,expected,copies)
    tries=0
    def detach():
        nonlocal tries
        tries+=1
        return audit([a,b,DETACHED],intervals,8,1)
    with redirect_stdout(StringIO()):
        assert complete_copy(lambda:detach() if tries==0 else "fresh")=="fresh" and tries==1
        try:
            complete_copy(detach)
        except IncompleteTrace:
            assert tries==3
        else:
            raise AssertionError("retry limit missing")
    print("PF01i controls",len(invalid),tries,flush=True)


if __name__=="__main__":
    assert __debug__ and sys.platform=="linux" and os.getuid()!=0
    controls()
    for hole in (False,True):
        complete_copy(lambda:modes(Path(sys.argv[1]).resolve(),hole))

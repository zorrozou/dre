"""IO01e. Count durable scan batches against independent xfs_db coverage."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from restart import Job, compare, snapshot
from xfs_v4_free_scan import FAST, document, verify
from xfs_v4_ranges import free_extents, make_input
from xfsdevices import require_lab

TAG="IO01e"
UNIT=4<<20


def trace(j,p):
    env=dict(os.environ,DRE_VIEW_CHILD="1",DRE_VIEW_PLAN=json.dumps(p),DRE_VIEW_APPROVE=p["id"])
    done=subprocess.run([j.worker,"-test.run=^TestFreeBatchTrace$","-test.v"],env=env,
                        capture_output=True,text=True,timeout=90)
    assert done.returncode==0,(done.stdout[-420:],done.stderr[-420:])
    value,=[int(l.split()[-1]) for l in done.stdout.splitlines() if l.startswith("DRE scan checkpoints ")]
    return value


def boundaries(length,free):
    # Independent model. Keep every nonempty window. Merge adjacent
    # excluded windows, including any excluded suffix.
    old=list(range(UNIT,length,UNIT))+[length]
    new=[]
    cuts=[]
    last_empty=False
    begin=0
    for end in old:
        empty=not any(pos<end and pos+n>begin for pos,n in free)
        if empty and last_empty:
            new[-1]=end
            if not cuts or cuts[-1]!=len(new):
                cuts.append(len(new))
        else:
            new.append(end)
        begin=end
        last_empty=empty
    return old,new,cuts


def interrupt(j,p,event,expected,free):
    old=os.environ.get("DRE_VIEW_AT")
    try:
        os.environ["DRE_VIEW_AT"]=str(event)
        report=j.stop(p,"batch")
    finally:
        if old is None:
            os.environ.pop("DRE_VIEW_AT",None)
        else:
            os.environ["DRE_VIEW_AT"]=old
    s=report["summary"]
    eligible=sum(max(0,min(expected-pos,n)) for pos,n in free)
    assert s["scanned"]==expected and s["free_scan"]["eligible_bytes"]==eligible
    assert s["free_scan"]["skipped_bytes"]==expected-eligible
    assert not report.get("receipts") and not snapshot(j.out)


def check(exe,worker,prior,before,root):
    path,hits,original=make_input(root)
    raw=path.read_bytes()
    free=free_extents(raw,path)
    old,new,cuts=boundaries(len(raw),free)
    assert cuts and len(new)<len(old) and len(old)==97
    used=next(k for k,(_,state) in hits.items() if state=="used")+200
    empty=next(k for k,(_,state) in hits.items() if state=="free")+205
    for idx,(spec,args) in enumerate([(document(path),FAST),
                                      (document(path,(used,3),(empty,9)),FAST+("--scan-workers",3,"--window",8192))]):
        prior_report=None
        for label,program,child,schedule in [("prior",prior,before,old),("current",exe,worker,new)]:
            if not program:
                continue
            j=Job(program,child,root/(label+str(idx)),spec,args)
            p=j.plan()
            count=trace(j,p)
            assert count==len(schedule),(label,count,len(schedule))
            s=verify(j,p,hits,partial=bool(idx))
            r=j.report(p)
            if prior_report:
                compare(r,prior_report)
                def without_id(summary):
                    return {k:v for k,v in summary.items() if k!="job_id"}
                assert without_id(s)==without_id(prior_report["summary"])
            prior_report=r
        assert s["free_scan"]["free_bytes"]==sum(n for _,n in free)
        print(TAG,"disk",idx,len(old),len(new),len(cuts),s["written"])
        if idx==0:
            ref=r
    assert digest(raw)==original
    events=sorted({k for i in cuts for k in (i-1,i,i+1) if 1<=k<=len(new)})
    for event in events:
        j=Job(exe,worker,root/("cut"+str(event)),document(path),FAST)
        p=j.plan()
        interrupt(j,p,event,new[event-1],free)
        for _ in range(2):
            j.call("resume",p)
            compare(j.report(p),ref)
            verify(j,p,hits)
    print(TAG,"resume",len(events),len(events)*2)
    if prior:
        # Use an old executable to stop at a position no longer emitted.
        # Then open that exact approved state with the new binary.
        at=next(end for end in old if end not in new)
        j=Job(prior,before,root/"previous",document(path),FAST)
        p=j.plan()
        interrupt(j,p,old.index(at)+1,at,free)
        j.exe=exe
        j.call("resume",p)
        compare(j.report(p),ref)
        verify(j,p,hits)
        print("V4 merged checkpoint old interior",at)
    assert digest(path.read_bytes())==original


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as td:
        check(Path(sys.argv[1]).resolve(strict=True),Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),
              Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None,
              Path(sys.argv[3]).resolve(strict=True) if len(sys.argv)>3 else None,Path(td))

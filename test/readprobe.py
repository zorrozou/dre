"""PF01d. Check source accounting and recovery under fixed read allowances."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from preview import BODY,Pair,GZIP,cli


def check(exe,n,preview):
    raw=(BODY+bytes(17))*n
    with TemporaryDirectory() as d:
        j=Pair(exe,Path(d),raw)
        opts=GZIP+(("--report-only",) if preview else ())
        plan=j.plan(*opts)
        report=j.run(plan)
        used=report["summary"]["read_bytes"]
        assert len(report["candidates"])==n and 0<used<6*len(raw)
        for spare in (0,1,-1):
            p=j.plan(*opts,"--max-read",used+spare)
            if spare<0:
                j.run(p,fail=True)
                diag=cli(exe,"diagnose",*j.ref(p))
                assert not diag["finished"] and diag["stop_code"]=="read_bytes",diag
                assert diag["read_bytes"]==used-1
                assert diag["output_files"]==(0 if preview else n-1),diag
                continue
            new=j.run(p)
            assert new["summary"]["read_bytes"]==used
            assert new["candidates"]==report["candidates"]
            if preview:
                assert new["summary"]["preview"]==report["summary"]["preview"]
                assert not j.target.exists()
            else:
                assert new["receipts"]==report["receipts"] and len(new["receipts"])==n
                out=j.target/("job-"+p["id"])
                assert len(list(out.iterdir()))==n and all(f.read_bytes()==BODY for f in out.iterdir())
        assert j.src.read_bytes()==raw
        print("PF01d charge",n,len(raw),used,"exact, spare and short",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use the test lab")
    exe=Path(sys.argv[1]).resolve()
    check(exe,127,False)
    check(exe,2048,True)

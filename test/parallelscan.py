"""Parallel and serial results on the same synthetic, read-only source."""
from collections import Counter
import gzip
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from customrules import FRAME, MASK, definition
from preview import GZIP, LUCENE, PREVIEW, Pair, cli, record
from restart import Job, compare
from textsamples import layout

WORKERS="--scan-workers"
M=1<<20


def image():
    # Straddle 64 KiB, 1 MiB and the 4 MiB checkpoint boundaries by
    # different amounts. An independent inventory determines the output.
    raw=bytearray(5*M+65536)
    expected=[]
    for i in range(1,81):
        seam=i*65536
        if i%4==0:
            b=gzip.compress(f"member {i}".encode()*13,mtime=0)
            off=seam-1
        elif i%4==1:
            b=record()
            off=seam-2
        elif i%4==2:
            b=FRAME
            off=seam-5
        else:
            b=record()
            off=seam-len(b)+14
        raw[off:off+len(b)]=b
        expected.append(b)
    text,entries=layout(4096,"first")
    raw+=text
    expected.extend(row[1] for row in entries.values())
    return raw,expected


def controls(exe):
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),bytes(M))
        p=j.plan(*GZIP)
        for n in [0,1]:
            assert j.plan(*GZIP,WORKERS,n)==p
        q=j.plan(*GZIP,WORKERS,16)
        assert q["id"]!=p["id"] and q["request"]["scan_workers"]==16
        assert q["algorithm"].endswith("+parallel-search/1")
        j.run(q,grant=p["id"],fail=True)
        q["request"]["scan_workers"]=4
        j.run(q,fail=True)
        for n in [-1,17,2**63]:
            j.plan(*GZIP,WORKERS,n,fail=True)
        for extra in [("--driver","ext4"),("--driver","text"),("--driver","ntfs",*GZIP),("--carve-raw-fragments",*GZIP)]:
            j.plan(*extra,WORKERS,2,fail=True)
        assert not list(j.target.iterdir()) and not list(j.work.iterdir())
    print("FC09e default preserved, 7 invalid controls, worker count bound to plan",flush=True)


def mixed(exe):
    worker=os.environ.get("DRE_RESTART_TEST")
    data,expected=image()
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"input"
        src.write_bytes(data)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        rule=definition(root,MASK)
        opts=(*GZIP,*LUCENE,"--driver","text","--rule",rule,"--allow-partial",
              "--max-scan-seconds","45","--scan-from",0,"--gap",f"{M+15000}:4")
        first=None
        checks=[(0,M),(2,M),(3,M),(4,M),(8,M),(16,M),(4,333337),(3,65535)]
        if worker:
            checks.extend([(4,M)]*3)
        for i,(n,window) in enumerate(checks):
            phase={8:"batch",9:"validation-batch",10:"published"}.get(i)
            j=Job(exe,worker,root/str(i),spec,opts)
            p=j.plan(WORKERS,n,"--window",window)
            if phase:
                j.stop(p,phase)
                j.call("resume",p)
            else:
                j.call("run",p)
            r=j.report(p)
            files=j.files(p,r)
            assert Counter(files)==Counter(expected),(i,len(files),len(expected),Counter(x["driver"] for x in r["candidates"]))
            assert len(r["candidates"])==len(expected) and r["summary"]["unscanned"]==0
            if first is None:
                first=r
            compare(r,first)
            for k in ("carve_selection","scan_progress","scanned"):
                assert r["summary"][k]==first["summary"][k]
            if not phase and window==M:
                assert r["summary"]["read_bytes"]==first["summary"]["read_bytes"]
        assert src.read_bytes()==data
        print("FC09e",len(checks),"jobs",len(expected),"files",sum(map(len,expected)),
              "bytes, 6 worker counts, 3 read widths, read meter",first["summary"]["read_bytes"],flush=True)


def blocked(exe):
    data,_=image()
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),data)
        for flags in [("--gap","65535:5"),("--gap",f"{4*M-1}:1"),("--max-read",str(len(data)+524288)),("--max-candidates","3")]:
            first=None
            for n in (1,4,16):
                p=j.plan(*GZIP,*LUCENE,*flags,WORKERS,n,PREVIEW)
                fail=flags[0].startswith("--max")
                j.run(p,fail=fail)
                r=cli(exe,"query",*j.ref(p))
                s=r["summary"]
                assert (s["status"]=="budget_exhausted")==fail
                if not fail:
                    assert s["preview"]["files"]==59
                assert not r.get("receipts") and not j.target.exists()
                if first is None:
                    first=r
                compare(r,first)
                for k in ("scanned","read_bytes","preview"):
                    assert s.get(k)==first["summary"].get(k)
    print("FC09e two damaged headers and two exhausted budgets, 12 reports",flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("unprivileged remote test host with assertions only")
    exe=Path(sys.argv[1]).resolve()
    controls(exe)
    mixed(exe)
    blocked(exe)

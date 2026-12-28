"""Verify time controls without relying on load-dependent timing by default."""
from copy import deepcopy
import json
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory
import time

from preview import Pair, GZIP, PREVIEW, BODY, cli, digest


TIME="--max-scan-seconds"
TEN=(TIME,"10")


def controls(exe):
    with TemporaryDirectory() as tmp:
        raw=bytes(4096)+BODY+bytes(4096-len(BODY))+BODY
        j=Pair(exe,Path(tmp),raw)
        a=j.plan(*GZIP)
        assert a==j.plan(*GZIP,TIME,"0") and "scan_seconds" not in a["request"]["budget"]
        for n in ["-1","1.2","9223372037","9223372036854775807"]:
            j.plan(*GZIP,TIME,n,fail=True)
        j.plan(*GZIP,TIME,"9223372036")
        for flags in [("--driver","ntfs"),("--driver","xfs",*GZIP),("--carve-raw-fragments",)]:
            j.plan(*flags,*TEN,fail=True)
        p=j.plan(*GZIP,*TEN,"--scan-block","1",PREVIEW)
        assert p["id"]!=a["id"] and p["algorithm"].endswith("+scan-time/1+report-only/1")
        assert p["request"]["budget"]["scan_seconds"]==10
        other=deepcopy(p)
        other["request"]["budget"]["scan_seconds"]=9
        j.run(other,fail=True)
        j.run(p,grant=a["id"],fail=True)
        assert not list(j.work.iterdir())
        r=j.run(p)
        t=dict(seconds=10,next_offset=8192,phase="done",checked=1,headers=1,timed_out=False)
        assert r["summary"]["scan_progress"]==t,r["summary"]
        assert r["summary"]["preview"]["files"]==1
        assert cli(exe,"query",*j.ref(p),"--stats")["scan_progress"]==t
        assert j.run(p,"resume")["summary"]["scan_progress"]==t
        assert not list(j.target.iterdir())
        assert "scan_progress" not in j.run(a)["summary"]
    print("FC09d disabled baseline, 7 invalid controls, plan binding and selected window",flush=True)


def limits(exe):
    for flag in [("--max-read",str(8192+1)),("--max-candidates","1")]:
        with TemporaryDirectory() as tmp:
            raw=(BODY+bytes(4096-len(BODY)))*2
            j=Pair(exe,Path(tmp),raw)
            p=j.plan(*GZIP,*TEN,*flag)
            j.run(p,fail=True)
            s=cli(exe,"query",*j.ref(p),"--stats")
            assert s["status"]=="budget_exhausted" and not s["finished"] and not s["scan_progress"]["timed_out"],s
            assert not s["written"] and not list(j.target.iterdir())
            j.run(p,"resume",fail=True)
            assert not list(j.target.iterdir())
    print("FC09d cumulative read and candidate budgets distinguished from timer",flush=True)


def partitions(exe):
    raw=bytearray(65536)
    struct.pack_into("<B3sB3sII",raw,446,0,bytes(3),0x83,bytes(3),8,40)
    raw[510:512]=b"\x55\xaa"
    for i in [2048,4096,24576]:
        raw[i:i+len(BODY)]=BODY
    for n in [1,2]:
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),raw)
            p=j.plan(*GZIP,"--partition",str(n),*TEN)
            r=j.run(p)
            s=j.run(p,"resume")["summary"]
            if n==1:
                assert s["scan_progress"]["next_offset"]==24576 and s["scanned"]==20480 and s["delivered"]==1
            else:
                assert not r["layout"].get("selected") and not s.get("scan_progress") and not s["delivered"]
    print("FC09d selected partition and missing partition, neighbouring files excluded",flush=True)


def mismatched(exe):
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),BODY)
        p=j.plan(*GZIP,*TEN,PREVIEW)
        j.run(p)
        f=j.work/("job-"+p["id"])/"state.json"
        original=f.read_bytes()
        for patch in [None,dict(phase="scan"),dict(next_offset=1),dict(seconds=11),
                      dict(checked=0),dict(headers=3),dict(timed_out=True)]:
            body=json.loads(original)["body"]
            s=body["report"]["summary"]
            if patch is None:
                del s["scan_progress"]
            else:
                s["scan_progress"].update(patch)
            b=json.dumps(body,separators=(",",":")).encode()
            f.write_bytes(b'{"digest":"'+digest(b).encode()+b'","body":'+b+b'}')
            cli(exe,"query",*j.ref(p),"--stats",fail=True)
            j.run(p,"resume",fail=True)
        f.write_bytes(original)
        assert j.run(p,"resume")["summary"]["preview"]["files"]==1
    print("FC09d 7 inconsistent scan checkpoints rejected on query and resume",flush=True)


def real_timer(exe):
    # Optional measurement only. A particularly fast machine might finish
    # this scan within one second, so keep it out of the portable tests.
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),bytes(8<<20)+BODY)
        p=j.plan(*GZIP,TIME,"1","--window","1")
        before=time.monotonic()
        j.run(p,fail=True)
        elapsed=time.monotonic()-before
        s=cli(exe,"query",*j.ref(p),"--stats")
        assert s["status"]=="budget_exhausted" and s["scan_progress"]["timed_out"] and not list(j.target.iterdir()),s
        print("FC09d real timer",round(elapsed,3),"seconds including preflight and checkpoint",
              "cursor",s["scan_progress"]["next_offset"],"read",s["read_bytes"],flush=True)


if __name__=="__main__":
    assert os.environ.get("DRE_REMOTE_LAB")=="1"
    binary=Path(sys.argv[1]).resolve()
    controls(binary)
    limits(binary)
    partitions(binary)
    mismatched(binary)
    if os.environ.get("DRE_TIME_REAL")=="1":
        real_timer(binary)

"""Per-file logical output ceilings, independent of discovery and grading."""
import gzip
import json
import os
from pathlib import Path
from random import Random
import subprocess
import sys
from tempfile import TemporaryDirectory
import zlib

from customrules import definition, FIXED
from preview import Pair, GZIP, LUCENE, PREVIEW, cli, record, digest, output
from queryreports import lines
from restart import Job, compare

CAP="--max-file-blocks"
PART="--allow-partial"
ONE=(CAP,1,"--blocksize",512)
SAMPLE=gzip.compress(Random(901).randbytes(12288),mtime=0)


def files(j,p,r):
    folder=j.target/("job-"+p["id"])
    saved={}
    for item in r.get("receipts") or []:
        pos=item["logical"]["offset"]
        assert pos not in saved and item["verified"]
        b=(folder/item["file"]).read_bytes()
        assert item["sha256"]==digest(b) and len(b)==item["logical"]["length"]
        saved[pos]=b
    assert len(saved)==len(list(folder.rglob("*")))==r["summary"]["delivered"]
    assert sum(map(len,saved.values()))==r["summary"]["written"]
    return saved


def ceilings(exe):
    for width in (512,1024,2048,4096,65536):
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            b=gzip.compress(Random(width).randbytes(2*width),mtime=0)
            for blocks in (1,2,3):
                case=root/str(blocks)
                case.mkdir()
                j=Pair(exe,case,bytes(73)+b)
                cap=blocks*width
                args=(*GZIP,"--blocksize",width,CAP,blocks,PART,"--min-size",len(b))
                prev,r=j.check(*args)
                x,=r["candidates"]
                assert x["region"]==dict(offset=73,length=len(b))
                assert x["readable"]==len(b)
                short=cap<len(b)
                assert x.get("prefix_limit")== (dict(bytes=cap,eligible=cap,original_grade="verified") if short else None)
                assert (x["grade"],x["disposition"])==(("partial","fragments") if short else ("verified","complete"))
                assert prev["bytes"]==min(len(b),cap) and prev["fragments"]==int(short)
                p=j.plan(*args)
                r=cli(exe,"query",*j.ref(p))
                assert r["summary"]["job_id"]==p["id"]
                assert files(j,p,r)=={0:b[:cap]}
                _,page=lines(output(exe,"query",*j.ref(p),"--jsonl"))
                assert page[0].get("prefix_limit")==x.get("prefix_limit")
                assert page[0]["written"]==min(len(b),cap)
                assert page[0]["whole"]!=short
            unchanged=j.plan(*GZIP,CAP,1,"--blocksize",width)
            r=j.run(unchanged)
            assert not r.get("receipts") and r["candidates"][0]["disposition"]=="withheld"
    print("FC09g 5 widths and 15 preview/delivery pairs, permission required for prefixes",flush=True)


def damaged(exe):
    data=record()
    for start,n in ((151,7),(399,250),(512,101),(2048,1024)):
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),data)
            args=(*LUCENE,*ONE,PART,"--gap",f"{start}:{n}")
            prev,r=j.check(*args)
            p=j.plan(*args)
            r=cli(exe,"query",*j.ref(p))
            expect={0:data[:min(512,start)]}
            if start+n<512:
                expect[start+n]=data[start+n:512]
            assert files(j,p,r)==expect
            assert prev["fragments"]==len(expect)
            assert r["candidates"][0]["prefix_limit"]==dict(bytes=512,eligible=sum(map(len,expect.values())),original_grade="partial")
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),SAMPLE[:-1]+b"\x37")
        p=j.plan(*GZIP,*ONE,PART)
        r=j.run(p)
        assert not r.get("receipts") and r["candidates"][0]["grade"]=="invalid"
    print("FC09g gaps before, crossing, at and beyond a cap, invalid trailer withheld",flush=True)


def controls(exe):
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),SAMPLE)
        for opts in [(CAP,-1),(CAP,0),(CAP,2**51),(CAP,2**63-1),(CAP,2,"--blocksize",384)]:
            j.plan(*GZIP,*opts,fail=True)
        j.plan("--driver","ext4",*ONE,fail=True)
        j.plan(*GZIP,*ONE,"--carve-raw-fragments",fail=True)
        for extra in (("--max-size",512),("--min-grade","structured"),("--match-sha256",digest(SAMPLE)),
                      ("--match-sha256",digest(SAMPLE[:512])),("--directory","unconfirmed")):
            p=j.plan(*GZIP,*ONE,PART,*extra)
            r=j.run(p)
            assert not r.get("receipts") and not list(j.target.iterdir())
        p=j.plan(*GZIP,*ONE,PART,"--max-write",511)
        j.run(p,fail=True)
        s=cli(exe,"query",*j.ref(p),"--stats")
        assert s["status"]=="budget_exhausted" and not s["written"] and not list(j.target.rglob("*.part"))
        p=j.plan(*GZIP,*ONE,PART,"--max-write",512)
        assert files(j,p,j.run(p))=={0:SAMPLE[:512]}
        p=j.plan(*GZIP,CAP,1,PART)
        assert files(j,p,j.run(p))=={0:SAMPLE[:4096]}
    for n in (511,512,513):
        with TemporaryDirectory() as tmp:
            body=b"abDreT"+bytes(n-6)
            j=Pair(exe,Path(tmp),body)
            rule=definition(j.root,dict(FIXED,fixed_bytes=n))
            p=j.plan("--rule",rule,*ONE,PART)
            r=j.run(p)
            assert files(j,p,r)=={0:body[:512]}
            assert ("prefix_limit" in r["candidates"][0])==(n>512)
    print("FC09g 7 invalid plans, selection, digest, directory and write budgets, 511/512/513",flush=True)


def legacy(exe,old):
    import ruleledger
    assert digest(old.read_bytes())==ruleledger.OLD[0]
    for name,b in (("gzip",SAMPLE),("zlib",zlib.compress(Random(901).randbytes(12288)))):
        raw=b.ljust(131072,b"\0")
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),raw)
            out=j.root/"old"
            out.mkdir()
            cmd=[old,j.src,"--json","--recover",out,"--blocksize","512","--min-conf","0",CAP,"1"]
            proc=subprocess.run(cmd,capture_output=True,timeout=30,check=True)
            row,=[x for x in map(json.loads,proc.stdout.splitlines()) if x.get("block")==0]
            assert row["size"]==512 and row["status"]=="OK"
            obj,=[p for p in out.rglob("*") if p.is_file()]
            assert obj.read_bytes()==b[:512]
            p=j.plan("--driver",name,*ONE,PART)
            r=j.run(p)
            assert files(j,p,r)=={0:b[:512]}
            x,=r["candidates"]
            assert x["grade"]=="partial" and x["region"]["length"]==len(b)
            assert j.src.read_bytes()==raw
    print("FC09g legacy gzip and zlib prefix bytes match, truncated output marked partial",flush=True)


def faulted(exe):
    b=record()
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),b)
        p=j.plan(*LUCENE,*ONE,PART,"--gap","151:7")
        r=j.run(p)
        assert files(j,p,r)=={0:b[:151],158:b[158:512]}
        original=j.work/("job-"+p["id"])/"state.json"
        saved=original.read_bytes()
        material=sorted(t.read_bytes() for t in j.target.rglob("*.part"))
        for i in range(9):
            state=json.loads(saved)["body"]
            x=state["report"]["candidates"][0]
            pieces=state["report"]["receipts"]
            if i==0: del x["prefix_limit"]
            if i==1: x["prefix_limit"]["eligible"]=512
            if i==2: x["prefix_limit"]["bytes"]=600
            if i==3: x["prefix_limit"]["original_grade"]="invalid"
            if i==4: x["disposition"]="complete"
            if i==5: pieces[1]["logical"]["length"]+=1
            if i==6: pieces[1]["logical"]["offset"]-=1
            if i==7: pieces[0]["logical"]["offset"]=1
            if i==8: x["content"][0]["offset"]=5
            blob=json.dumps(state,separators=(",",":")).encode()
            original.write_bytes(b'{"digest":"'+digest(blob).encode()+b'","body":'+blob+b'}')
            cli(exe,"query",*j.ref(p),"--stats",fail=True)
            j.run(p,"resume",fail=True)
            assert sorted(t.read_bytes() for t in j.target.rglob("*.part"))==material
        original.write_bytes(saved)
        assert j.run(p,"resume")["receipts"]==r["receipts"]
    print("FC09g 9 inconsistent records rejected, preserved originals",flush=True)


def restarts(exe,worker):
    stream=bytes((4<<20)-1)+SAMPLE*37
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"image"
        src.write_bytes(stream)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        args=(*GZIP,*ONE,PART,"--scan-workers",3,"--min-conf",97,"--max-scan-seconds",30)
        first=None
        for stage in ("direct","batch","validation-batch","reserved","intent","published","receipt"):
            j=Job(exe,worker,root/stage,spec,args)
            p=j.plan()
            if first is not None:
                j.stop(p,stage)
                cli(exe,"query","--work",j.work,"--job",p["id"],"--stats")
                j.call("resume",p)
            else:
                j.call("run",p)
            r=j.report(p)
            assert j.files(p,r)==[SAMPLE[:512]]*37
            assert all(i["file"].endswith(".part") for i in r["receipts"])
            if first is None:first=r
            else:compare(r,first)
            j.call("resume",p)
            compare(j.report(p),r)
    print("FC09g 6 process exits, 37 clipped items verified on repeated resume",flush=True)

if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("unprivileged remote test host with assertions only")
    exe=Path(sys.argv[1]).resolve()
    ceilings(exe)
    damaged(exe)
    controls(exe)
    faulted(exe)
    if os.getenv("DRE_RESTART_TEST"):
        restarts(exe,os.environ["DRE_RESTART_TEST"])
    if len(sys.argv)>2:
        legacy(exe,Path(sys.argv[2]).resolve())

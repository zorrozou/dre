"""PF01b. Interruption during validation, independent of the publication loop."""
from hashlib import sha256
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from preview import Pair,GZIP,BODY,cli
from queryreports import output
from checkpointpages import path_of


def exit_after(j,p,batch):
    env={**os.environ,"DRE_VIEW_CHILD":"1","DRE_VIEW_PLAN":json.dumps(p),"DRE_VIEW_APPROVE":p["id"],
         "DRE_VIEW_STAGE":"validation-batch","DRE_VIEW_AT":str(batch)}
    r=subprocess.run([env["DRE_RESTART_TEST"],"-test.run=^TestStopAtViewTransition$"],
                     env=env,timeout=60,capture_output=True)
    assert r.returncode==73,(r.returncode,r.stdout[-196:],r.stderr[-196:])
    d=json.loads(path_of(j,p).read_bytes())
    assert set(d)=={"digest","validation"}
    v=d["validation"]
    assert v["version"]==1 and v["tail"]["phase"]=="validate" and v["tail"]["checked"]==32*batch
    assert not v["tail"]["markers"] and not v["tail"]["report"]["receipts"]
    ref=j.ref(p)
    doc=cli(j.exe,"query",*ref)
    diag=cli(j.exe,"diagnose",*ref,"--snapshot",d["digest"])
    rows=doc["candidates"] or []
    assert not doc["receipts"] and len(rows)==diag["candidates"]
    assert len(rows)==128*len(v.get("pages",[]))+len(v["tail"]["report"]["candidates"] or [])
    assert not diag["finished"] and diag["phase"]=="validate" and not diag["output_files"]
    assert diag["headers"]-diag.get("unchecked_headers",0)==32*batch
    return doc


def rejected(j,p):
    leaf=path_of(j,p)
    saved=leaf.read_bytes()
    for n in range(16):
        v=json.loads(saved)["validation"]
        tail=v["tail"]
        summary=tail["report"]["summary"]
        cat=v["catalog"]
        refs=v["pages"]
        if n==0:v["version"]=2
        if n==1:tail["phase"]="scan"
        if n==2:tail["checked"]=0
        if n==3:tail["checked"]=3000
        if n==4:tail["stream_cursor"]=1
        if n==5:summary["written"]=1
        if n==6:summary["delivered"]=1
        if n==7:summary["candidates"]+=1
        if n==8:refs.reverse()
        if n==9:refs[-1]=refs[0]
        if n==10:refs[0]["size"]=1<<24
        if n==11:cat["size"]-=1
        if n==12:v["catalog"]=refs[0]
        if n==13:tail["report"]["filesystems"]=[{}]
        if n==14:tail["cleanup"]="unexpected"
        b=json.dumps(v,separators=(",",":")).encode()
        doc=b'{"digest":"'+sha256(b).hexdigest().encode()+b'","validation":'+b+b'}'
        if n==15:doc=b'{"publication":null,'+doc[1:]
        leaf.write_bytes(doc)
        output(j.exe,"diagnose",*j.ref(p),fail=True)
        output(j.exe,"query",*j.ref(p),fail=True)
        j.run(p,"resume",fail=True)
        assert leaf.read_bytes()==doc and not j.target.exists()
    leaf.write_bytes(saved)
    r=json.loads(saved)["validation"]
    for ref in (r["catalog"],r["pages"][0],r["pages"][-1]):
        path=leaf.with_name("page-"+ref["digest"]+".json")
        b=path.read_bytes()
        path.write_bytes(b[:-1]+b"-")
        output(j.exe,"query",*j.ref(p),fail=True)
        j.run(p,"resume",fail=True)
        path.write_bytes(b)
    print("PF01b rejected 16 headers, 3 pages",flush=True)


def restarted(exe):
    n=2173
    data=(BODY+bytes(17))*n
    for flags,cuts in (([],(1,3,4,5,8,9,32,67)),(["--min-size",len(BODY)+1],(3,13))):
        with TemporaryDirectory() as d:
            j=Pair(exe,Path(d),data)
            control=j.run(j.plan(*GZIP,"--report-only",*flags))
        expected=0 if flags else n
        assert len(control["candidates"] or [])==expected
        for cut in cuts:
            with TemporaryDirectory() as d:
                j=Pair(exe,Path(d),data)
                p=j.plan(*GZIP,"--report-only",*flags)
                at=exit_after(j,p,cut)
                assert (at["candidates"] or [])==(control["candidates"] or [])[:cut*32]
                if cut==9 and not flags:rejected(j,p)
                for _ in range(2):
                    r=j.run(p,"resume")
                    assert r["candidates"]==control["candidates"]
                    assert r["summary"]["preview"]==control["summary"]["preview"]
                    assert r["summary"]["candidates"]==expected
                assert not j.target.exists() and j.src.read_bytes()==data
    print("PF01b restart",n,"10 process exits, 20 resumes, 2 filtered",flush=True)


def ceiling(exe):
    n=32768
    data=(BODY+bytes(17))*n
    with TemporaryDirectory() as d:
        j=Pair(exe,Path(d),data)
        p=j.plan(*GZIP,"--report-only","--max-candidates",65536)
        for op in ("run","resume"):
            j.run(p,op,fail=True)
            d=cli(exe,"diagnose",*j.ref(p))
            assert d["stop_code"]=="checkpoint_size" and d["phase"]==d["stop_phase"]=="validate"
            assert d["candidates"]>0 and d["candidates"]+d["unchecked_headers"]==n
            assert not d["finished"] and d["next"]=="review_resource_limits" and not d["output_files"]
            assert d.get("unscanned",0)==0 and j.src.read_bytes()==data and not j.target.exists()
            assert path_of(j,p).stat().st_size<=1<<24
            print("PF01b bound",op,n,d["candidates"],d["unchecked_headers"],flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or not os.getenv("DRE_RESTART_TEST"):
        raise SystemExit("Use the test lab")
    exe=Path(sys.argv[1]).resolve()
    restarted(exe)
    ceiling(exe)

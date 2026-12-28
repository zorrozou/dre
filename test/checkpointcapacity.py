"""PF01c. Bounded aggregate checkpoints and large synthetic workloads."""
import copy
from hashlib import sha256
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
import time

from preview import Pair,GZIP,BODY,cli
from queryreports import output
from receiptcheck import review
from checkpointpages import path_of
from restart import snapshot

MIB=1<<20
OPT="--max-checkpoint-bytes"
CAP=(OPT,64*MIB)
EST=("--report-only","--max-candidates",100000)
STRIDE=len(BODY)+17


def start(exe,folder,n):
    return Pair(exe,folder,(BODY+bytes(17))*n)


def snap(j,p):
    file=path_of(j,p)
    h=json.loads(file.read_bytes())
    assert set(h)=={"digest","expanded"}
    a=h["expanded"]
    assert a["version"]==1 and a["tail"]["plan"]==p
    grant=p["request"]["budget"]["checkpoint_bytes"]
    size=file.stat().st_size

    def page(ref):
        nonlocal size
        b=file.with_name("page-"+ref["digest"]+".json").read_bytes()
        assert 0<len(b)==ref["size"]<=16*MIB and sha256(b).hexdigest()==ref["digest"]
        size+=len(b)
        raw=json.loads(b)
        assert raw["job"]==p["id"]
        return raw

    markers=page(a["markers"])["markers"]
    count=0
    def sequence(refs,tail):
        index=0
        for ref in refs:
            block=page(ref)
            assert block["first"]==index and len(block["entries"])==128
            index+=128
            yield from block["entries"]
        yield from (tail or [])

    r=a["tail"]["report"]
    for x in sequence(a["candidates"],r["candidates"]):
        if x["driver"]=="gzip":
            assert x["region"]=={"offset":count*STRIDE,"length":len(BODY)}
            assert x["readable"]==len(BODY) and x["grade"]=="verified"
        count+=1
    if markers.get("groups"):
        n=j.src.stat().st_size//STRIDE
        assert markers["groups"][0]["headers"]==[i*STRIDE for i in range(n)]
        assert count==a["tail"]["checked"]<=n
    for name in ("receipts","trimmed"):
        total=0
        for ref in a.get(name,[]):
            v=page(ref)
            assert v["first"]==total and len(v["entries"])==32
            assert all(item["verified"] for item in v["entries"])
            total+=32
        field="delivered" if name=="receipts" else "trim_files"
        assert total+len(r.get(name) or [])==r["summary"].get(field,0)
    assert count==r["summary"]["candidates"] and size<=grant
    return h["digest"],count,size


def scaled(exe,n):
    with TemporaryDirectory() as d:
        j=start(exe,Path(d),n)
        p=j.plan(*GZIP,*EST,*CAP)
        assert "+checkpoint/1" in p["algorithm"]
        file=j.root/"large"
        file.write_text(json.dumps(p))
        for op in ("run","resume"):
            start_time=time.monotonic()
            with open(j.root/"summary","wb") as f:
                proc=subprocess.Popen([exe,op,"--plan",file,"--approve",p["id"]],stdout=f)
                _,status,usage=os.wait4(proc.pid,0)
                proc.returncode=os.waitstatus_to_exitcode(status)
                assert not proc.returncode
            elapsed=time.monotonic()-start_time
            result=json.loads((j.root/"summary").read_bytes())
            assert result["candidates"]==n and result["preview"]["files"]==n
            assert result["preview"]["bytes"]==n*len(BODY)
            seal,count,size=snap(j,p)
            assert count==n and 16*MIB<size<64*MIB
            diag=cli(exe,"diagnose",*j.ref(p),"--snapshot",seal)
            assert diag["finished"] and diag["headers"]==diag["candidates"]==n
            assert not diag.get("unchecked_headers") and not diag["output_files"] and not j.target.exists()
            assert j.src.read_bytes()==(BODY+bytes(17))*n
            print("PF01c scale",op,n,size,usage.ru_maxrss,result["read_bytes"],round(elapsed,3),flush=True)


def altered(j,p):
    leaf=path_of(j,p)
    before=leaf.read_bytes()
    saved=snapshot(j.target)
    for n in range(15):
        v=json.loads(before)["expanded"]
        plan=v["tail"]["plan"]
        refs=v["candidates"]
        if n==0:v["version"]=2
        if n==1:plan["request"]["budget"]["checkpoint_bytes"]=16*MIB
        if n==2:plan["request"]["budget"]["checkpoint_bytes"]=64*MIB+1
        if n==3:plan["request"]["budget"]["checkpoint_bytes"]-=1
        if n==4:plan["algorithm"]=plan["algorithm"].replace("+checkpoint/1","")
        if n==5:refs.reverse()
        if n==6:v["markers"]=refs[0]
        if n==7:refs[0]["size"]=16*MIB+1
        if n==8:v["tail"]["report"]["summary"]["delivered"]-=1
        if n==9:v["receipts"].reverse()
        if n==10:v["trimmed"][0]=v["receipts"][0]
        if n==11:v["receipts"][0]=v["candidates"][0]
        if n==12:v["tail"]["markers"]={"gaps":[{"offset":0,"length":1}]}
        if n==13:v["tail"]["report"]["summary"]["candidates"]+=1
        raw=json.dumps(v,separators=(",",":")).encode()
        doc=b'{"digest":"'+sha256(raw).hexdigest().encode()+b'","expanded":'+raw+b'}'
        if n==14:doc=b'{"validation":{},'+doc[1:]
        leaf.write_bytes(doc)
        output(j.exe,"query",*j.ref(p),fail=True)
        output(j.exe,"diagnose",*j.ref(p),fail=True)
        j.run(p,"resume",fail=True)
        assert leaf.read_bytes()==doc and snapshot(j.target)==saved
    leaf.write_bytes(before)
    print("PF01c rejected 15 changes, output unchanged",flush=True)


def selected(exe):
    n=259
    with TemporaryDirectory() as d:
        j=start(exe,Path(d),n)
        bound=j.plan(*GZIP,OPT,16*MIB)
        normal=j.plan(*GZIP)
        assert normal["id"]!=bound["id"] and "+checkpoint/" not in normal["algorithm"]
        p=j.plan(*GZIP,*CAP,"--jobs",4,"--trim")
        for cap in (-1,0,1,16*MIB-1,64*MIB+1,1<<48):
            j.plan(*GZIP,OPT,cap,fail=True)
        for cap in (16*MIB,32*MIB,64*MIB+1):
            bad=copy.deepcopy(p)
            bad["request"]["budget"]["checkpoint_bytes"]=cap
            j.run(bad,fail=True)
        assert not list(j.work.iterdir()) and not list(j.target.iterdir())
        env={**os.environ,"DRE_VIEW_CHILD":"1","DRE_VIEW_PLAN":json.dumps(p),"DRE_VIEW_APPROVE":p["id"],
             "DRE_VIEW_STAGE":"receipt","DRE_VIEW_AT":"201"}
        r=subprocess.run([env["DRE_RESTART_TEST"],"-test.run=^TestStopAtViewTransition$"],
                         env=env,timeout=60,capture_output=True)
        assert r.returncode==73,(r.returncode,r.stdout[-200:])
        seal,count,_=snap(j,p)
        assert count==n and cli(exe,"diagnose",*j.ref(p),"--snapshot",seal)["output_files"]==201
        doc=j.run(p,"resume")
        assert len(doc["receipts"])==len(doc["trimmed"])==n
        assert snap(j,p)[1]==n and review(j,p)["all_verified"]
        altered(j,p)
        assert doc["receipts"]==j.run(p,"resume")["receipts"]
        root=j.target/("job-"+p["id"])
        for kind,body in (("receipts",BODY),("trimmed",BODY.strip(bytes(1)))):
            for rec in doc[kind]:assert (root/rec["file"]).read_bytes()==body
        print("PF01c resumed",n,2*n,"and 9 grant or option failures",flush=True)


def listing(exe):
    import squashfs
    n=156
    fs=("--driver","squashfs","--include-live")
    files={"dir/%04d.gz"%i:BODY for i in range(n)}
    data=squashfs.make(files,alias=False)
    with TemporaryDirectory() as d:
        j=Pair(exe,Path(d),data)
        p=j.plan(*fs,*CAP,"--list-only","--save-index")
        r=j.run(p)
        key=r["summary"]["index_id"]
        assert len(r["candidates"])==snap(j,p)[1]==n and not r["receipts"]
        assert j.run(p,"resume")["summary"]["index_id"]==key
        opts=(*fs,"--from-index",key,"--candidate",r["candidates"][139]["id"])
        actual=j.plan(*opts)
        found=j.run(actual)
        assert found["summary"]["reused_index"]==key and found["summary"]["delivered"]==1
        assert (j.target/("job-"+actual["id"])/found["receipts"][0]["file"]).read_bytes()==BODY
        assert j.src.read_bytes()==data and review(j,actual)["all_verified"]
        print("PF01c filesystem",n,"index reused under default budget, one approved delivery",flush=True)


def near(exe):
    n=32768
    with TemporaryDirectory() as d:
        j=start(exe,Path(d),n)
        p=j.plan(*GZIP,*EST,OPT,17*MIB)
        count=0
        for op in ("run","resume"):
            j.run(p,op,fail=True)
            a=cli(exe,"diagnose",*j.ref(p))
            assert a["stop_code"]=="checkpoint_size" and not a["finished"]
            seal,now,size=snap(j,p)
            assert now==a["candidates"] and size<=17*MIB and now>30000
            assert now+a["unchecked_headers"]==n and not j.target.exists()
            assert count in (0,now)
            count=now
        print("PF01c 17 MiB retained",count,size,"bytes, missing",n-count,flush=True)


def interrupted(exe):
    n=2305
    with TemporaryDirectory() as d:
        j=start(exe,Path(d),n)
        p=j.plan(*GZIP,*EST,*CAP,"--preview-budget",11)
        env={**os.environ,"DRE_VIEW_CHILD":"1","DRE_VIEW_PLAN":json.dumps(p),"DRE_VIEW_APPROVE":p["id"],
             "DRE_VIEW_STAGE":"validation-batch","DRE_VIEW_AT":"44"}
        r=subprocess.run([env["DRE_RESTART_TEST"],"-test.run=^TestStopAtViewTransition$"],
                         env=env,timeout=60,capture_output=True)
        assert r.returncode==73
        assert cli(exe,"diagnose",*j.ref(p))["candidates"]==44*32
        result=j.run(p,"resume")
        initial,count,size=snap(j,p)
        assert count==n
        item=result["candidates"][-1]
        full=cli(exe,"preview","--plan",j.root/"resume.json","--approve",p["id"],"--snapshot",initial,
                 "--take",item["id"]+"@5:11")
        import base64
        assert base64.b64decode(full["samples"][0]["base64"])==BODY[5:16]
        next_seal,_,_=snap(j,p)
        assert next_seal!=initial and cli(exe,"diagnose",*j.ref(p))["preview_remaining"]==0
        assert not j.target.exists()
        print("PF01c preview",count,11,"bytes charged across expanded checkpoint",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or not os.getenv("DRE_RESTART_TEST"):
        raise SystemExit("Use the lab with restart helper")
    exe=Path(sys.argv[1]).resolve()
    listing(exe)
    near(exe)
    interrupted(exe)
    selected(exe)
    scaled(exe,32768)
    scaled(exe,100000)

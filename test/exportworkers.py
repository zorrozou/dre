"""CP02e. Ordered publishing after concurrent file preparation."""
import copy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from copylimit import GZIP,PART,XFS,HISTORY,MIB,limit,kernel_image,require_lab
from preview import Pair
from queryreports import BODY,audit
from restart import Job,snapshot,compare

WORKERS="--jobs"


def ordinary(root,report):
    out={}
    for a in (report.get("receipts") or [])+report.get("trimmed",[]):
        body=(root/a["file"]).read_bytes()
        assert a["verified"] and digest(body)==a["sha256"]
        assert len(body)==a["logical"]["length"] and a["file"] not in out
        out[a["file"]]=body
    assert set(snapshot(root))==out.keys()
    assert sum(map(len,out.values()))==report["summary"]["written"]
    return out


def widths(exe):
    for mode in ("signature","xfs"):
        with TemporaryDirectory() as td:
            root=Path(td)
            raw=mode=="signature"
            image=(BODY+bytes(13))*37 if raw else kernel_image("xfs")
            j=Pair(exe,root,image)
            opts=(*GZIP,PART,"--scan-workers",3) if raw else (*XFS,*HISTORY,PART,"--include-live")
            for extra in ((),limit(170 if raw else MIB),("--trim",)):
                base=j.plan(*opts,*extra)
                expected=j.run(base)
                source=ordinary(j.target/("job-"+base["id"]),expected)
                for n in (1,4,32):
                    q=j.plan(*opts,*extra,WORKERS,n)
                    r=j.run(q)
                    compare(r,expected)
                    assert r.get("trimmed")==expected.get("trimmed")
                    assert r["summary"]["export_workers"]==n
                    assert r["summary"].get("copy_limit")==expected["summary"].get("copy_limit")
                    out=j.target/("job-"+q["id"])
                    assert ordinary(out,r)==source
                    before=snapshot(out)
                    compare(j.run(q,"resume"),expected)
                    assert snapshot(out)==before
                    stats,rows=audit(exe,j.ref(q),page=32)
                    assert stats["export_workers"]==n
                    page=cli(exe,"query",*j.ref(q),"--compare",base["id"])
                    assert page["counts"]["before"]==page["counts"]["after"]
            if not raw:
                for width in (1,32):
                    origin=j.plan(*opts,"--save-index",WORKERS,width)
                    key=j.run(origin)["summary"]["index_id"]
                    for jobs in (1,4):
                        dst=j.plan(*opts,"--from-index",key,WORKERS,jobs)
                        result=j.run(dst)
                        assert result["summary"]["reused_index"]==key
                        assert result["receipts"]==j.run(origin,"resume")["receipts"]
                    preview=j.run(j.plan(*opts,"--from-index",key,WORKERS,4,"--report-only"))
                    assert not preview.get("receipts") and "export_workers" not in preview["summary"]
                print("CP02e serial and parallel index origins, fresh delivery limits, report-only without workers",flush=True)
            assert j.src.read_bytes()==image
            print("CP02e",mode,"nine ordered outputs including trim, caps, stats and comparisons",flush=True)


def budget(exe):
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),(BODY+bytes(9))*11)
        for bad in (-1,0,33,1000000):
            j.plan(*GZIP,WORKERS,bad,fail=True)
        args=(*GZIP,WORKERS,4)
        p=j.plan(*args)
        changed=copy.deepcopy(p)
        changed["request"]["jobs"]=2
        j.run(changed,fail=True)
        assert not list(j.target.iterdir())
        blocked=j.plan(*args,"--max-write",len(BODY)*5+2)
        j.run(blocked,fail=True)
        r=cli(exe,"query",*j.ref(blocked))
        assert r["summary"]["status"]=="budget_exhausted"
        out=j.target/("job-"+blocked["id"])
        assert len(ordinary(out,r))==5
        before=snapshot(out)
        j.run(blocked,"resume",fail=True)
        assert snapshot(out)==before
        baseline=j.run(j.plan(*GZIP,"--max-read",MIB))
        finite=j.run(j.plan(*args,"--max-read",MIB))
        assert finite["summary"]["export_workers"]==1
        assert finite["summary"]["read_bytes"]==baseline["summary"]["read_bytes"]
        compare(finite,baseline)
        print("CP02e four invalid worker counts, modified plan, exact hard stop after five files and serial read budget",flush=True)


def halted(exe,worker):
    with TemporaryDirectory() as td:
        root=Path(td)
        src=root/"source"
        src.write_bytes((BODY+bytes(9))*20)
        source=dict(members=[dict(id="m",path=str(src))],target="m")
        args=(*GZIP,PART,WORKERS,4,*limit(7*len(BODY)+11))
        ref=None
        changes=0
        for stage,second in (("control",False),("validated",False),("batch-reserved",False),("batch-reserved",True),
                              ("batch-writing",True),("batch-ready",False),("batch-ready",True),
                              ("intent",False),("intent",True),("published",True),("receipt",True)):
            j=Job(exe,worker,root/(stage+str(second)),source,args)
            p=j.plan()
            if ref is None:
                j.call("run",p)
            else:
                j.stop(p,stage,second=second)
                stats=cli(exe,"query","--work",j.work,"--job",p["id"],"--stats")
                if stage!="validated":assert stats.get("publication_in_progress")
                path=j.work/("job-"+p["id"])/"state.json"
                saved=path.read_bytes()
                if stage=="batch-ready" and second:
                    out=j.output(p)
                    stable=snapshot(out)
                    for i in range(9):
                        state=json.loads(saved)["body"]
                        batch=state["export_batch"]
                        items=batch["items"]
                        if i==0:items[1]["temp"]=items[0]["temp"]
                        if i==1:items[0]["object"]=items[2]["object"]
                        if i==2:items[-1]["receipt"]["logical"]["length"]+=1
                        if i==3:items[-1]["receipt"]["file"]="other.bin"
                        if i==4:items[0]["receipt"]["verified"]=True
                        if i==5:del items[-1]["receipt"]["limited_from"]
                        if i==6:items.reverse()
                        if i==7:batch["ready"]=False
                        if i==8:del items[:]
                        b=json.dumps(state,separators=(",",":")).encode()
                        path.write_bytes(b'{"digest":"'+digest(b).encode()+b'","body":'+b+b'}')
                        cli(exe,"query","--work",j.work,"--job",p["id"],fail=True)
                        j.call("resume",p,fail=True)
                        assert stable==snapshot(out)
                        changes+=1
                    path.write_bytes(saved)
                j.call("resume",p)
            r=j.report(p)
            if ref is None:ref=r
            compare(r,ref)
            assert j.files(p,r)==[BODY]*7+[BODY[:11]]
            before=snapshot(j.output(p))
            j.call("resume",p)
            assert before==snapshot(j.output(p))
            compare(j.report(p),r)
        assert changes==9
        print("CP02e ten process exits, nine inconsistent batches rejected on query and resume",flush=True)


def disturbed(exe,worker):
    with TemporaryDirectory() as td:
        root=Path(td)
        src=root/"source"
        src.write_bytes((BODY+bytes(9))*9)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        n=0
        for stage in ("batch-reserved","batch-ready"):
            j=Job(exe,worker,root/stage,spec,(*GZIP,WORKERS,4))
            p=j.plan()
            j.stop(p,stage,second=stage=="batch-reserved")
            out=j.output(p)
            path=j.work/("job-"+p["id"])/"state.json"
            saved=path.read_bytes()
            stable=snapshot(out)
            for i in range(3):
                state=json.loads(saved)["body"]
                items=state["export_batch"]["items"]
                if i==0:items.reverse()
                if i==1:items[0]["receipt"]["logical"]["length"]-=1
                if i==2:items[1]["receipt"]["logical"]["offset"]=1
                b=json.dumps(state,separators=(",",":")).encode()
                path.write_bytes(b'{"digest":"'+digest(b).encode()+b'","body":'+b+b'}')
                cli(exe,"query","--work",j.work,"--job",p["id"],fail=True)
                j.call("resume",p,fail=True)
                assert stable==snapshot(out)
                n+=1
            path.write_bytes(saved)
            item=json.loads(saved)["body"]["export_batch"]["items"][0]
            tmp=out/item["temp"]
            original=tmp.read_bytes()
            if stage=="batch-reserved":
                aside=root/"aside"
                tmp.rename(aside)
                tmp.write_bytes(original)
                assert tmp.stat().st_ino!=aside.stat().st_ino
            else:
                assert original==BODY
                tmp.write_bytes(bytes([original[0]^1])+original[1:])
            before=snapshot(out)
            j.call("resume",p,fail=True)
            assert before==snapshot(out) and not j.report(p).get("receipts")
            if stage=="batch-reserved":os.replace(aside,tmp)
            else:tmp.write_bytes(original)
            j.call("resume",p)
            assert j.files(p,j.report(p))==[BODY]*9
            assert src.read_bytes()==(BODY+bytes(9))*9
        assert n==6
        print("CP02e six ordinary queue errors, replaced reservation and same-size content change refused, two clean retries",flush=True)

def split_and_filtered(exe,worker):
    from queryreports import LUCENE,record
    packet=record()
    for name,data,opts,result in (
            ("match",(BODY+bytes(11))*6+packet,(*GZIP,*LUCENE,"--match-sha256",digest(BODY)),[BODY]*6),
            ("split",packet,(*LUCENE,PART,"--gap","151:7","--blocksize","512","--max-file-blocks","1"),[packet[:151],packet[158:512]])):
        with TemporaryDirectory() as td:
            root=Path(td)
            src=root/"image"
            src.write_bytes(data)
            spec=dict(members=[dict(id="m",path=str(src))],target="m")
            j=Job(exe,worker,root/"normal",spec,opts)
            p=j.plan()
            j.call("run",p)
            initial=j.report(p)
            assert j.files(p,initial)==result
            for step in ("batch-writing","batch-ready","intent","receipt"):
                retry=Job(exe,worker,root/step,spec,(*opts,WORKERS,4))
                cp=retry.plan()
                retry.stop(cp,step)
                retry.call("resume",cp)
                r=retry.report(cp)
                compare(r,initial)
                assert retry.files(cp,r)==result
                before=snapshot(retry.output(cp))
                retry.call("resume",cp)
                assert before==snapshot(retry.output(cp))
            assert src.read_bytes()==data
            print("CP02e",name,"four exits and eight resumes agree",flush=True)

def verify_driver(j,driver,checks,expected):
    p=j.plan(*checks,WORKERS,4)
    j.call("run",p)
    r=j.report(p)
    compare(r,expected)
    got=ordinary(j.output(p),r)
    assert r["summary"]["export_workers"]==4
    assert r["summary"]["read_bytes"]==expected["summary"]["read_bytes"]
    state=snapshot(j.output(p))
    j.call("resume",p)
    assert state==snapshot(j.output(p))
    compare(j.report(p),expected)
    print("CP02e FS05",driver,len(got),r["summary"]["written"],flush=True)

if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    budget(exe)
    if os.getenv("DRE_RESTART_TEST"):
        halted(exe,os.environ["DRE_RESTART_TEST"])
        disturbed(exe,os.environ["DRE_RESTART_TEST"])
        split_and_filtered(exe,os.environ["DRE_RESTART_TEST"])
    widths(exe)

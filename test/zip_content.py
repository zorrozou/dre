"""FC03h. Bind expanded content to an approved, already delivered record."""
import base64
import copy
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from preview import Pair,BODY
from receiptcheck import verify_all
from restart import snapshot
from xfsdevices import require_lab
from zip_entry import ARGS,pieces,samples
from ziparchives import archive,no_signature


def originals():
    rows = samples()
    for wide in (False,True):
        for b,row in zip(pieces(archive(rows,force=wide),rows),rows,strict=True):
            yield b,row[1]
        for name,data,_ in rows:
            item = [(name,data,8)]
            a = archive(item,stream=True,force=wide)
            for raw in (a,no_signature(a)):
                b, = pieces(raw,item)
                yield b,data


def read(job,plan,seal,who,raw_limit,limit,include,fail=False,approve=None):
    path = job.root/"content.json"
    path.write_text(json.dumps(plan))
    args = [job.exe,"zip-content","--plan",path,"--approve",plan["id"] if approve is None else approve,
            "--snapshot",seal,"--candidate",who,"--max-record",raw_limit,"--max-expanded",limit]
    if include:
        args.append("--include-data")
    proc = subprocess.run(list(map(str,args)),capture_output=True,timeout=40)
    if fail:
        assert proc.returncode==1 and not proc.stdout and proc.stderr,(proc.returncode,len(proc.stdout))
        assert all(tag not in proc.stderr for tag in (b"report.bin",b"../secret",b"document.xml",b"data_base64"))
        return
    assert proc.returncode==0 and not proc.stderr,proc.stderr[:180]
    return json.loads(proc.stdout)


def check(job,p,seal,who,original,data,include):
    result = read(job,p,seal,who,len(original),len(data),include)
    if include:
        assert base64.b64decode(result.pop("data_base64"),validate=True)==data
    assert result==dict(job_id=p["id"],snapshot=seal,candidate_id=who,
                        record_bytes=len(original),record_sha256=digest(original),
                        expanded_bytes=len(data),expanded_sha256=digest(data))


def offline(exe,prior):
    image = bytearray(b"!"*99)
    answer = {}
    for b,data in originals():
        answer[len(image)] = b,data
        image.extend(b)
    image.extend(BODY)
    with TemporaryDirectory() as tmp:
        j = Pair(exe,Path(tmp),bytes(image))
        p = j.plan(*ARGS,"--driver","gzip","--jobs",3)
        r = j.run(p)
        assert len(r["receipts"])==len(answer)+1
        output = j.target/("job-"+p["id"])
        saved = snapshot(output)
        work = snapshot(j.work)
        j.src.rename(j.root/"offline")
        seal = verify_all(j,p,r)["snapshot"]
        receipts = {row["candidate_id"]:row for row in r["receipts"]}
        by_offset = {}
        other, = [x["id"] for x in r["candidates"] if x["driver"]=="gzip"]
        for item in r["candidates"]:
            if item["driver"]!="zip-entry":
                continue
            start = item["region"]["offset"]
            who = item["id"]
            record,data = answer[start]
            by_offset[start] = who
            assert receipts[who]["sha256"]==digest(record)
            for include in (False,True):
                check(j,p,seal,who,record,data,include)
        assert set(by_offset)==set(answer)
        assert saved==snapshot(output) and work==snapshot(j.work)
        print("FC03h offline",len(answer),sum(len(x[0]) for x in answer.values()),
              sum(len(x[1]) for x in answer.values()),2*len(answer),flush=True)
        where = max(answer)
        b,data = answer[where]
        who = by_offset[where]
        if prior:
            j.exe = prior
            old = verify_all(j,p,r)
            assert old["snapshot"]==seal
            j.exe = exe
            print("FC03h prior",old["matched"],old["matched_bytes"],flush=True)
        def refuse(plan=p,checkpoint=seal,candidate=who,n=len(b),m=len(data),grant=None):
            read(j,plan,checkpoint,candidate,n,m,True,True,grant)
        for wrong in ("","1"*64):
            refuse(checkpoint=wrong)
            refuse(grant=wrong)
        for wrong in ("","unknown",other,"../entry"):
            refuse(candidate=wrong)
        for n in (0,-1,len(b)-1,(64<<20)+1):
            refuse(n=n)
        for m in (0,-1,len(data)-1,(64<<20)+1):
            refuse(m=m)
        alt = copy.deepcopy(p)
        alt["request"]["output"] = str(j.work)
        refuse(plan=alt)
        assert saved==snapshot(output) and work==snapshot(j.work)
        path = output/receipts[who]["file"]
        # Keep the original inode, then restore it after each mismatch.
        copy_path = j.root/"saved"
        path.rename(copy_path)
        refuse()
        for value in (b[:-1],b+b"!",bytes([b[0]^1])+b[1:]):
            path.write_bytes(value)
            refuse()
            path.unlink()
        path.symlink_to(copy_path)
        refuse()
        path.unlink()
        os.link(copy_path,path)
        refuse()
        path.unlink()
        copy_path.rename(path)
        check(j,p,seal,who,b,data,True)
        assert saved==snapshot(output) and work==snapshot(j.work)
        assert verify_all(j,p,r)["snapshot"]==seal
        print("FC03h refused",17,6,len(saved),flush=True)


def recovery(exe):
    import fcntl
    from restart import Job
    from copylimit import limit
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        image = root/"source"
        record,plain = next(originals())
        image.write_bytes(record)
        image.chmod(0o400)
        doc = dict(members=[dict(id="disk",path=str(image))],target="disk")
        j = Job(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(),root/"case",doc,ARGS)
        def seal(plan):
            return cli(exe,"query","--work",j.work,"--job",plan["id"],"--stats")["snapshot"]
        p = j.plan("--save-index")
        r = j.stop(p,"receipt")
        who = r["receipts"][0]["candidate_id"]
        before = j.preserve(p)
        old = seal(p)
        def refuse(p,s):
            read(j,p,s,who,len(record),len(plain),True,True)
        refuse(p,old)
        assert j.preserve(p)==before
        j.call("resume",p)
        r = j.report(p)
        current = seal(p)
        refuse(p,old)
        check(j,p,current,who,record,plain,True)
        lock = j.work/("job-"+p["id"])/"job.lock"
        with lock.open("rb") as f:
            fcntl.flock(f.fileno(),fcntl.LOCK_EX|fcntl.LOCK_NB)
            refuse(p,current)
        part = j.plan("--allow-partial",*limit(len(record)-1))
        j.call("run",part)
        report = j.report(part)
        row, = report["receipts"]
        assert row["limited_from"]==len(record) and row["candidate_id"]==who
        refuse(part,seal(part))
        withheld = j.plan("--report-only")
        j.call("run",withheld)
        refuse(withheld,seal(withheld))
        q = j.plan("--from-index",r["summary"]["index_id"],"--candidate",who)
        j.call("run",q)
        new = seal(q)
        refuse(q,current)
        image.unlink()
        for plan,s in [(p,current),(q,new)]:
            before = j.preserve(plan)
            check(j,plan,s,who,record,plain,True)
            assert before==j.preserve(plan)
        print("FC03h resumed",6,2,len(record),len(plain),flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    offline(exe,prior)
    if os.getenv("DRE_RESTART_TEST"):
        recovery(exe)

"""BM03a. Paired execution and independent checking, with no model calls."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
from time import monotonic_ns

from reuse_case import digest,fixture,SIZE
from restart import snapshot

CONTROL=Path(__file__).resolve().with_name("gzip_control.py")


def packed(x):
    return json.dumps(x,separators=(",",":"),sort_keys=True)


def invoke(cwd,cmd,code=0,env=None):
    start=monotonic_ns()
    p=subprocess.run(list(map(str,cmd)),cwd=cwd,stdout=subprocess.PIPE,stderr=subprocess.PIPE,
                     timeout=60,env=env)
    elapsed=monotonic_ns()-start
    assert p.returncode==code,(p.returncode,p.stderr[-384:],p.stdout[-128:])
    return elapsed,p.stdout


class Trial:
    def __init__(self,exe,worker,root,side,image):
        self.dre=side=="dre"
        self.side=side
        self.exe,self.worker=exe,worker
        self.cwd=root/side
        self.cwd.mkdir(mode=0o700)
        self.source=self.cwd/"case.img"
        self.work=self.cwd/"work"
        self.out=self.cwd/"out"
        self.source.write_bytes(image)
        self.source.chmod(0o400)
        self.work.mkdir()
        self.out.mkdir()
        self.base=digest(image)
        self.activity=[]
        self.files=self.out

    def step(self,*args,code=0,env=None):
        elapsed,raw=invoke(self.cwd,args,code,env)
        self.activity.append((elapsed,raw))
        if code==0:
            return json.loads(raw)

    def prepare(self):
        if not self.dre:
            return
        plan=self.step(self.exe,"plan","--source",self.source,"--work",self.work,"--output",self.out,
                       "--driver","gzip","--max-record",1<<20,"--max-expanded",1<<20)
        q=plan["request"]
        assert q["read"]==dict(offset=0,length=SIZE)
        assert q["drivers"]==["gzip"] and not q.get("allow_partial")
        self.plan=plan
        self.id=plan["id"]
        self.files=self.out/("job-"+self.id)
        self.approved=("--plan","task.json","--approve",self.id)
        self.ref=("--work",self.work,"--job",self.id)
        (self.cwd/"task.json").write_text(packed(plan))

    def execute(self,action):
        if not self.dre:
            return self.step(sys.executable,"-I",CONTROL,action,code=73 if action=="stop" else 0)
        if action=="stop":
            env=dict(os.environ,DRE_VIEW_CHILD="1",DRE_VIEW_PLAN=packed(self.plan),
                     DRE_VIEW_APPROVE=self.id,DRE_VIEW_STAGE="receipt",DRE_VIEW_SECOND="0")
            return self.step(self.worker,"-test.run=^TestStopAtViewTransition$",code=73,env=env)
        return self.step(self.exe,"run" if action=="first" else "resume",*self.approved)

    def records(self,bad,partial=False):
        # Observer reads do not belong to the measured recovery paths.
        if not self.dre:
            state=self.work/"receipts.jsonl"
            header,*rows=map(json.loads,state.read_text().splitlines())
            assert header==dict(source=self.base)
            return rows
        _,raw=invoke(self.cwd,[self.exe,"query",*self.ref])
        report=json.loads(raw)
        by={c["id"]:c for c in report["candidates"]}
        assert len(by)==len(report["candidates"])
        denied={v["region"]["offset"] for v in by.values() if v["disposition"]=="withheld"}
        assert set(bad)==denied,denied
        assert report["summary"]["delivered"]==len(report["receipts"])
        if not partial:
            assert report["summary"]["status"] in ("partial","completed")
        observed=[]
        for rec in report["receipts"]:
            c=by[rec["candidate_id"]]
            assert c["grade"]=="verified" and c["disposition"]=="complete" and rec["verified"]
            assert rec["logical"]==dict(offset=0,length=c["region"]["length"])
            observed.append(dict(offset=c["region"]["offset"],length=rec["logical"]["length"],
                                 file=rec["file"],sha256=rec["sha256"]))
        return observed

    def detach(self):
        self.source.rename(self.cwd/"disconnected")
        self.out.rename(self.cwd/"delivered")

    def lookup(self,wanted,reference):
        if not self.dre:
            hits=self.step(sys.executable,"-I",CONTROL,"lookup",wanted)
        else:
            reply=self.step(self.exe,"query",*self.ref,"--receipt-sha256",wanted)
            assert reply["finished"] and not reply["checked_now"] and not reply.get("next")
            assert reply["whole_matches"]==reply["matched"]==len(reply["rows"])
            assert reply["receipt_sha256"]==wanted
            index={v["file"]:v for v in reference}
            hits=[]
            for item in reply["rows"]:
                row=index[item["file"]]
                assert item["logical"]==dict(offset=0,length=row["length"])
                assert item["original"]=="not_checked" and item["whole"]
                hits.append(row)
        assert not self.out.exists() and not self.source.exists()
        return hits

    def result(self,part,rows,reads,tokenize):
        times=[t for t,_ in self.activity]
        text=[b.decode() for _,b in self.activity]
        self.activity.clear()
        # Project only the last response returned to a trusted caller. Do
        # not consult the oracle or use a model to approve an unreviewed
        # plan. The full plan and receipts stay with the operator.
        response=json.loads(text[-1])
        if part=="lookup":
            if self.dre:
                assert not response["checked_now"]
                items=[[r["file"],r["logical"]["length"]] for r in response["rows"]]
            else:
                items=[[r["file"],r["length"]] for r in response]
            compact=dict(checked_now=False,files=sorted(items))
            assert compact["files"]==sorted([r["file"],r["length"]] for r in rows)
        else:
            compact={k:response[k] for k in ("delivered","written")}
            assert compact==dict(delivered=len(rows),written=sum(v["length"] for v in rows))
        short=packed(compact)
        return dict(short_tokens=tokenize(short) if tokenize else None,
                    first_upper_ns=sum(times[:-1] if part=="interrupted" else times),
                    side=self.side,stage=part,command_count=len(times),
                    elapsed_ns=sum(times),stdout_bytes=sum(len(s.encode()) for s in text),
                    stdout_tokens=sum(tokenize(s) for s in text) if tokenize else None,
                    source_bytes=reads,delivered=len(rows),
                    payload_bytes=sum(v["length"] for v in rows),answer=answer_key(rows))


def answer_key(rows):
    triples=sorted((v["offset"],v["length"],v["sha256"]) for v in rows)
    return digest(packed(triples).encode())


def identity(path):
    st=path.lstat()
    assert not path.is_symlink() and path.is_file()
    return st.st_dev,st.st_ino,st.st_mtime_ns,st.st_mode,digest(path.read_bytes())


def pending_alias(trial,partial):
    # At "receipt" the same output still has the publisher's temporary
    # hard link. Accept only the exact journaled alias to this inode.
    if not trial.dre:
        return set()
    body=json.loads((trial.work/("job-"+trial.id)/"state.json").read_bytes())["body"]
    tmp=body["cleanup"]
    assert Path(tmp).name==tmp and tmp.startswith(".dre-") and tmp.endswith(".tmp")
    a,b=trial.files/tmp,trial.files/partial[0]["file"]
    assert a!=b and os.path.samefile(a,b) and identity(a)==identity(b) and b.stat().st_nlink==2
    return {tmp}


def inspect(folder,rows,truth,staging=frozenset()):
    names={r["file"] for r in rows}
    assert len(rows)==len(truth)==len(names)
    assert set(truth)=={r["offset"] for r in rows}
    assert names.isdisjoint(staging) and names|staging=={p.name for p in folder.iterdir()}
    for r in rows:
        path=folder/r["file"]
        assert path.is_file() and not path.is_symlink() and path.parent==folder
        b=truth[r["offset"]]
        assert len(b)==r["length"] and r["sha256"]==digest(b) and b==path.read_bytes()
    return answer_key(rows)


def play(exe,worker,side,stop,tokenize):
    image,truth,bad,wanted=fixture()
    with TemporaryDirectory(prefix="dre-bm03-") as td:
        trial=Trial(exe,worker,Path(td),side,image)
        trial.prepare()
        if stop:
            trial.execute("stop")
            partial=trial.records(bad,partial=True)
            inspect(trial.files,partial,{min(truth):truth[min(truth)]},pending_alias(trial,partial))
            committed=trial.files/partial[0]["file"]
            before=identity(committed)
        summary=trial.execute("resume" if stop else "first")
        rows=trial.records(bad)
        inspect(trial.files,rows,truth)
        if stop:
            assert before==identity(committed) and committed.stat().st_nlink==1
        assert trial.source.read_bytes()==image
        assert summary["delivered"]==len(truth) and summary["written"]==sum(map(len,truth.values()))
        assert summary["read_bytes"]>=SIZE*(1+int(stop))
        out=[trial.result("interrupted" if stop else "first",rows,summary["read_bytes"],tokenize)]
        if stop:
            return out
        trial.detach()
        before=snapshot(trial.work)
        hits=trial.lookup(wanted,rows)
        expected={at:b for at,b in truth.items() if digest(b)==wanted}
        assert len(expected)==2 and len(hits)==2
        assert sorted(hits,key=lambda r:r["offset"])==sorted(
            [v for v in rows if v["sha256"]==wanted],key=lambda r:r["offset"])
        assert {r["offset"] for r in hits}==set(expected)
        assert before==snapshot(trial.work)
        out.append(trial.result("lookup",hits,0,tokenize))
        return out


def restart_refusals(exe,worker):
    """A trial cannot gain speed by carrying on with changed content."""
    image,truth,bad,_=fixture()
    for side in ("script","dre"):
        for change in ("source","output"):
            with TemporaryDirectory(prefix="dre-bm03-") as td:
                j=Trial(exe,worker,Path(td),side,image)
                j.prepare()
                j.execute("stop")
                rows=j.records(bad,partial=True)
                first=rows[0]
                orig=truth[min(truth)]
                inspect(j.files,rows,{min(truth):orig},pending_alias(j,rows))
                target=j.source if change=="source" else j.files/first["file"]
                st=target.stat()
                target.chmod(0o600)
                with target.open("r+b") as f:
                    f.seek(0)
                    f.write(bytes([target.read_bytes()[0]^1]))
                target.chmod(st.st_mode&0o777)
                os.utime(target,ns=(st.st_atime_ns,st.st_mtime_ns))
                before=snapshot(j.files)
                if j.dre:
                    cmd=(j.exe,"resume",*j.approved)
                else:
                    cmd=(sys.executable,"-I",CONTROL,"resume")
                p=subprocess.run(cmd,cwd=j.cwd,capture_output=True,timeout=60)
                assert p.returncode>0 and p.stderr,(side,change,p.returncode)
                assert j.records(bad,partial=True)==rows
                assert snapshot(j.files)==before
                print("BM03a refused",side,change,flush=True)


def scorer_checks():
    # Exercise the oracle separately from both implementations, including
    # a replacement at another offset that has exactly the same digest.
    _,truth,_,_=fixture()
    with TemporaryDirectory(prefix="dre-bm03-") as td:
        root=Path(td)
        rows=[]
        for i,(at,b) in enumerate(truth.items()):
            name=f"fixture-{i}"
            (root/name).write_bytes(b)
            rows.append(dict(file=name,length=len(b),offset=at,sha256=digest(b)))
        reference=inspect(root,rows,truth)
        assert inspect(root,rows[::-1],truth)==reference
        for damage in ("missing","duplicate","digest","position","length","payload","extra","swap"):
            new=[dict(v) for v in rows]
            if damage=="missing":new.pop()
            if damage=="duplicate":new[10]["offset"]=new[3]["offset"]
            if damage=="position":new[0]["offset"]+=1
            if damage=="length":new[2]["length"]+=1
            if damage=="digest":new[3]["sha256"]="e"*64
            if damage=="payload":(root/new[0]["file"]).write_bytes(b"changed")
            if damage=="extra":(root/"extra").write_bytes(b"x")
            if damage=="swap":new[0]["file"],new[1]["file"]=new[1]["file"],new[0]["file"]
            try:inspect(root,new,truth)
            except AssertionError:pass
            else:raise AssertionError(damage)
            if damage=="payload":(root/new[0]["file"]).write_bytes(truth[new[0]["offset"]])
            if damage=="extra":(root/"extra").unlink()
            assert inspect(root,rows,truth)==reference
    print("BM03a oracle",8,flush=True)


def display(i,part,a,b):
    print("BM03a pair",i,part,a["delivered"],a["payload_bytes"],a["source_bytes"],
          b["source_bytes"],a["stdout_tokens"],b["stdout_tokens"],
          a["elapsed_ns"],b["elapsed_ns"],a["command_count"],b["command_count"],
          a["short_tokens"],b["short_tokens"],a["first_upper_ns"],b["first_upper_ns"],flush=True)


def matrix(exe,worker,tokenize=None,rounds=1):
    image,truth,bad,wanted=fixture()
    print("BM03a input",len(image),len(truth),sum(map(len,truth.values())),len(bad),digest(image),flush=True)
    for i in range(rounds):
        order=("script","dre") if i%2==0 else ("dre","script")
        batch={}
        for stop in (False,True):
            for side in order:
                for row in play(exe,worker,side,stop,tokenize):
                    batch[row["stage"],side]=row
        assert len(batch)==6
        for part in ("first","lookup","interrupted"):
            a,b=[batch[part,k] for k in ("script","dre")]
            assert a["answer"]==b["answer"] and a["payload_bytes"]==b["payload_bytes"]
            assert a["delivered"]==b["delivered"]
            if part!="lookup":
                assert a["answer"]==batch["first","dre"]["answer"]
            display(i,part,a,b)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    exe=Path(sys.argv[1]).resolve()
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    scorer_checks()
    matrix(exe,worker)
    restart_refusals(exe,worker)

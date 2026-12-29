"""RU03g. Exact digest lookup over committed ordinary receipts only."""
from collections import Counter
import gzip
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from acceptance import cli,digest
from preview import Pair
from queryreports import BODY,GZIP,output
from restart import Job,encoded,snapshot

FIND="--receipt-sha256"

def ask(exe,ref,d,*opts,fail=False):
    raw=output(exe,"query",*ref,FIND,d,*opts,fail=fail)
    if not fail:
        r=json.loads(raw)
        assert r["receipt_sha256"]==d.lower() and r["checked_now"] is False
        return r


def lookup(exe,prior=None):
    blobs=[gzip.compress(b"receipt drill"+str(i).encode()+b"/"*99,mtime=0) for i in range(82)]
    for u in (0,2,24,56,77): blobs[u]=BODY
    with TemporaryDirectory() as td:
        root=Path(td)
        j=Pair(exe,root,b"!".join(blobs))
        p=j.plan(*GZIP)
        report=j.run(p)
        ref=j.ref(p)
        assert len(report["receipts"])==len(blobs)
        for r in report["receipts"]:
            b=(j.target/("job-"+p["id"])/r["file"]).read_bytes()
            assert digest(b)==r["sha256"] and r["verified"]
        assert Counter(v["sha256"] for v in report["receipts"])==Counter(map(digest,blobs))
        d=digest(BODY)
        hits=[v for v in report["receipts"] if v["sha256"]==d]
        if prior: output(prior,"query",*ref,FIND,d,fail=True)
        before=snapshot(j.work)
        j.src.rename(root/"detached")
        j.target.rename(root/"offline")
        full=ask(exe,ref,d.upper())
        assert full["matched"]==full["whole_matches"]==5 and full["ordinary_receipts"]==82 and full["finished"]
        assert full["snapshot"]==cli(exe,"query",*ref,"--stats")["snapshot"]
        assert [x["file"] for x in full["rows"]]==[v["file"] for v in hits]
        assert all(x["original"]=="not_checked" and x["whole"] and x["driver"]=="gzip" for x in full["rows"])
        assert all(x["candidate_id"]==v["candidate_id"] and x["logical"]==v["logical"]
                   for x,v in zip(full["rows"],hits))
        assert str(root) not in json.dumps(full)
        rows=[]
        for pos in (0,2,4,6):
            page=ask(exe,ref,d,"--limit",2,"--offset",pos,"--snapshot",full["snapshot"])
            assert page["matched"]==5 and page["offset"]==pos and page.get("next")==({0:2,2:4}.get(pos))
            assert page["rows"]==full["rows"][pos:pos+2]
            rows.extend(page["rows"])
        assert rows==full["rows"]
        none=ask(exe,ref,digest(b"absent"))
        assert not none["matched"] and not none["whole_matches"] and none["rows"]==[]
        cases=[["--limit",-1],["--limit",0],["--limit",257],["--offset",1],["--offset",-1],
               ["--snapshot",""],["--snapshot","f"*64],["--snapshot","id"],[FIND,d],["--summary"],
               ["--tree"],["--stats"],["--jsonl"],["--compare",p["id"]],["--driver","gzip"],
               ["--grade","structured"],["--directory-tree"],["--summary=false"]]
        for opts in cases: ask(exe,ref,d,*opts,fail=True)
        for v in ("","a","x"*64,d[:-1]," "+d):
            ask(exe,ref,v,fail=True)
        assert snapshot(j.work)==before and not j.src.exists() and not j.target.exists()
        print("RU03g offline",len(blobs),len(rows),len(cases)+5,flush=True)


def corrupt(exe):
    """Reject contradictory records even for a different digest or later page."""
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),BODY+b"!"+BODY)
        p=j.plan(*GZIP)
        r=j.run(p)
        ref=j.ref(p)
        root=j.work/("job-"+p["id"])
        path=root/"state.json"
        raw=path.read_bytes()
        out=snapshot(j.target)
        for key in ("name","verified","digest","count","length","id","check","summary","duplicate","limits"):
            env=json.loads(raw)
            assert env["digest"]==digest(encoded(env["body"]))
            rep=env["body"]["report"]
            a,b=rep["receipts"]
            if key=="name":b["file"]="../bad"
            if key=="verified":b["verified"]=False
            if key=="digest":b["sha256"]="wrong"
            if key=="count":rep["summary"]["delivered"]-=1
            if key=="length":b["logical"]["length"]-=1
            if key=="id":b["candidate_id"]="unknown"
            if key=="check":rep["candidates"][-1]["checked_sha256"]="f"*64
            if key=="summary":rep["summary"]["written"]-=1
            if key=="duplicate":b["file"]=a["file"]
            if key=="limits":b["limited_from"]=1
            env["digest"]=digest(encoded(env["body"]))
            changed=encoded(env)
            assert changed!=raw
            path.write_bytes(changed)
            for d in (digest(BODY),digest(b"unrelated")):
                ask(exe,ref,d,"--limit",1,fail=True)
            assert path.read_bytes()==changed and snapshot(j.target)==out
            path.write_bytes(raw)
        assert ask(exe,ref,digest(BODY))["matched"]==r["summary"]["delivered"]==2
        print("RU03g records",10,20,flush=True)


def variants(exe):
    from outputprefix import ONE,SAMPLE
    from queryreports import LUCENE,record
    from rawgaps import METHOD,ZERO,sample
    from squashfs import make
    part="--allow-partial"
    prior,original=sample(4096)
    fs=make({"docs/body":BODY,"docs/private-empty-name":b"","docs/second":BODY})
    driver=("--driver","squashfs","--include-live")
    for name,image,opts,target,count,whole in (
        ("preview",BODY,(*GZIP,"--report-only"),BODY,0,0),
        ("excluded",BODY,(*GZIP,"--match-sha256",digest(b"unrelated")),BODY,0,0),
        ("matched",BODY,(*GZIP,"--match-sha256",digest(BODY)),BODY,1,1),
        ("copies",BODY,(*GZIP,"--trim"),BODY,1,1),
        ("blocks",BODY+b"x"*4096,(*GZIP,"--carve-raw-fragments","--blocksize",512,part,"--gap","800:5"),BODY,1,1),
        ("limit",BODY,(*GZIP,part,"--copy-to-limit","--max-write",17),BODY[:17],1,0),
        ("prefix",SAMPLE,(*GZIP,*ONE,part),SAMPLE[:512],1,0),
        ("fragment",record(),(*LUCENE,"--gap","2048:1024",part),record()[:2048],1,0),
        ("zero",prior,(*METHOD,"--prior-block-size",4096,*ZERO,"--match-sha256",digest(original)),original,1,0),
        ("metadata",fs,(*driver,"--list-only"),BODY,0,0),
        ("links",fs,driver,BODY,2,2),
        ("empty",fs,driver,b"",1,1)):
        with TemporaryDirectory() as td:
            root=Path(td)
            j=Pair(exe,root,image)
            p=j.plan(*opts)
            r=j.run(p)
            ref=j.ref(p)
            page=ask(exe,ref,digest(target))
            assert page["matched"]==len(page["rows"])==count and page["whole_matches"]==whole,(name,page)
            assert "private-empty-name" not in json.dumps(page)
            folder=j.target/("job-"+p["id"])
            for row in page["rows"]:
                assert (folder/row["file"]).read_bytes()==target
                assert row["logical"]["length"]==len(target)
                assert row["whole"]==bool(whole)
                assert row["original"]=={"matched":"matched","zero":"hypothesis_matched"}.get(name,"not_checked")
            if name=="metadata":assert page["list_only"]
            if name=="preview":assert page["report_only"]
            if name=="copies":
                assert page["excluded_trim_files"]==1
                trim,=r["trimmed"]
                assert not ask(exe,ref,trim["sha256"])["matched"]
            if name=="blocks":assert page["excluded_raw_files"]==4
            if name=="limit":
                assert row["copy_limited"] and row["limited_from"]==len(BODY)
                assert not ask(exe,ref,digest(BODY))["matched"]
            if name=="prefix":assert row["prefix_limit"]["bytes"]==512
            if name=="fragment":assert row["receipts"]==2 and row["grade"]=="partial"
            if name=="zero":assert row["inferred_zero_bytes"]==4096 and row["grade"]=="hypothesis"
            print("RU03g variant",name,count,whole,flush=True)


def transitions(exe):
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    with TemporaryDirectory() as td:
        root=Path(td)
        data=bytes((4<<20)-2)+BODY*70
        image=root/"image"
        image.write_bytes(data)
        image.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(image))],target="m")
        for stage in ("batch","validation-batch","published","receipt","done"):
            j=Job(exe,worker,root/stage,spec,GZIP)
            p=j.plan()
            ref=("--work",j.work,"--job",p["id"])
            j.stop(p,stage,second=stage=="validation-batch")
            before=j.preserve(p)
            d=digest(BODY)
            a=ask(exe,ref,d)
            assert j.preserve(p)==before
            assert a["matched"]=={"receipt":1,"done":70}.get(stage,0)==a["whole_matches"]
            assert a["finished"]==(stage=="done")
            assert a.get("publication_in_progress",False)==(stage=="published")
            j.call("resume",p)
            ask(exe,ref,d,"--snapshot",a["snapshot"],"--offset",1,fail=True)
            b=ask(exe,ref,d)
            tail=ask(exe,ref,d,"--snapshot",b["snapshot"],"--offset",b["next"])
            assert b["finished"] and b["matched"]==b["whole_matches"]==70 and len(b["rows"])==64
            assert len(tail["rows"])==6 and not tail.get("next")
            rows=b["rows"]+tail["rows"]
            assert [v["file"] for v in rows]==[r["file"] for r in j.report(p)["receipts"]]
            assert j.files(p,j.report(p))==[BODY]*70
            dest=j.output(p)/rows[0]["file"]
            dest.chmod(0o600)
            dest.write_bytes(b"changed output")
            assert ask(exe,ref,d)==b
            j.call("resume",p,fail=True)
            print("RU03g exit",stage,a["matched"],b["matched"],flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1"
    exe=Path(sys.argv[1]).resolve()
    lookup(exe,Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)
    corrupt(exe)
    variants(exe)
    if os.getenv("DRE_RESTART_TEST"):
        transitions(exe)

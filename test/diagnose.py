"""Checkpoint diagnostics. No original file inspection via the diagnostic command."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest,record
from copylimit import GZIP,PART,limit,require_lab
from preview import Pair,PREVIEW,LUCENE,BODY
from queryreports import output
from restart import Job,snapshot


def diagnosis(j,p):
    ref=("--work",j.work,"--job",p["id"])
    a=cli(j.exe,"query",*ref,"--stats")
    seal=a["snapshot"]
    d=cli(j.exe,"diagnose",*ref,"--snapshot",seal)
    assert d==cli(j.exe,"diagnose",*ref) and d["snapshot"]==seal
    assert d["job_id"]==p["id"] and d["finished"]==a["finished"]
    for k in ("whole","candidates","written","status","read_bytes","stop_phase","stop_code","publication_in_progress"):
        assert d.get(k)==a.get(k),k
    assert d["output_files"]==a["receipts"]+a.get("raw_files",0)+a.get("trim_files",0)
    assert len(d.get("examples",[]))<=3
    assert not any(k in json.dumps(d) for k in (str(j.work),str(j.root),'"reason"', '"path"', '"base64"'))
    signals={x["code"]:x for x in d["signals"]}
    assert len(signals)==len(d["signals"])
    return d,signals


def stopped(exe):
    for name,count,flags in (("read_bytes",3,()),("write_bytes",3,("--max-write",len(BODY)+7)),
                             ("markers",12,("--max-candidates",1)),("candidates",3,("--max-candidates",1))):
        with TemporaryDirectory() as td:
            src=(BODY+bytes(11))*count
            j=Pair(exe,Path(td),src)
            if name=="read_bytes":flags=("--max-read",len(src)+13)
            p=j.plan(*GZIP,*flags)
            j.run(p,fail=True)
            d,_=diagnosis(j,p)
            assert d["status"]=="budget_exhausted" and d["stop_code"]==name and not d["finished"],d
            assert d["next"]=="review_limit_and_replan"
            if name=="candidates":assert d["unchecked_headers"]>0 and not d.get("unscanned") and d["stop_phase"]=="validate"
            if name=="write_bytes":assert d["output_files"]==1 and d["written"]==len(BODY)
            if name=="read_bytes":assert d["read_bytes"]==len(src)+13
            path=j.work/("job-"+p["id"])/"state.json"
            saved=path.read_bytes()
            state=json.loads(saved)["body"]
            summary=state["report"]["summary"]
            for v in ("arbitrary_path","output_conflict",None):
                if v is None:del summary["stop_code"],summary["stop_phase"]
                else:summary["stop_code"]=v
                raw=json.dumps(state,separators=(",",":")).encode()
                path.write_bytes(b'{"digest":"'+digest(raw).encode()+b'","body":'+raw+b'}')
                if v is not None:
                    output(exe,"diagnose",*j.ref(p),fail=True)
                else:
                    d2,_=diagnosis(j,p)
                    assert "stop_code" not in d2 and d2["next"]=="check_last_run"
            path.write_bytes(saved)
            j.src.rename(j.root/"offline")
            assert d==diagnosis(j,p)[0]
            output(exe,"diagnose",*j.ref(p),"--snapshot","0"*64,fail=True)
            assert saved==path.read_bytes()
            print("RU03c stop",name,d["phase"],d["stop_phase"],d.get("unchecked_headers",0),d["written"],flush=True)


def outcomes(exe):
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),record())
        opts=(*LUCENE,"--gap","151:7")
        for flags in ((),(PART,),(PART,*limit(170)),(PART,PREVIEW,"--preview-budget",32)):
            p=j.plan(*opts,*flags)
            r=j.run(p)
            d,s=diagnosis(j,p)
            assert d["finished"] and d["phase"]=="done" and s["source_gaps"]["bytes"]==7
            ident=r["candidates"][0]["id"]
            assert d["examples"]==[ident]
            if PREVIEW in flags:
                assert d["next"]=="review_sample_scope" and d["mode"]=="estimate" and d["preview_remaining"]==32
            elif PART in flags:
                assert d["next"]=="review_evidence_then_verify" and d["whole"]==0 and d["output_files"]==2
                if "--copy-to-limit" in flags:
                    assert d["written"]==170 and s["copy_omitted"]["bytes"]==len(record())-7-170
            else:
                assert d["next"]=="review_scope_and_filters" and "no_receipts" in s and s["withheld"]["count"]==1
        print("RU03c gap, withheld, disjoint files, omitted bytes and authorized preview",flush=True)
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),(BODY+bytes(29))*42)
        for flags in ((),("--trim",),("--match-sha256",digest(b"other")),("--min-size",1024)):
            p=j.plan(*GZIP,*flags)
            r=j.run(p)
            d,s=diagnosis(j,p)
            if "--match-sha256" in flags:
                assert s["unmatched_digests"]["count"]==1 and s["withheld"]["count"]==42
                assert len(d["examples"])==3
            elif "--min-size" in flags:assert s["size_excluded"]["count"]==42
            else:
                assert d["next"]=="verify_outputs" and d["whole"]==42
                if flags:assert s["trimmed_outputs"]["count"]==42
        print("RU03c 42 objects, digest and size exclusions, independent trim count, three examples at most",flush=True)

def broken(exe,worker):
    with TemporaryDirectory() as td:
        root=Path(td)
        src=root/"disk"
        src.write_bytes((BODY+bytes(9))*13)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        opts=(*GZIP,"--jobs",4)
        for step,n in (("batch-reserved",1),("batch-ready",4),("intent",4),("published",4),("receipt",3)):
            j=Job(exe,worker,root/step,spec,opts)
            p=j.plan()
            j.stop(p,step)
            before=j.preserve(p)
            d,_=diagnosis(j,p)
            assert d["next"]=="check_runner" and d["phase"]=="export" and not d.get("stop_code")
            assert d["pending_files"]==n and d["publication_in_progress"]
            assert d["output_files"]==(1 if step=="receipt" else 0) and before==j.preserve(p)
            j.call("resume",p)
            final,_=diagnosis(j,p)
            assert final["finished"] and not final.get("pending_files") and final["whole"]==13
            assert final["next"]=="verify_outputs" and final["output_files"]==13
            output(exe,"diagnose","--work",j.work,"--job",p["id"],"--snapshot",d["snapshot"],fail=True)
        j=Job(exe,worker,root/"changed",spec,opts)
        p=j.plan()
        j.call("run",p)
        r=j.report(p)
        loc=j.output(p)/r["receipts"][0]["file"]
        loc.write_bytes(bytes(len(BODY)))
        j.call("resume",p,fail=True)
        d,_=diagnosis(j,p)
        assert d["stop_code"]=="output_conflict" and d["status"]=="blocked"
        assert not d["finished"] and d["next"]=="check_workspace_and_outputs"
        assert d["output_files"]==13
        loc.write_bytes(BODY)
        j.call("resume",p)
        final,_=diagnosis(j,p)
        assert final["finished"] and not final.get("stop_code") and not final.get("stop_phase")
        print("RU03c five interrupted checkpoints plus changed output, diagnosis cleared only after a clean retry",flush=True)


def inventory(exe):
    import squashfs
    image=squashfs.make({"docs/body":BODY,"docs/empty":b"","docs/other":BODY*3})
    opts=("--driver","squashfs","--include-live")
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),image)
        p=j.plan(*opts,"--list-only","--save-index")
        r=j.run(p)
        d,s=diagnosis(j,p)
        assert d["mode"]=="listing" and d["next"]=="review_inventory"
        key=r["summary"]["index_id"]
        q=j.plan(*opts,"--from-index",key,"--max-candidates",2)
        j.run(q,fail=True)
        a,_=diagnosis(j,q)
        assert a["stop_code"]=="candidates" and a["stop_phase"]=="filesystem",a
        q=j.plan(*opts,"--max-candidates",3,"--check-stream","gzip")
        j.run(q,fail=True)
        a,_=diagnosis(j,q)
        assert a["stop_code"]=="stream_records" and a["stop_phase"]=="streams",a
        print("RU03c separate listing, index candidate ceiling and stream ceiling",flush=True)

def layered(exe,worker):
    import lvmsnapshot as lv
    current,old,body,cow,lookup=lv.basecase()
    with TemporaryDirectory() as td:
        root=Path(td)
        paths=lv.image(root,current,cow)
        spec=lv.graph(paths,"prior")
        blocks=lv.encode(paths[1].read_bytes(),5,5,3,lv.UNIT)
        array=lv.md_graph(root,blocks,lv.DEV,level=5,unit=lv.UNIT,layout=5,absent=(0,),name="disk1")
        spec["members"]=spec["members"][:1]+array["members"]
        spec["views"]+=array["views"]
        j=Job(exe,worker,root/"case",spec,(*LUCENE,PART,"--window",509))
        p=j.plan()
        j.call("run",p)
        r=j.report(p)
        assert j.files(p,r)==[body]
        observed=diagnosis(j,p)
        d,s=observed
        assert s["missing_md_slots"]["count"]==1 and s["view_rebuilt"]["bytes"]==2*lv.UNIT,observed
        assert not s.get("source_gaps") and not s.get("view_missing") and d["whole"]==1
        # Checkpoint-only diagnosis must still work after both source
        # and delivery directories become unavailable.
        for i,m in enumerate(spec["members"]):
            Path(m["path"]).rename(root/("offline-"+str(i)))
        j.out.rename(root/"elsewhere")
        assert diagnosis(j,p)==observed
        print("RU03c RAID5 over a missing member, LVM2 snapshot, 8192 reconstructed bytes, no source or output dependencies",flush=True)

def verify_driver(j,p,r,driver):
    before=snapshot(j.work)
    d,_=diagnosis(j,p)
    assert d["finished"] and d["phase"]=="done" and d["mode"]=="delivery"
    assert d["whole"]==len(r["receipts"]) and r["summary"]["written"]==d["written"]
    assert before==snapshot(j.work)
    print("RU03c FS05",driver,d["whole"],d["written"],flush=True)


def blocked(j,p,driver):
    before=snapshot(j.work)
    d,_=diagnosis(j,p)
    assert not d["finished"] and d["next"]=="check_workspace_and_outputs"
    assert d["status"]=="blocked" and d["stop_code"]=="output_conflict" and d["stop_phase"]=="done"
    assert before==snapshot(j.work)
    print("RU03c blocked",driver,d["output_files"],flush=True)

if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    stopped(exe)
    outcomes(exe)
    inventory(exe)
    if os.getenv("DRE_RESTART_TEST"):
        broken(exe,os.environ["DRE_RESTART_TEST"])
        layered(exe,os.environ["DRE_RESTART_TEST"])

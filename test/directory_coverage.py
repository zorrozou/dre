"""RU04m. Account for observed diagnostic names, not exported files."""
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from directory import make
from directory_hints import HISTORY,TREE,job,output,pages,state
from directory_parents import EXT,EXTRA,NARROW,WIDE
from directory_snapshot import PIN
from restart import Job,snapshot
from storage import gpt_ext4_disk,striped
from xfs_v4_sparse import Sparse
from xfsdevices import require_lab

TAG="RU04m"
COUNT="--directory-coverage"


def audit(exe,ref,old=None):
    before=state(ref)
    d=json.loads(output(exe,"query",*ref))["directories"]
    seal=cli(exe,"query",*ref,COUNT)["snapshot"]
    marker=(PIN,seal)
    stats,rows,_=pages(exe,ref,*marker,old=old)
    owners={x["object"]:x for x in rows if x.get("page_refs")}

    def check(*opts):
        stats,chosen,_=pages(exe,ref,*marker,*opts,old=old) if opts else base
        cmd=("query",*ref,COUNT,*opts)
        report=cli(exe,*cmd)
        assert report["job_id"]==ref[3] and report["snapshot"]==seal and report["diagnostic_only"] is True
        assert report["status"]==stats["status"] and report["matched_rows"]==len(chosen)
        assert report["driver"]==d["driver"]["name"] and report["driver_version"]==d["driver"]["version"]
        assert report["report_status"]==d["status"] and report["probe_matched"]==d["probe"]["matched"]
        assert report["probe_unsupported"]==bool(d["probe"].get("unsupported"))
        assert report["report_suppressed_names"]==d["suppressed_names"]
        assert report["report_issues"]==len(d.get("issues",[]))
        assert report["report_unreadable_blocks"]==d["unreadable_blocks"]
        assert report["report_unmatched_leaves"]==d["unmatched_leaves"]
        assert report==cli(exe,*cmd,*marker)
        assert not set(report)&{"work","source","output","entries","receipts","candidates","display_path"}
        evidence=dict(zip(opts[::2],opts[1::2],strict=True)).get("--hint-evidence")
        groups,gaps={},{}
        bare=total=0
        for row in chosen:
            ids=row.get("entry_refs",[])
            if not ids:
                bare+=1
                continue
            e=d["entries"][ids[0]]
            assert all((e["kind"],e["target"])==(d["entries"][i]["kind"],d["entries"][i]["target"]) for i in ids)
            key=e["target"],e["kind"]
            k=groups.setdefault(key,dict(target=key[0],kind=key[1],names=0,observations=0,rooted=0,gapped=0,detached=0))
            k["names"]+=1
            k["observations"]+=len(ids)
            total+=len(ids)
            assert not row.get("detached")
            parent=row["parent"]
            missing=[]
            while owners[parent]["name_source"]!="root":
                if owners[parent]["name_source"]=="generated":missing.append(parent)
                parent=owners[parent]["parent"]
            k["gapped" if missing else "rooted"]+=1
            if missing:
                first=min(i for i in ids if not evidence or d["entries"][i]["evidence"]==evidence)
                key=(e["target"],missing[0])
                gap=gaps.setdefault(key,dict(target=key[0],object=key[1],reason="missing-name",
                                              names=0,observations=0,example_ref=first))
                gap["names"]+=1
                gap["observations"]+=len(ids)
                gap["example_ref"]=min(gap["example_ref"],first)
        assert report["rows_without_observation"]==bare
        assert report["observed_names"]==len(chosen)-bare==stats["distinct_names"]
        assert report["observations"]==total==stats["observations"]
        assert report.get("groups",[])==[groups[g] for g in sorted(groups)]
        assert "gaps" not in report and report["gap_groups"]==len(gaps)
        ordered=sorted(gaps.values(),key=lambda g:(-g["names"],g["target"],g["reason"],g["object"]))
        for n in (1,32):
            got=cli(exe,*cmd,*marker,"--limit",n)
            assert got.pop("gaps",[])==ordered[:n] and got==report
        for g in ordered[:4]:
            item=cli(exe,"query",*ref,*marker,"--directory-entry",g["example_ref"])
            assert item["entry"]["target"]==g["target"] and item["chain"]=="gapped"
            assert next(p["object"] for p in item["ancestors"] if p["name_source"]=="generated")==g["object"]
            if evidence:assert item["entry"]["evidence"]==evidence
        assert before==state(ref)
        return report,ordered

    base=stats,rows,None
    return check,seal


def invalid(exe,ref,seal):
    args=("--summary",TREE,"--jsonl","--tree","--with-snapshot","--allocation-brief","--stats")
    bad=[(a,) for a in args]+[("--limit",0),("--limit",33),("--offset",0),(PIN,""),(PIN,"0"*64),
                              ("--directory-entry",0,PIN,seal),("--hint-state","other"),("--hint-name","a/b")]
    for extra in bad:output(exe,"query",*ref,COUNT,*extra,fail=True)
    output(exe,"query",*ref,COUNT+"=false",fail=True)
    print(TAG,"negative",len(bad)+1,flush=True)


def ext(exe,old):
    for large in (False,True):
        data,_=make(1024,"parent-node-history" if large else "small")
        for flag in ((),(NARROW,),(WIDE,)):
            with job(old or exe,data,*EXT,*flag,*([HISTORY] if large else [])) as ref:
                check,seal=audit(exe,ref,old)
                report,gaps=check()
                check("--hint-name-source","generated")
                check("--hint-name","absent.txt")
                check("--hint-evidence","slack")
                if large:
                    summary,_=check("--hint-evidence","journal")
                    assert summary["observed_names"]==3
                    records,_=check("--hint-name","member.dat")
                    assert records["observed_names"]==3
                else:
                    check("--hint-name-hex","ff2d6f6c64")
                    if not flag:invalid(exe,ref,seal)
                fields=("matched_rows","observed_names","observations","rows_without_observation","gap_groups")
                print(TAG,"history" if large else "small",*(report[k] for k in fields),flush=True)


def xfs(exe,old):
    s=Sparse("sparse")
    for opt in ((),(NARROW,)):
        with job(old or exe,s.raw,*EXTRA,*opt) as ref:
            check,_=audit(exe,ref,old)
            all_names,gaps=check()
            weak,missing=check("--hint-state","untracked")
            assert weak["observed_names"]==217 and len(missing)==int(not opt)
            select,_=check("--hint-name-contains","invoice","--hint-state","deleted")
            assert select["observed_names"]==4
            assert sum(g["names"] for g in all_names["groups"] if g["target"]=="deleted")==123
            check("--hint-state","deleted","--hint-under",str(s.parent))
            check("--hint-chain","gapped")
            print(TAG,"xfs",int(bool(opt)),all_names["observed_names"],len(gaps),sum(g["names"] for g in gaps),flush=True)


def layout(exe):
    disk,_=gpt_ext4_disk()
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        j=Job(exe,None,root,striped(root,disk,4096,2),[*EXT,WIDE,"--partition",1])
        p=j.plan()
        j.call("run",p)
        mark=snapshot(j.work)
        cmd=("query","--work",j.work,"--job",p["id"],COUNT)
        one=cli(exe,*cmd)
        assert mark==snapshot(j.work)
        j.call("resume",p)
        output(exe,*cmd,PIN,one["snapshot"],fail=True)
        two=cli(exe,*cmd)
        assert two==dict(one,snapshot=two["snapshot"]) and not list(j.out.iterdir())
    print(TAG,"striped",one["observed_names"],1,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for opts in (EXT,EXTRA):
        with job(old or exe,bytes(32768),*opts) as ref:
            saved=state(ref)
            info=cli(exe,"query",*ref,COUNT,"--limit",4)
            assert not info["probe_matched"] and info["report_status"]=="partial"
            assert not info["observed_names"] and not info["gap_groups"] and saved==state(ref)
    print(TAG,"unmatched",2,flush=True)
    ext(exe,old)
    layout(exe)
    xfs(exe,old)

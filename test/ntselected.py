"""NT03c. Do not discard observed shared ranges when selecting a deleted file."""
from collections import Counter
from hashlib import sha256
import json
from pathlib import Path
import os
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from nthistory import PATH,body,captures,stream,view
from preview import Pair
from queryreports import audit
from restart import snapshot,compare
from trace_reads import audit as audit_reads,records,trace,complete_copy,CALL
from versions import versions
from xfsphases import require_lab

DRIVER=("--driver","ntfs")
WARNING="ntfs_mapping_before_selection"


def inspect(j,p,r,ids,expected,visible,want):
    claims={c["id"]:c for c in r["candidates"]}
    assert set(claims)==expected
    hidden=set(ids.values())-expected
    assert not any(x in str(r) for x in hidden)
    for cid,x in claims.items():
        assert x.get(WARNING)==("shared" if visible and cid in want else None)
    ref=j.ref(p)
    stats,events=audit(j.exe,ref,page=1)
    assert stats.get("ntfs_overlap_candidates",0)==len(want)
    assert not stats.get("ntfs_overlap_incomplete")
    assert {v["candidate_id"] for v in events if v.get("ntfs_shared_mapping")}==want
    page=cli(j.exe,"query",*ref,"--tree","--unplaced","--limit",32)
    assert not page.get("ntfs_overlap_incomplete")
    assert {v["candidate_id"] for v in page.get("targets",[]) if v.get("ntfs_shared_mapping")}==want
    pin=p["id"]+"@"+stats["snapshot"]
    for cid,x in claims.items():
        result=versions(j.exe,j.work,[pin],[],"--object",x["file"]["key"]["object"])
        assert not result.get("ntfs_overlap_incomplete")
        assert result.get("ntfs_overlap_candidates",0)==int(cid in want)
        item,=result["items"]
        assert item["candidate_id"]==cid and item.get("ntfs_shared_mapping",False)==(cid in want)
        assert not any(key in str(result) for key in hidden)
    for data in (stats,events,page):
        assert not any(cid in str(data) for cid in hidden)
    if r["receipts"]:
        receipts=cli(j.exe,"query",*ref,"--receipt-sha256",sha256(body(4)).hexdigest(),"--snapshot",stats["snapshot"])
        assert not receipts.get("ntfs_overlap_incomplete") and not receipts["checked_now"]
        assert {x["candidate_id"] for x in receipts["rows"] if x.get("ntfs_shared_mapping")}==want
        assert not any(cid in str(receipts) for cid in hidden)
    return claims


def run(exe,raw,old,recent,other,previous=False):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        j=Pair(exe,root,raw)
        at=raw.index(body(4))
        assert raw.count(body(4))==1
        n=len(body(4))
        metadata=[(0,at),(at+n,len(raw))]
        def execute(flags):
            p=j.plan(*DRIVER,*flags)
            fast="--list-only" in flags and "--save-index" not in flags
            with TemporaryDirectory(dir=root) as td:
                folder=Path(td)
                plan=folder/"plan.json"
                plan.write_text(json.dumps(p))
                result=trace(exe,folder,plan,p["id"],[j.src])
                assert result.returncode==0,result.stderr[:155]
                r=cli(exe,"query",*j.ref(p))
                assert json.loads(result.stdout)==r["summary"]
                lines=list(records(folder))
                total,calls=audit_reads(lines,metadata if fast else [(0,len(raw))],r["summary"]["read_bytes"],0 if fast else 1)
                spans=Counter()
                touches=0
                for line in lines:
                    size,pos,_=map(int,CALL.fullmatch(line).groups())
                    spans[pos,size]+=1
                    touches+=max(0,min(pos+size,at+n)-max(pos,at))
                if fast:assert touches==0
                if "--save-index" in flags:assert touches==n,(flags,touches,n)
                if "--report-only" in flags:
                    # The input fingerprint covers the volume once. A preview
                    # checks each selected body without delivering a file.
                    selected=sum(v in (old,recent) for v in flags) + sum(v in shared for v in flags)
                    assert touches==n*(1+selected),(flags,touches,n,selected)
            saved=snapshot(j.target) if j.target.exists() else {}
            reopened=j.run(p,"resume")
            compare(reopened,r)
            assert reopened["summary"].get("index_id")==r["summary"].get("index_id")
            if j.target.exists():assert snapshot(j.target)==saved
            return p,r,total,calls,spans

        p,full,total,calls,spans=execute(("--list-only","--save-index"))
        index=full["summary"]["index_id"]
        ids={int(x["file"]["key"]["object"]):x["id"] for x in full["candidates"]}
        assert {old,recent,other}<=ids.keys()
        shared={ids[old],ids[recent]}
        inspect(j,p,full,ids,set(ids.values()),False,shared)
        print("NT03c inventory",int(previous),len(ids),total,calls,flush=True)
        tally=[("inventory",None,"full",None,total,calls,spans)]
        for source in ("direct","index"):
            base=() if source=="direct" else ("--from-index",index)
            for key in (old,recent):
                for mode,flags in (
                    ("list" if not base else "report",("--list-only" if not base else "--report-only","--object",key)),
                    ("preview",("--report-only","--candidate",ids[key])),
                    ("copy",("--object",key)),
                    ("match",("--candidate",ids[key],"--match-sha256",sha256(body(4)).hexdigest())),
                    ("wrong",("--object",key,"--match-sha256",sha256(body(0)).hexdigest())),
                ):
                    delivery=mode in ("copy","match")
                    focused={ids[key]}
                    p,r,total,calls,spans=execute((*base,*flags))
                    claims=inspect(j,p,r,ids,focused,not previous,set() if previous else focused)
                    assert stream(j,p,r)[key][1]==([(0,body(4))] if delivery else [])
                    row=claims[ids[key]]
                    assert any(e["check"]=="historical ownership" and e["result"]=="unknown"
                               for e in row["file"]["evidence"])
                    normalized={k:v for k,v in row.items() if k!=WARNING}
                    tally.append((source,key,mode,normalized,total,calls,spans))
                    print("NT03c focus",int(previous),source,key,mode,int(delivery),total,calls,flush=True)
            for mode,flags,expected,want in (
                ("other",("--object",other),{ids[other]},set()),
                ("both",("--object",old,"--object",recent),shared,shared),
                ("all",("--object",old,"--object",recent,"--object",other),shared|{ids[other]},shared),
            ):
                p,r,total,calls,spans=execute((*base,"--list-only" if not base else "--report-only",*flags))
                claims=inspect(j,p,r,ids,expected,not previous,want)
                norm={cid:{k:v for k,v in row.items() if k!=WARNING} for cid,row in claims.items()}
                tally.append((source,None,mode,norm,total,calls,spans))
                print("NT03c control",int(previous),source,mode,len(expected),len(want),total,calls,flush=True)
        assert j.src.read_bytes()==raw
        return tally


def interrupted(exe,raw,key,worker):
    from restart import Job
    stages=("created","index-loaded","validated","published","receipt","done")
    with TemporaryDirectory() as td:
        root=Path(td)
        path=root/"input.img"
        path.write_bytes(raw)
        path.chmod(0o400)
        spec=dict(members=[dict(id="source",path=str(path))],target="source")
        control=None
        for stage in ("run",*stages):
            j=Job(exe,worker,root/stage,spec,DRIVER)
            base=j.plan("--list-only","--save-index")
            j.call("run",base)
            index=j.report(base)["summary"]["index_id"]
            p=j.plan("--from-index",index,"--object",key)
            if stage=="run":j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r=j.report(p)
            if control is None:control=r
            compare(r,control)
            x,=r["candidates"]
            assert x[WARNING]=="shared" and j.files(p,r)==[body(4)]
            saved=snapshot(j.out)
            j.call("resume",p)
            compare(j.report(p),r)
            assert snapshot(j.out)==saved
        assert path.read_bytes()==raw
    print("NT03c exits",len(stages),len(body(4)),flush=True)


def main(exe,prior):
    slots,data=captures()
    raw=view(data,5)
    del data
    args=raw,slots["0"][PATH],slots["4"][PATH],slots["0"]["project/small"]
    current=complete_copy(lambda:run(exe,*args))
    if worker:=os.getenv("DRE_RESTART_TEST"):
        interrupted(exe,raw,args[1],Path(worker).resolve())
        if prior:
            from ntboot import CURRENT_NTFS,versions as upgrade,new
            source,truth=new(512,4096)
            upgrade(exe,prior,source,truth,worker,previous_version="9")
            print("NT03c versions",9,CURRENT_NTFS,flush=True)
    if prior:
        earlier=complete_copy(lambda:run(prior,*args,previous=True))
        assert len(current)==len(earlier)==27
        for x,y in zip(current,earlier):
            assert x==y,(x[:3],x[-3:-1],y[-3:-1])
        print("NT03c identical",len(current),sum(v[-3] for v in current),sum(v[-2] for v in current),flush=True)


if __name__=="__main__":
    require_lab()
    assert len(sys.argv) in (2,3)
    main(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None)

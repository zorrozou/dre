"""CP02g. A separate ceiling on data written, including allocated zeros."""
from copy import deepcopy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from baseline import run_one
from copylimit import files,expected,baseline,CUT,WRITE,PART
from ext4 import kernel_image
from preview import Pair
from queryreports import audit,BODY,GZIP
from restart import Job,snapshot,encoded
from xfscases import FROZEN
from xfsphases import MIB,HISTORY,require_lab

DATA="--max-payload"
B=4096
END=5*MIB+37
TOTAL=MIB+3*B
FULL=b"A"*B+bytes(2*MIB-B)+b"C"*MIB+bytes(MIB)+b"D"*B+bytes(MIB+37-B)
CAP=3*MIB-2*B


def legacy(j,tools):
    if tools is None:return
    for tool,key in FROZEN.items():assert digest((tools/tool).read_bytes())==key
    for name,args in (("c",["xfsrecover","-q","-o","$OUT"]),
                      ("cap",["xfsrecover","-q","-o","$OUT","-M","1"]),
                      ("go",["xfsrecover-go","-out","$OUT"])):
        stats=run_one(j.src,name,[tools/args[0],*args[1:],"$INPUT"],{"original":FULL},
                      lambda rel:rel.startswith(("files/","partial/","raw/")))
        assert stats["exit"]==0
        output=j.root/name/"out"
        only,=[f for folder in ("files","partial","raw") for f in (output/folder).rglob("*") if f.is_file()]
        b=only.read_bytes()
        if name=="cap":
            assert not stats["confirmed"] and b==FULL[:CAP]+bytes(END-CAP) and b!=FULL
        else:assert b==FULL and set(stats["confirmed"])=={"original"}
        print("CP02g old",name,len(b),only.stat().st_blocks*512,b==FULL,flush=True)


def image(kind):
    data={}
    raw=kernel_image(kind,data)
    ordered=[(at,size) for at,_,size, unwritten in data["sparse"] if not unwritten]
    # Linux may split a written stretch into more than one physical run.
    spans=[]
    for at,n in ordered:
        if spans and at==sum(spans[-1]):spans[-1]=(spans[-1][0],spans[-1][1]+n)
        else:spans.append((at,n))
    assert spans==[(0,B),(MIB,B),(2*MIB,MIB),(4*MIB,B)]
    assert any(a<=3*MIB+131072 and a+n>=3*MIB+131072+B and u for a,p,n,u in data["sparse"])
    return raw,data["sparse"]


def one(j,opts,all_files,amount,n,written,logical=0):
    args=(*opts,CUT,DATA,amount)
    if logical:args+= (WRITE,logical)
    preview=j.plan(*args,"--report-only")
    before=j.run(preview)
    assert not before.get("receipts") and not (j.target/("job-"+preview["id"])).exists()
    p=j.plan(*args)
    assert "+payload-limit/1" in p["algorithm"]
    r=j.run(p)
    s=r["summary"]
    plan=s["copy_limit"]
    assert plan==before["summary"]["copy_limit"]
    assert plan["payload"]==dict(limit=amount,eligible=TOTAL,planned=written,omitted=TOTAL-written,planned_holes=n-written)
    assert plan["limit"]==logical and plan["eligible_bytes"]==END
    assert s["written"]==plan["planned_bytes"]==before["summary"]["preview"]["bytes"]==n
    assert plan["omitted_bytes"]==END-n
    assert s["status"]==("partial" if n<END else "completed")
    folder=j.target/("job-"+p["id"])
    got=files(folder,r)
    assert expected(all_files,n)==got
    (receipt,body),=got
    assert body==FULL[:n]
    assert receipt["file"].endswith(".limit.part")==bool(n<END)
    assert j.run(p,"resume")["receipts"]==r["receipts"]
    stamp=j.ref(p)
    stats,rows=audit(j.exe,stamp)
    assert stats["copy_limit"]==plan
    assert cli(j.exe,"verify","--plan",j.root/"run.json","--approve",p["id"],"--snapshot",stats["snapshot"])["total_bytes"]==n
    return (folder/receipt["file"]).stat().st_blocks*512


def run_images(exe,tools):
    for kind in ("ext4-payload","xfs-payload","xfs-payload-gone"):
        with TemporaryDirectory() as t:
            raw,runs=image(kind)
            j=Pair(exe,Path(t),raw)
            opts=("--driver",kind.split("-")[0],PART)
            opts+=HISTORY if kind.endswith("gone") else ("--include-live",)
            _,r,full=baseline(j,opts)
            assert [b for a,b in full]==[FULL]
            allocated=one(j,opts,full,MIB,CAP,MIB)
            whole=one(j,opts,full,TOTAL,END,TOTAL)
            print("CP02g sparse",kind,END,TOTAL,CAP,allocated,whole,flush=True)
            if kind=="ext4-payload":edges(j,opts,full,runs)
            if kind.endswith("gone"):legacy(j,tools)
            assert j.src.read_bytes()==raw


def edges(j,opts,full,runs):
    # A literal zero block is data. A hole at the quota boundary may
    # extend the prefix, but no subsequent data byte fits for free.
    for amount,n in ((1,1),(B,MIB),(B+1,MIB+1),(2*B,2*MIB),
                     (MIB+2*B,4*MIB),(TOTAL-1,4*MIB+B-1),(TOTAL+1,END)):
        one(j,opts,full,amount,n,min(amount,TOTAL))
    for logical,amount,n,used in ((B+33,TOTAL,B+33,B),
                                  (2*MIB+7,2*B,2*MIB,2*B),
                                  (END-1,TOTAL,END-1,TOTAL)):
        one(j,opts,full,amount,n,used,logical)
    print("CP02g edges 7 standalone and 3 combined",flush=True)
    for extra in ((),("--report-only",)):
        new=j.plan(*opts,CUT,DATA,31,"--save-index",*extra)
        index=j.run(new)["summary"]["index_id"]
        _,_,got=baseline(j,(*opts,"--from-index",index))
        assert got==full
        one(j,(*opts,"--from-index",index),full,2*B+89,2*MIB+89,2*B+89)
    initial=j.plan(*opts,"--list-only","--save-index")
    index=j.run(initial)["summary"]["index_id"]
    one(j,(*opts,"--from-index",index),full,2*B,2*MIB,2*B)
    print("CP02g index 3 origins and 5 replans",flush=True)
    # Take one full block out of the C run. The partial result may
    # contain several receipts. Count readable bytes independently.
    physical=next(p+2*MIB-a for a,p,n,u in runs if not u and a<=2*MIB<a+n)
    gap=(*opts,"--gap",f"{physical}:{B}")
    for extra in ((),("--join-fragments",)):
        args=(*gap,*extra)
        _,report,parts=baseline(j,args)
        assert b"".join(b for a,b in parts)==FULL[:2*MIB]+FULL[2*MIB+B:]
        for a,b in parts:
            pos=a["logical"]["offset"]
            assert b and (pos+len(b)<=2*MIB or pos>=2*MIB+B)
            assert b==FULL[pos:pos+len(b)]
        cap=2*B+13
        p=j.plan(*args,CUT,DATA,cap)
        r=j.run(p)
        got=files(j.target/("job-"+p["id"]),r)
        assert expected(parts,2*MIB+13)==got
        assert got[-1][0]["logical"]==dict(offset=2*MIB+B,length=13)
        summary=r["summary"]["copy_limit"]
        assert summary["payload"]==dict(limit=cap,eligible=TOTAL-B,planned=cap,omitted=TOTAL-B-cap,planned_holes=2*MIB-2*B)
        assert summary["planned_bytes"]==2*MIB+13 and summary["eligible_bytes"]==END-B
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        print("CP02g gap",bool(extra),len(parts),len(got),summary["cut_offset"],summary["cut_to"],flush=True)


def controls(exe):
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),(BODY+bytes(11))*4)
        invalid=((PART,DATA,1),(CUT,DATA,1),(CUT,DATA,0,PART),(CUT,DATA,-1,PART),
                 (CUT,DATA,2,PART,WRITE,-1),(CUT,DATA,1,PART,"--trim"),
                 (CUT,DATA,1,PART,"--list-only"),(CUT,DATA,1,PART,"--carve-raw-fragments"),
                 (CUT,DATA,1,PART,"--match-sha256",digest(BODY)),(PART,DATA,1,"--report-only"))
        for args in invalid:j.plan(*GZIP,*args,fail=True)
        amount=2*len(BODY)+13
        p=j.plan(*GZIP,PART,CUT,DATA,amount)
        changed=deepcopy(p)
        changed["request"]["budget"]["payload_bytes"]-=1
        j.run(changed,fail=True)
        j.run(p,grant=j.plan(*GZIP,PART,CUT,WRITE,amount)["id"],fail=True)
        assert not list(j.target.iterdir()) and not list(j.work.iterdir())
        r=j.run(p)
        folder=j.target/("job-"+p["id"])
        assert [b for _,b in files(folder,r)]==[BODY,BODY,BODY[:13]]
        before=snapshot(folder)
        path=j.work/("job-"+p["id"])/"state.json"
        saved=path.read_bytes()
        for i in range(11):
            state=json.loads(saved)["body"]
            plan=state["plan"]
            shape=state["report"]["summary"]["copy_limit"]
            data=shape["payload"]
            if i<5:data[("limit","eligible","planned","omitted","planned_holes")[i]]+=1
            if i==5:del shape["payload"]
            if i==6:plan["request"]["budget"]["payload_bytes"]-=1
            if i==7:plan["algorithm"]=plan["algorithm"].replace("+payload-limit/1","")
            if i==8:plan["request"]["budget"]["payload_bytes"]=-1
            if i==9:
                # Saturated logical cap. Both fields agree on an inflated
                # payload budget, and the resulting cut stays the same.
                plan["request"]["budget"]["write_bytes"]=shape["limit"]=amount
                plan["request"]["budget"]["payload_bytes"]=data["limit"]=amount+1
            if i==10:
                # A new plan cannot be turned into an old logical-only
                # plan by deleting both matching payload fields.
                del plan["request"]["budget"]["payload_bytes"],shape["payload"]
                plan["request"]["budget"]["write_bytes"]=shape["limit"]=amount
                plan["algorithm"]=plan["algorithm"].replace("+payload-limit/1","")
            blob=encoded(state)
            path.write_bytes(b'{"digest":"'+digest(blob).encode()+b'","body":'+blob+b'}')
            cli(exe,"query",*j.ref(p),"--stats",fail=True)
            j.run(p,"resume",fail=True)
            assert snapshot(folder)==before
        path.write_bytes(saved)
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        print("CP02g controls 10 invalid, 2 changed grants, 11 inconsistent states",flush=True)


def restart(exe,worker):
    from restart import compare
    with TemporaryDirectory() as td:
        root=Path(td)
        source=root/"source"
        source.write_bytes((BODY+bytes(17))*9)
        spec=dict(members=[dict(id="m",path=str(source))],target="m")
        for workers,stages in ((1,("copy-planned","reserved","writing","intent","published","receipt")),
                               (3,("batch-reserved","batch-writing","batch-ready","intent","published","receipt"))):
            args=(*GZIP,PART,CUT,DATA,5*len(BODY)+13)
            if workers>1:args+=("--jobs",workers)
            ref=None
            for at in ("direct",*stages):
                j=Job(exe,worker,root/(str(workers)+at),spec,args)
                p=j.plan()
                if ref is None:j.call("run",p)
                else:
                    j.stop(p,at,second=at!="copy-planned")
                    cli(exe,"query","--work",j.work,"--job",p["id"],"--stats")
                    j.call("resume",p)
                r=j.report(p)
                assert j.files(p,r)==[BODY]*5+[BODY[:13]]
                if ref is None:ref=r
                compare(r,ref)
                state=snapshot(j.output(p))
                j.call("resume",p)
                assert snapshot(j.output(p))==state
                assert j.report(p)["summary"]["copy_limit"]==ref["summary"]["copy_limit"]
            print("CP02g restart",workers,len(stages),2*len(stages),flush=True)


def verify_driver(j,driver,opts,full,report):
    obj={x["id"]:x for x in report["candidates"]}
    total=sum(len(b) for a,b in full)
    free=0
    for a,b in full:
        x=obj[a["candidate_id"]]
        pos=a["logical"]["offset"]-x.get("file",{}).get("fragment",{}).get("offset",0)
        assert 0<=pos<=pos+len(b)<=x["region"]["length"]
        for e in x["content"] or ():
            lo=max(pos,e["offset"])
            hi=min(pos+len(b),e["offset"]+e["length"])
            if lo<hi and e["state"]=="known_zero":
                assert b[lo-pos:hi-pos]==bytes(hi-lo)
                free+=hi-lo
    amount=max(1,total)
    p=j.plan(*opts,CUT,DATA,amount)
    j.call("run",p)
    got=j.report(p)
    assert files(j.output(p),got)==full
    planned=got["summary"]["copy_limit"]
    assert planned["payload"]==dict(limit=amount,eligible=total-free,planned=total-free,omitted=0,planned_holes=free)
    assert planned["planned_bytes"]==total and planned["planned_files"]==len(full)
    print("CP02g FS05",driver,len(full),total,total-free,free,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    run_images(exe,Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)
    controls(exe)
    if os.getenv("DRE_RESTART_TEST"):restart(exe,os.environ["DRE_RESTART_TEST"])

"""XF06f. Realtime preimages backed only by released inode chunks."""
from hashlib import sha256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from restart import Job,snapshot
from xfsdevices import create,listing,require_lab,seal_xlog,spec,trial,write_at
from xfslogspan import num,originals,records

MODE=("--method","released")
PART=(*MODE,"--allow-partial")


def numbers(r):
    return {int(c["file"]["key"]["object"]) for c in r.get("candidates") or []}


def historical(r,data,member="realtime",*,physical=False):
    assert len(data)==len(r["candidates"])==len(numbers(r))
    by_id={c["id"]:c for c in r["candidates"]}
    assert len(by_id)==len(data)
    results={}
    for rec,body in zip(r["receipts"],data,strict=True):
        c=by_id.pop(rec["candidate_id"])
        obj=c["file"]
        key=obj["key"]
        assert obj["status"]=="historical" and obj.get("require_partial")
        assert not obj.get("links") and key.get("generation") and key["snapshot"].startswith("physical-" if physical else "released-")
        assert c["grade"]=="partial" and c["disposition"]=="fragments"
        assert rec["file"].endswith(".part") and rec["logical"]==dict(offset=0,length=71047)
        assert rec["verified"] and rec["sha256"]==sha256(body).hexdigest()
        evidence={a["check"]:a["result"] for a in c["evidence"]}
        assert evidence["XFS physical inode" if physical else "XFS released chunks"]=="corroborated" and "metadata CRC32C" not in evidence
        assert evidence["historical ownership"]=="unknown" and evidence["mapping"]=="unknown"
        assert c["readable"]==obj["size"]==len(body)
        assert all(k["source_id"]==member and k["state"]=="data" for k in c["content"])
        results[c["id"]]=body
    assert not by_id
    return results


def controls(exe,root,doc,r,data):
    c=r["candidates"][-1]
    key=c["file"]["key"]["object"]
    value=data[c["id"]]
    for args in (MODE,(*PART,"--directory","rt"),(*PART,"--match-sha256",sha256(value).hexdigest())):
        report,got=trial(exe,root,doc,*args)
        assert not got and report["summary"]["written"]==0
    selected,got=trial(exe,root,doc,*PART,"--object",key)
    assert got==[value] and selected["candidates"]==[c]
    for missing in (spec(root,None),spec(root,None,rt="rt",missing_rt=True)):
        absent=listing(exe,root,missing,*MODE)
        assert not absent.get("candidates") and absent["summary"]["status"]=="partial"
    for bad in ("no-log","backup","truncated","current","v4","released","surviving-groups"):
        listing(exe,root,doc,*MODE,"--method",bad,invalid=True)
    print("XF06f partial grant, directory, digest, object, two absent members and seven method conflicts",flush=True)


def restart(exe,root,doc,r,data,member="realtime",*,options=PART,physical=False,tag=None,verify_all=None,selected=None):
    worker=os.getenv("DRE_RESTART_TEST")
    if not worker:return
    c=r["candidates"][-1]
    if selected is not None:
        c,=[row for row in r["candidates"] if int(row["file"]["key"]["object"])==selected]
    args=("--driver","xfs",*options)
    # Joining is an output option. List and seal the index first.
    j=Job(exe,worker,root/"index",doc,tuple(a for a in args if a!="--join-fragments"))
    p=j.plan("--list-only","--save-index")
    j.call("run",p)
    idx=j.report(p)["summary"]["index_id"]
    assert not list(j.out.iterdir())
    j.args=args
    q=j.plan("--from-index",idx,"--candidate",c["id"])
    j.call("run",q)
    assert j.files(q,j.report(q))==[data[c["id"]]]
    j.args=("--driver","xfs","--allow-partial")
    denied=j.plan("--from-index",idx)
    j.call("run",denied,fail=True)
    assert not j.output(denied).exists()
    for event in ("filesystem-batch","listing-batch","validated","intent","published"):
        all_files=event=="filesystem-batch"
        job=Job(exe,worker,root/event,doc,args if all_files else (*args,"--candidate",c["id"]))
        p=job.plan()
        stopped=job.stop(p,event)
        if all_files:
            stage,=stopped["filesystems"]
            assert stage["batches"]==1 and 0<stage["cursor"]<len(data) and not stopped.get("receipts")
        job.call("resume",p)
        report=job.report(p)
        got=job.files(p,report)
        if all_files:
            checked=verify_all(report,got) if verify_all else historical(report,got,member,physical=physical)
            assert checked==data and report["candidates"]==r["candidates"]
        else:
            assert got==[data[c["id"]]] and report["candidates"]==[c]
        state=snapshot(job.output(p))
        job.call("resume",p)
        assert state==snapshot(job.output(p))
    print(tag or ("XF04b" if physical else "XF06f" if member=="realtime" else "XF06g"), "cross-stage index refused, same stage reuse and five restarts including second cursor batch",flush=True)

def faults(exe,root,doc,objects,ordinary=False):
    path=root/"image"
    seq=list(records(root))
    target=min(objects)
    chunk=target&~63
    rest=objects-set(range(chunk,chunk+64))
    assert rest and len(objects)-len(rest)==64
    # Each selected item fits in one region in this fixture. Reverse
    # the first-word substitutions independently for each physical frame.
    found={}
    for pos,sector,raw,ops in seq:
        data=bytearray(raw[512:])
        for i in range(0,len(data),512):data[i:i+4]=raw[44+i//128:48+i//128]
        for _,flags,off in ops:
            if flags:continue
            at=off+12
            size=num(data,off+4)
            buf=data[at:at+size]
            if buf[:4]==bytes.fromhex("3f120100") and size==28 and num(buf,8)*8==chunk:
                found["create"]=(pos,raw,at)
            if buf[:6]==bytes.fromhex("3c1201000200") and size==36 and int.from_bytes(buf[8:16],"little")==chunk:
                found["cancel"]=(pos,raw,at)
            if buf[:4]==bytes.fromhex("3b120300") and size==56 and int.from_bytes(buf[16:24],"little")==target:
                found.setdefault("fork",(pos,raw,at))
    assert len(found)==3
    def check(name,off,keep):
        pos,raw,at=found[name]
        byte=at+off
        physical=512+byte if byte%512>=4 else 44+(byte//512)*4+byte%512
        altered=bytearray(raw)
        altered[physical]^=1
        seal_xlog(raw)(altered)
        try:
            write_at(path,pos,altered)
            after=listing(exe,root,doc,*MODE)
            assert numbers(after)==keep,(name,off,len(keep),len(numbers(after)))
        finally:
            write_at(path,pos,raw)
    check("create",0,rest)
    check("create",15,set())
    check("create",19,set())
    check("create",23,set())
    check("cancel",4,set())
    check("cancel",6,rest)  # 33 basic blocks overlap only this pair
    check("cancel",7,set()) # 288 lies outside the supported profile
    check("cancel",20,set())
    check("fork",4,set() if ordinary else objects-{target})
    check("fork",48,set() if ordinary else objects-{target})
    for index,offset in ((0,524),(-1,524)):
        pos,_,raw,_=seq[index]
        changed=bytearray(raw)
        changed[offset]^=1
        if index:seal_xlog(raw)(changed)
        try:
            write_at(path,pos,changed)
            assert not numbers(listing(exe,root,doc,*MODE))
        finally:
            write_at(path,pos,raw)
    assert numbers(listing(exe,root,doc,*MODE))==objects
    print("XF06g" if ordinary else "XF06f", "12 conflicting allocation, cancellation, fork and chain observations suppressed, neighbours checked",flush=True)


def check(exe):
    with TemporaryDirectory() as td:
        root=Path(td)
        create(root,"released")
        doc=spec(root,None,rt="rt")
        want=set(originals())
        ordinary,base=trial(exe,root,doc)
        assert len(base)==len(set(base)) and set(base)<want
        assert all(c["grade"]=="mapped" for c in ordinary["candidates"])
        r,extra=trial(exe,root,doc,*PART)
        print("XF06f supported slots",len(base),"released",len(extra),"bytes",sum(map(len,extra)),flush=True)
        assert set(base).isdisjoint(extra) and len(extra)==len(set(extra)) and set(extra)|set(base)==want
        assert r["filesystems"][0]["batches"]>=2
        by_id=historical(r,extra)
        combined,b=trial(exe,root,doc,"--method","standard",*PART)
        assert len(b)==len(want) and set(b)==want
        assert {c["id"] for c in combined["candidates"]}==set(by_id)|{c["id"] for c in ordinary["candidates"]}
        print("XF06f combined",len(b),sum(map(len,b)),"nonoverlapping originals, no name or whole-file promotion",flush=True)
        controls(exe,root,doc,r,by_id)
        restart(exe,root,doc,r,by_id)
        faults(exe,root,doc,numbers(r))


if __name__=="__main__":
    require_lab()
    check(Path(sys.argv[1]).resolve())

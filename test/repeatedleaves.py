"""Compare current ext4 extent leaves to an independent committed history."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import tool
from fragments import OPTIONS, PARTS, expected_parts
from historical import make, original, journal_leaves, BLOCK
from preview import Pair, digest, cli, PREVIEW
from restart import Job, snapshot
from trimcopies import old_files, check_files
from queryreports import audit

BOTH=(*OPTIONS,"--method","journal")
KEEP="--no-dedup"


def bodies(job,p,r):
    source=job.target/("job-"+p["id"])
    parts,whole={},[]
    for t in r.get("receipts") or []:
        b=(source/t["file"]).read_bytes()
        assert t["verified"] and digest(b)==t["sha256"] and t["logical"]["length"]==len(b)
        if t["file"].endswith(".part"):
            offset=t["logical"]["offset"]
            assert offset not in parts
            parts[offset]=b
        else:
            whole.append(b)
    return whole,parts


def reference(raw,truth,expected,leaves):
    suppressed=old_files(raw,"blend","journal")
    assert list(suppressed.values())==[truth]
    assert suppressed==old_files(raw,"blend-dedup","journal")
    kept=old_files(raw,"blend-all","journal")
    assert all(kept[k]==v for k,v in suppressed.items())
    extra={k:v for k,v in kept.items() if k not in suppressed}
    assert len(extra)==len(leaves)
    trimmed=old_files(raw,"blend-trim","journal")
    assert all(trimmed[k]==v for k,v in kept.items())
    assert len(trimmed)==len(kept)+len(leaves)
    for k,b in extra.items():
        assert k=="aggressive_"+str(int(k.split("_")[1])) and int(k.split("_")[1]) in leaves
        assert trimmed[k+".trimmed"]==b.strip(b"\0")
    # Compare only the original bytes, at their independently known offsets.
    for pos,data in expected.items():
        assert sum(b[pos:pos+len(data)]==data for b in extra.values())==1
    return sorted(map(len,extra.values()))


def exercise(exe,case,old):
    raw,number,size=make(case)
    truth=original(case)
    assert size==len(truth)
    leaves=journal_leaves(raw,number)
    expected=expected_parts(case,raw)
    kept={off:truth[off:off+len(b)] for off,b in expected.items()}
    assert all(expected[k].startswith(v) for k,v in kept.items())
    total=sum(map(len,kept.values()))
    tail=len(expected)*BLOCK-total
    assert tail==1915
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),raw)
        plan=j.plan(*BOTH,*PARTS)
        assert j.plan(*BOTH,*PARTS,"--dedup")==plan
        normal=j.run(plan)
        assert bodies(j,plan,normal)==([truth],{})
        progress=normal["filesystems"][0]
        assert progress["suppressed_fragments"]==len(leaves)
        assert progress["suppressed_bytes"]==total+tail
        p=j.plan(*BOTH,*PARTS,KEEP)
        assert p["id"]!=plan["id"] and "+keep-leaves/1" in p["algorithm"]
        j.run(p,grant=plan["id"],fail=True)
        r=j.run(p)
        assert bodies(j,p,r)==([truth],kept)
        progress=r["filesystems"][0]
        assert progress.get("suppressed_fragments",0)==0
        assert progress["suppressed_bytes"]==tail
        assert progress["repeated_fragments"]==len(leaves) and progress["repeated_bytes"]==total
        assert len(r["candidates"])==len(leaves)+1
        assert r["candidates"][0]==normal["candidates"][0]
        assert r["receipts"][0]==normal["receipts"][0]
        for x in r["candidates"][1:]:
            assert x["grade"]=="partial" and x["disposition"]=="fragments"
            page=int(x["file"]["key"]["object"].split("-")[-1])
            assert page in leaves
            block=raw[page*BLOCK:(page+1)*BLOCK]
            assert any(e["check"]=="extent leaf fingerprint" and digest(block) in e["reason"] for e in x["evidence"])
            assert any(e["check"]=="duplicate extent mapping" and e["result"]=="retained" for e in x["evidence"])
        s,rows=audit(exe,j.ref(p))
        assert s["by_driver"]["ext4"]["repeated_fragments"]==len(leaves)
        assert s["by_driver"]["ext4"]["repeated_bytes"]==total
        assert sum(a.get("repeated_bytes",0) for a in rows)==total
        assert sum(x["file"].get("repeated_bytes",0) for x in r["candidates"])==total
        assert s["whole"]==1 and sum(x["written"] for x in rows)==len(truth)+total
        before=snapshot(j.target/("job-"+p["id"]))
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        assert before==snapshot(j.target/("job-"+p["id"]))
        stats=j.run(j.plan(*BOTH,*PARTS,KEEP,PREVIEW))["summary"]["preview"]
        assert stats["fragments"]==len(kept) and stats["bytes"]==total+len(truth)
        only=j.plan(*BOTH,KEEP)
        assert bodies(j,only,j.run(only))==([truth],{})
        assert j.src.read_bytes()==raw
        if old:
            lengths=reference(raw,truth,kept,leaves)
            print("CP01c",case,"reference 4 modes, independent original plus additional leaf lengths",lengths,flush=True)
        print("CP01c",case,"whole",len(truth),"leaves",len(leaves),"parts",len(kept),"repeated",total,"beyond EOF",tail,flush=True)
        if case=="small":
            controls(j,truth,p,r,kept)
    if case=="small":
        limits(exe,raw,number,truth,kept,old)
        if os.environ.get("DRE_RESTART_TEST"):
            restart(exe,os.environ["DRE_RESTART_TEST"],raw,truth,kept)

def controls(j,truth,p,r,kept):
    for seq in (("--driver","xfs"),("--driver","ext4"),("--driver","ext4","--method","journal"),
                ("--driver","gzip"),(*BOTH,"--dedup")):
        j.plan(*seq,KEEP,fail=True)
    j.plan("--driver","gzip","--dedup",fail=True)
    f=r["candidates"][1]
    parent=r["candidates"][0]["id"]
    flags=(*BOTH,KEEP,*PARTS)
    for opt in [("--candidate",parent),("--match-sha256",digest(truth))]:
        q=j.plan(*flags,*opt)
        assert bodies(j,q,j.run(q))==([truth],{})
    q=j.plan(*flags,"--directory","unrelated")
    assert bodies(j,q,j.run(q))==([],{})
    q=j.plan(*flags,"--candidate",f["id"])
    assert bodies(j,q,j.run(q))==([],kept)
    q=j.plan(*flags,"--trim")
    inp,clipped=check_files(j.target/("job-"+q["id"]),j.run(q))
    assert inp==[truth,*kept.values()] and len(clipped)==len(inp)
    prev=j.plan(*BOTH,KEEP,"--list-only","--save-index")
    listing=j.run(prev)
    assert not listing.get("receipts") and len(listing["candidates"])==2
    assert all(x["grade"]=="listed" for x in listing["candidates"])
    extra=("--from-index",listing["summary"]["index_id"],"--candidate",f["id"])
    q=j.plan(*flags,*extra)
    assert bodies(j,q,j.run(q))==([],kept)
    j.run(j.plan(*BOTH,*PARTS,*extra),fail=True)
    j.run(j.plan(*flags,"--max-candidates",1),fail=True)
    base=j.plan(*BOTH,*PARTS,"--max-candidates",1)
    assert bodies(j,base,j.run(base))==([truth],{})
    path=j.work/("job-"+p["id"])/"state.json"
    snapshot0=path.read_bytes()
    for n in range(8):
        body=json.loads(snapshot0)["body"]
        x=body["report"]["filesystems"][0]
        if n==0:x["repeated_bytes"]=-1
        if n==1:x["repeated_fragments"]=0
        if n==2:x["repeated_fragments"]=3
        if n==3:body["plan"]["request"]["no_dedup"]=False
        if n==4:body["plan"]["request"]["methods"]=["ext4.journal"]
        if n==5:x["repeated_bytes"]+=1
        if n==6:body["report"]["candidates"][0]["file"]["repeated_bytes"]=2
        if n==7:body["report"]["candidates"][1]["file"]["repeated_bytes"]-=1
        b=json.dumps(body,separators=(",",":")).encode()
        path.write_bytes(b'{"digest":"'+digest(b).encode()+b'","body":'+b+b'}')
        cli(j.exe,"query",*j.ref(p),fail=True)
        j.run(p,"resume",fail=True)
    path.write_bytes(snapshot0)
    assert j.run(p,"resume")["receipts"]==r["receipts"]
    print("CP01c selection, digest, directory, trim, independent index, allowance, 6 invalid combinations and 8 altered records",flush=True)

def limits(exe,raw,number,truth,kept,old):
    page,=journal_leaves(raw,number)
    data=bytearray(raw)
    end=max(kept)
    last=kept[end]
    tail=raw.index(last)+len(last)
    assert tail%BLOCK==len(last)
    data[tail:tail+9]=b"after-eof"
    flags=(*BOTH,KEEP,*PARTS)
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),data)
        plan=j.plan(*flags)
        r=j.run(plan)
        assert bodies(j,plan,r)==([truth],kept)
        assert r["filesystems"][0]["suppressed_bytes"]==1915
        for rec in r["receipts"]:
            assert b"after-eof" not in (j.target/("job-"+plan["id"])/rec["file"]).read_bytes()
        if old:
            result=old_files(data,"blend","journal")
            assert truth in result.values()
            assert len(result)==2 and sum(b"after-eof" in b for b in result.values())==1
            print("CP01c legacy nonzero tail",len(result),"files, tail also present",sum(b"after-eof" in b for b in result.values()),flush=True)
    # A gap in the current leaf leaves the journal original usable.
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),raw)
        p=j.plan(*flags,"--gap",f"{page*BLOCK+22}:1")
        r=j.run(p)
        assert bodies(j,p,r)==([truth],{})
    # Alter unused page bytes without changing any extent. Page identity
    # and mapping overlap are distinct observations.
    data=bytearray(raw)
    data[(page+1)*BLOCK-12]^=1
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),data)
        p=j.plan(*flags)
        r=j.run(p)
        assert bodies(j,p,r)==([truth],kept)
        item=r["candidates"][1]
        assert any(a["check"]=="fragment history" and a["result"]=="unknown" for a in item["evidence"])
        assert any(a["check"]=="extent leaf fingerprint" and digest(data[page*BLOCK:(page+1)*BLOCK]) in a["reason"] for a in item["evidence"])
    # For an unowned leaf alone, keep rejecting a later claim, an
    # uninitialized run and declared missing media.
    first=min(kept)
    phys=raw.index(kept[first])
    assert phys%BLOCK==0
    for problem in ("allocated","unwritten","gap"):
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            data=bytearray(raw)
            opts=[]
            if problem=="allocated":
                scratch=root/"fixture"
                scratch.write_bytes(data)
                tool("debugfs","-w","-R",f"setb {phys//BLOCK}",scratch)
                data=scratch.read_bytes()
            elif problem=="unwritten":
                data[page*BLOCK+16:page*BLOCK+18]=(32769).to_bytes(2,"little")
            else:
                opts=["--gap",f"{phys}:{BLOCK}"]
            j=Pair(exe,root,data)
            baseline=j.plan(*OPTIONS,*PARTS,*opts)
            p=j.plan(*OPTIONS,*PARTS,KEEP,*opts)
            a=j.run(baseline)
            r=j.run(p)
            assert bodies(j,baseline,a)==bodies(j,p,r)
            full,got=bodies(j,p,r)
            assert not full and first not in got and len(got)==len(kept)-1
            assert all(got[k].startswith(b) for k,b in kept.items() if k!=first)
    print("CP01c nonzero EOF tail, gap in leaf, changed page fingerprint and 3 isolated extents",flush=True)


def restart(exe,worker,raw,truth,kept):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"src"
        src.write_bytes(raw)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        flags=(*BOTH,KEEP,*PARTS)
        stable=None
        for stage in ("direct","filesystem-batch","validated","published","receipt"):
            j=Job(exe,worker,root/stage,spec,flags)
            p=j.plan()
            if stage=="direct":
                j.call("run",p)
            else:
                j.stop(p,stage,second=stage in ("filesystem-batch","published","receipt"))
                j.call("resume",p)
            r=j.report(p)
            fields=[r["filesystems"],r["candidates"],r["receipts"]]
            if stable is None:stable=fields
            else:assert fields==stable
            assert j.files(p,r)==[truth,*kept.values()]
            original=snapshot(j.output(p))
            j.call("resume",p)
            assert snapshot(j.output(p))==original
        assert src.read_bytes()==raw
    print("CP01c 4 process exits, 18 exact deliveries, original offsets and progress retained",flush=True)

if __name__=="__main__":
    if (not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or
            os.getenv("DRE_PRIVATE_MOUNT")!="1"):
        raise SystemExit("unprivileged private lab only")
    for case in ("small","multi"):
        exercise(Path(sys.argv[1]).resolve(),case,"--reference" in sys.argv[2:])

"""Recover free extents corroborated by an allocated historical index page."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import tool
from extmeta import u32
from fragments import OPTIONS, PARTS, expected_parts
from historical import make, original, journal_leaves, BLOCK
from preview import Pair, digest, cli, PREVIEW
from repeatedleaves import bodies, BOTH, KEEP
from restart import Job, snapshot
from trimcopies import old_files

FLAG="--scan-allocated"
FLAGS=(*OPTIONS,FLAG,*PARTS)


def claim(raw,blocks):
    with TemporaryDirectory() as tmp:
        f=Path(tmp)/"source"
        f.write_bytes(raw)
        for b in blocks:tool("debugfs","-w","-R",f"setb {b}",f)
        data=f.read_bytes()
        bm=u32(data,BLOCK)*BLOCK
        for b in blocks:
            assert data[bm+b//8]&(1<<(b%8))
            assert data[b*BLOCK:(b+1)*BLOCK]==raw[b*BLOCK:(b+1)*BLOCK]
        return data


def exercise(exe,case,old):
    raw,number,size=make(case)
    truth=original(case)
    assert len(truth)==size
    leaves=journal_leaves(raw,number)
    expected=expected_parts(case,raw)
    data=claim(raw,leaves)
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),data)
        untrusted=j.plan(*OPTIONS,*PARTS)
        assert bodies(j,untrusted,j.run(untrusted))==([],{})
        p=j.plan(*FLAGS)
        assert "+allocated-leaves/1" in p["algorithm"]
        j.run(p,grant=untrusted["id"],fail=True)
        r=j.run(p)
        assert bodies(j,p,r)==([],expected)
        assert len(r["candidates"])==len(leaves)
        assert r["summary"]["written"]==sum(map(len,expected.values()))
        for x in r["candidates"]:
            assert x["disposition"]=="fragments" and x["grade"]=="partial"
            n=int(x["file"]["key"]["object"].split("-")[-1])
            assert n in leaves
            block=data[n*BLOCK:(n+1)*BLOCK]
            assert block==raw[leaves[n][-1]:leaves[n][-1]+BLOCK]
            assert any(t["check"]=="allocated extent page" and t["result"]=="corroborated" for t in x["evidence"])
            assert any(t["check"]=="extent leaf fingerprint" and digest(block) in t["reason"] for t in x["evidence"])
            assert all(y.get("physical",0)//BLOCK not in leaves for y in x["content"] or [])
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        q=j.plan(*OPTIONS,FLAG)
        assert bodies(j,q,j.run(q))==([],{})
        preview=j.run(j.plan(*FLAGS,PREVIEW))["summary"]["preview"]
        assert preview["fragments"]==len(expected) and preview["bytes"]==len(expected)*BLOCK
        q=j.plan(*BOTH,FLAG,*PARTS)
        assert bodies(j,q,j.run(q))==([truth],{})
        q=j.plan(*BOTH,FLAG,*PARTS,KEEP)
        kept={k:truth[k:k+len(v)] for k,v in expected.items()}
        a=j.run(q)
        assert bodies(j,q,a)==([truth],kept)
        assert a["filesystems"][0]["suppressed_bytes"]==1915
        assert j.src.read_bytes()==data
        print("CP01d",case,len(leaves),"verified historical pages",len(expected),"parts",len(expected)*BLOCK,"bytes; separate whole",len(truth),flush=True)
        if old:
            ref=old_files(data,"allocated","aggressive")
            previous=[ref["aggressive_"+str(no)] for no in leaves]
            for at,b in expected.items():
                assert sum(v[at:at+len(b)]==b for v in previous)==1
            print("CP01d",case,"frozen",len(ref),"reports,",len(previous),"directly comparable, all observed data positions exact",flush=True)
        if case=="small":
            controls(j,p,r,expected)
    if case=="small":
        negative(exe,data,leaves,expected)
        if os.environ.get("DRE_RESTART_TEST"):
            restart(exe,os.environ["DRE_RESTART_TEST"],data,expected)

def controls(j,p,r,expected):
    for args in (("--driver","ext4"),("--driver","ext4","--method","journal"),("--driver","xfs"),("--driver","gzip")):
        j.plan(*args,FLAG,fail=True)
    q=j.plan(*FLAGS,"--directory","missing")
    assert bodies(j,q,j.run(q))==([],{})
    q=j.plan(*FLAGS,"--match-sha256",digest(next(iter(expected.values()))))
    assert bodies(j,q,j.run(q))==([],{})
    listing=j.plan(*OPTIONS,FLAG,"--list-only","--save-index")
    item=j.run(listing)
    assert not item["receipts"] and len(item["candidates"])==1
    opts=("--from-index",item["summary"]["index_id"],"--candidate",r["candidates"][0]["id"])
    q=j.plan(*FLAGS,*opts)
    assert bodies(j,q,j.run(q))==([],expected)
    j.run(j.plan(*OPTIONS,*PARTS,*opts),fail=True)
    bad=j.plan(*FLAGS,"--max-read",1)
    j.run(bad,fail=True)
    assert not (j.target/("job-"+bad["id"])).exists()
    path=j.work/("job-"+p["id"])/"state.json"
    saved=path.read_bytes()
    for i in range(3):
        body=json.loads(saved)["body"]
        plan=body["plan"]
        if i==0:plan["request"]["scan_allocated"]=False
        if i==1:plan["request"]["methods"]=["ext4.journal"]
        if i==2:plan["algorithm"]=plan["algorithm"].replace("+allocated-leaves/1","")
        b=json.dumps(body,separators=(",",":")).encode()
        path.write_bytes(b'{"digest":"'+digest(b).encode()+b'","body":'+b+b'}')
        cli(j.exe,"query",*j.ref(p),fail=True)
        j.run(p,"resume",fail=True)
    path.write_bytes(saved)
    assert j.run(p,"resume")["receipts"]==r["receipts"]
    print("CP01d directory, digest, bound index, budget, 4 invalid methods and 3 mismatched checkpoints",flush=True)


def negative(exe,data,leaves,expected):
    page,=leaves
    journal=leaves[page][-1]
    first=min(expected)
    address=data.index(expected[first])
    assert address%BLOCK==0
    for mode in ("current","page-gap","history-gap","bitmap","relocated","unavailable","occupied","data-gap"):
        image=bytearray(data)
        extra=[]
        if mode=="current":
            image[(page+1)*BLOCK-12]^=1
        if mode=="page-gap":
            extra=["--gap",f"{page*BLOCK+30}:1"]
        if mode=="history-gap":
            extra=["--gap",f"{journal+30}:1"]
        if mode=="bitmap":
            extra=["--gap",f"{u32(data,BLOCK)*BLOCK+10}:1"]
        if mode=="relocated":
            other=len(data)//BLOCK-75
            image[other*BLOCK:(other+1)*BLOCK]=image[page*BLOCK:(page+1)*BLOCK]
            image[page*BLOCK:(page+1)*BLOCK]=bytes(BLOCK)
            image=claim(image,[other])
        if mode=="unavailable":
            offset=image.index(bytes.fromhex("c03b399800000004"))
            image[offset+252]^=1
        if mode=="occupied":image=claim(image,[address//BLOCK])
        if mode=="data-gap":extra=["--gap",f"{address}:{BLOCK}"]
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),image)
            q=j.plan(*FLAGS,*extra)
            r=j.run(q)
            assert j.src.read_bytes()==image
            want={k:v for k,v in expected.items() if k!=first} if mode in ("occupied","data-gap") else {}
            whole,parts=bodies(j,q,r)
            assert whole==[] and parts==want,(mode,len(parts),len(want))
    print("CP01d 6 invalid page/history cases withheld and 2 target losses isolated to one extent",flush=True)

def restart(exe,worker,image,expected):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"src"
        src.write_bytes(image)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        baseline=None
        for stage in ("direct","filesystem-batch","validated","intent","published"):
            j=Job(exe,worker,root/stage,spec,FLAGS)
            p=j.plan()
            if baseline is None:
                j.call("run",p)
            else:
                j.stop(p,stage,second=stage=="filesystem-batch")
                j.call("resume",p)
            r=j.report(p)
            stable=[r["filesystems"],r["candidates"],r["receipts"]]
            if baseline is None:baseline=stable
            else:assert stable==baseline
            got={t["logical"]["offset"]:b for t,b in zip(r["receipts"],j.files(p,r),strict=True)}
            assert got==expected
            seen=snapshot(j.output(p))
            j.call("resume",p)
            assert seen==snapshot(j.output(p))
    print("CP01d 4 real exits and 17 pieces reproduced",flush=True)

if __name__=="__main__":
    if (not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or
            os.getenv("DRE_PRIVATE_MOUNT")!="1"):
        raise SystemExit("unprivileged private lab only")
    for case in ("small","multi"):
        exercise(Path(sys.argv[1]).resolve(),case,"--reference" in sys.argv[2:])

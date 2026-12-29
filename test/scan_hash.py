"""PF01h. Compare signature discovery with and without a separate scan."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from discovery_index import stable
from picture_index import bundle
from preview import Pair
from restart import Job,compare,encoded,snapshot
from large_image import payload,full,G,M

FLAG="--scan-with-hash"
GZ=("--driver","gzip")


def same(a,b):
    compare(a,b)
    p,q=a["summary"],b["summary"]
    for field in ("scanned","unscanned","gaps","status","withheld","written","digest_checks",
                  "digest_matches","preview","unmatched_sha256","outer_verified_ranges","scan_progress"):
        assert p.get(field)==q.get(field),(field,p.get(field),q.get(field))
    assert p["read_bytes"]>=q["read_bytes"]
    return p["read_bytes"]-q["read_bytes"]


def modes(exe):
    from customrules import definition,FRAME,FIXED,MASK,END,HEAD,TAIL
    from io import BytesIO
    from zipfile import ZipFile
    photo=bundle("<",3)
    sample=payload(3)
    total=0
    for key in ("plain","empty","window","footer","offset","mask","gap","partial","end",
                "multi","parallel","slice","partition","preview","digest","name","outer"):
        with TemporaryDirectory() as td:
            root=Path(td)
            raw=bytes(127)+photo+bytes(3000)
            expected=4
            flags=["--driver","jpeg"]
            if key=="empty":
                raw=bytes(127)
                expected=0
            if key=="window":
                raw=bytes(13)+photo+bytes(12)
                flags+=["--window",1]
            if key in ("footer","offset","mask"):
                rule={"footer":END,"offset":FIXED,"mask":MASK}[key]
                raw=bytes(47)+(HEAD+b"content"+TAIL if key=="footer" else FRAME)+bytes(9)
                flags=["--rule",definition(root,rule),"--allow-partial","--window",3]
                expected=1
            if key=="gap":
                flags+=["--gap","0:21","--gap","22:35","--gap",f"{len(raw)-1}:1"]
            if key=="partial":
                flags+=["--gap","219:2","--allow-partial"]
                expected=2
            if key=="end":
                flags=[*GZ,"--window",2]
                raw=bytes(125)+sample
                expected=1
            if key in ("multi","parallel"):
                buf=BytesIO()
                with ZipFile(buf,"w") as z:
                    z.writestr("demo.txt",b"deterministic file bytes")
                mid=buf.getvalue()
                raw=bytes(M-1)+sample+bytes(3*M+1-len(sample)-2)+photo+bytes(65536)+mid
                flags+=["--driver","gzip","--driver","zip"]
                expected=6
                if key=="parallel":
                    flags+=["--scan-workers",4]
            if key=="slice":
                raw=photo+raw+photo
                flags+=["--read",f"{len(photo)+13}:{len(raw)-len(photo)*2-13}"]
            if key=="partition":
                from partitions import make_table,MIB
                disk,parts=make_table(512,"gpt","start=4096,size=4096,type=linux\n",size=6*MIB)
                at=parts[0]["start"]*512
                disk[at:at+len(raw)]=raw
                raw=disk
                flags+=["--partition",1]
            if key=="preview":
                flags.append("--report-only")
                expected=0
            if key=="digest":
                flags+=["--match-sha256",digest(photo)]
                expected=1
            if key=="name":
                flags=[*GZ,"--window",5]
                raw=sample+b"\0"+sample
                expected=2
            if key=="outer":
                flags+=["--outer-only"]
                expected=1
            j=Pair(exe,root,raw)
            ref=j.run(j.plan(*flags))
            p=j.plan(*flags,FLAG,"--save-index")
            assert p["request"]["scan_with_hash"] and "+scan-with-hash/1" in p["algorithm"]
            r=j.run(p)
            saved=same(ref,r)
            s=r["summary"]
            readable=s["scanned"]-sum(x["length"] for x in s.get("gaps",[]))
            assert saved>=readable,(key,saved,readable)
            assert s["delivered"]==expected,(key,s["delivered"],expected)
            total+=s["delivered"]
            compare(r,j.run(p,"resume"))
            q=j.plan(*flags,"--from-index",s["index_id"])
            cached=j.run(q)
            compare(ref,cached)
            compare(cached,j.run(q,"resume"))
            assert j.src.read_bytes()==raw
            print("PF01h mode",key,s["delivered"],saved,readable,flush=True)
    print("PF01h modes",17,total,flush=True)


def limits(exe):
    sample=payload(7)
    raw=bytes(4*M-1)+sample+bytes(4*M)+sample
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),raw)
        refused=[["--driver",name] for name in ("ext4","xfs","ntfs")]
        refused+=[["--driver","text","--scan-workers",2],[*GZ,"--blocksize",4096,"--scan-block",1],
                  [*GZ,"--max-scan-seconds",4],[*GZ,"--carve-raw-fragments"],
                  [*GZ,"--member-sha256","data="+digest(raw)],[*GZ,"--list-only"]]
        for args in refused:
            j.plan(FLAG,*args,fail=True)
        p=j.plan(*GZ,FLAG,"--save-index")
        j.run(p,grant="0"*64,fail=True)
        assert not snapshot(j.work) and not snapshot(j.target)
        r=j.run(p)
        k=r["summary"]["index_id"]
        j.plan(FLAG,*GZ,"--from-index",k,fail=True)
        used=r["summary"]["read_bytes"]
        assert len(raw)<used<len(raw)+M
        for spare in (0,1):
            right=j.plan(*GZ,FLAG,"--max-read",used+spare)
            same(r,j.run(right))
        for flag,n,count in (([],used,0),([FLAG],used-1,1)):
            wrong=j.plan(*GZ,*flag,"--max-read",n)
            j.run(wrong,fail=True)
            d=cli(exe,"diagnose",*j.ref(wrong))
            assert d["stop_code"]=="read_bytes" and d["read_bytes"]==n and d["output_files"]==count,d
        miss=j.plan(*GZ,FLAG,"--max-read",len(raw)-1)
        out=snapshot(j.target)
        j.run(miss,fail=True)
        assert snapshot(j.target)==out
        assert j.src.read_bytes()==raw
        print("PF01h limits",len(refused)+1,used,len(raw),2,3,flush=True)
    for workers in (1,4):
        with TemporaryDirectory() as td:
            # Five signatures exceed the four markers allowed to a
            # one-candidate plan. Still account for the complete source.
            raw=sample*5+bytes(2*M)
            j=Pair(exe,Path(td),raw)
            p=j.plan(*GZ,FLAG,"--save-index","--max-candidates",1,"--scan-workers",workers)
            j.run(p,fail=True)
            d=cli(exe,"diagnose",*j.ref(p))
            assert d["stop_code"]=="markers" and d["read_bytes"]==len(raw),d
            assert d["unscanned"]==len(raw) and not d["output_files"] and not snapshot(j.target)
            assert not j.run(p,"resume",fail=True)
            after=cli(exe,"diagnose",*j.ref(p))
            assert after["read_bytes"]==2*len(raw) and after["stop_code"]=="markers"
            print("PF01h marker-limit",workers,len(raw),after["read_bytes"],flush=True)


def exits(exe):
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    body=bundle("<",5)
    with TemporaryDirectory() as td:
        root=Path(td)
        path=root/"source"
        data=bytes(4*M-2)+(body+b"!")*17
        path.write_bytes(data)
        path.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(path))],target="m")
        args=("--driver","jpeg","--scan-workers",3,"--outer-only")
        base=Job(exe,worker,root/"base",spec,args)
        old=base.plan()
        base.call("run",old)
        ref=base.report(old)
        assert base.files(old,ref)==[body]*17
        stages=("created","batch","validation-batch","validated","published","receipt","index-ready","done")
        for stage in stages:
            j=Job(exe,worker,root/stage,spec,args)
            p=j.plan(FLAG,"--save-index")
            before=j.stop(p,stage,second=stage=="validation-batch")
            if stage=="created":
                assert before["summary"]["unscanned"]==len(data) and not before.get("candidates")
            if stage=="batch":
                assert before["summary"]["scanned"]==len(data) and not before.get("candidates")
            j.call("resume",p)
            got=j.report(p)
            compare(got,ref)
            assert j.files(p,got)==[body]*17
            original=snapshot(j.output(p))
            j.call("resume",p)
            stable(got,j.report(p),len(data))
            assert snapshot(j.output(p))==original
            q=j.plan("--from-index",got["summary"]["index_id"])
            j.call("run",q)
            compare(ref,j.report(q))
            assert j.files(q,j.report(q))==[body]*17
            print("PF01h exit",stage,len(original),flush=True)
        assert path.read_bytes()==data


def archives(exe):
    from streams import framed_inputs
    from binary import arguments
    suites,inputs,data,want=framed_inputs()
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),data)
        opts=arguments(sorted(suites))
        ref=j.run(j.plan(*opts))
        origins=sorted(map(digest,inputs.values()))
        for workers in (1,3):
            p=j.plan(*opts,FLAG,"--scan-workers",workers)
            r=j.run(p)
            saved=same(ref,r)
            assert saved>=len(data)
            found={(x["region"]["offset"],x["region"]["length"],x["driver"]) for x in r["candidates"]}
            assert found==want and len(r["receipts"])==len(r["candidates"])==len(want)==270
            assert all(x["grade"] in ("verified","structured") for x in r["candidates"])
            path=j.target/("job-"+p["id"])
            assert sorted(digest((path/b["file"]).read_bytes()) for b in r["receipts"])==origins
            assert sorted(b["sha256"] for b in r["receipts"] if b["verified"])==origins
            compare(r,j.run(p,"resume"))
            print("PF01h archive",workers,len(suites),len(data),len(found),r["summary"]["written"],saved,flush=True)


def blocks(exe):
    from textsamples import layout,examples
    plain,pieces=layout(4096,"first")
    body=examples()["T002"].ljust(4096,b"\0")
    for mode in ("text","mixed","gap","sizes","grades"):
        raw=bytes(4*M-4096)+body*3+plain+payload(4)
        flags=["--driver","text","--allow-partial"]
        if mode!="text":
            flags+=["--driver","gzip","--scan-workers",2]
        if mode=="gap":
            flags+=["--gap",f"{4*M+11}:1"]
        if mode=="sizes":
            flags+=["--min-size",512,"--max-size",4096]
        if mode=="grades":
            flags+=["--min-grade","verified"]
        with TemporaryDirectory() as td:
            j=Pair(exe,Path(td),raw)
            ref=j.run(j.plan(*flags))
            p=j.plan(*flags,FLAG,"--save-index")
            got=j.run(p)
            saved=same(ref,got)
            assert saved>=len(raw)-(mode=="gap")
            assert got["summary"]["delivered"]>0
            if mode=="text":
                assert any(x["region"]["offset"]<4*M<x["region"]["offset"]+x["region"]["length"] for x in got["candidates"])
            compare(got,j.run(p,"resume"))
            q=j.plan(*flags,"--from-index",got["summary"]["index_id"])
            compare(ref,j.run(q))
            print("PF01h block",mode,len(got["candidates"]),got["summary"]["delivered"],saved,flush=True)


def recheck(exe):
    from textsamples import examples
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    raw=examples()["T002"].ljust(4096,b"\0")*3+bytes(4096)+payload(7)+bytes(4096)
    with TemporaryDirectory() as td:
        root=Path(td)
        path=root/"source"
        path.write_bytes(raw)
        path.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(path))],target="m")
        j=Job(exe,worker,root/"job",spec,(*GZ,"--driver","text","--allow-partial","--gap","14444:1",FLAG))
        p=j.plan("--save-index")
        j.stop(p,"batch")
        record=j.work/("job-"+p["id"])/"state.json"
        original=record.read_bytes()
        changed=0
        for case in ("name","length","offset","run","kind","count","gap","cursor"):
            env=json.loads(original)
            b=env["body"]
            markers=b["markers"]
            item={x["name"]:x for x in markers["groups"]}
            if case=="name":item["gzip"]["name"]="jpeg"
            if case=="length":item["gzip"]["headers"]=[]
            if case=="offset":item["gzip"]["headers"][0]+=1
            if case=="run":item["text"]["runs"][0]["end"]-=4096
            if case=="kind":item["text"]["runs"][0]["kind"]="different"
            if case=="count":item["text"]["headers"].append(16384)
            if case=="gap":markers["gaps"][0]["length"]+=1
            if case=="cursor":b["cursor"]-=1
            env["digest"]=digest(encoded(b))
            modified=encoded(env)
            assert modified!=original
            record.write_bytes(modified)
            j.call("resume",p,fail=True)
            assert record.read_bytes()==modified and not snapshot(j.out)
            changed+=1
        record.write_bytes(original)
        j.call("resume",p)
        got=j.report(p)
        bodies=j.files(p,got)
        assert payload(7) in bodies
        saved=j.preserve(p)
        path.chmod(0o600)
        path.write_bytes(b"!"+raw[1:])
        path.chmod(0o400)
        j.call("resume",p,fail=True)
        assert j.preserve(p)==saved
        print("PF01h recheck",changed,1,len(bodies),flush=True)


def exercise(exe,prior=None):
    size=4*G+513
    before=full(prior or exe,size,tag="PF01h-baseline")
    now=full(exe,size,scan_with_hash=True)
    assert before[1:]==now[1:] and before[0]-now[0]>=size
    print("PF01h pair",before[0],now[0],before[0]-now[0],flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    exe=Path(sys.argv[1]).resolve()
    modes(exe)
    limits(exe)
    archives(exe)
    blocks(exe)
    if os.getenv("DRE_RESTART_TEST"):
        exits(exe)
        recheck(exe)
    exercise(exe,Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)

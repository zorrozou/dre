"""FC09i. Independently verify marker reuse, delivery and coverage."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from picture_index import bundle,frames
from preview import Pair
from restart import Job,compare,encoded,snapshot


def verify(ref,cached,expected):
    a,b=ref["summary"],cached["summary"]
    compare(cached,ref)
    for field in ("scanned","unscanned","status","gaps","digest_checks","digest_matches","preview",
                  "carve_selection","unmatched_sha256","scan_progress","written"):
        assert a.get(field)==b.get(field),field
    assert b["reused_discovery_bytes"]==b["scanned"]
    # Discovery coverage includes intentional gaps. Physical reads do not.
    lo=b.get("carve_selection",{}).get("discovery",{}).get("offset",0)
    hi=lo+b["scanned"]
    missing=sum(max(0,min(g["offset"]+g["length"],hi)-max(g["offset"],lo)) for g in b.get("gaps",[]))
    assert a["read_bytes"]-b["read_bytes"]>=b["scanned"]-missing,(a,b,missing)
    assert b["reused_index"]==expected and "index_id" not in b


def basic(exe,prior):
    a=bundle("<",5)
    data=bytes((4<<20)-2)+a+bytes((4<<20)-4096)
    with TemporaryDirectory() as td:
        root=Path(td)
        j=Pair(exe,root,data)
        flags=["--driver","jpeg"]
        if prior:
            (root/"before").mkdir()
            old=Pair(prior,root/"before",data)
            old.plan(*flags,"--save-index","--report-only",fail=True)
            ref=old.run(old.plan(*flags))
        controls=[]
        for preview in (False,True):
            p=j.plan(*flags,"--save-index",*(["--report-only"] if preview else []))
            assert "+carveindex/1" in p["algorithm"]
            produced=j.run(p)
            key=produced["summary"]["index_id"]
            if prior and not preview:
                compare(produced,ref)
            for i,opts in enumerate(([],["--report-only"],["--outer-only"],["--match-sha256",digest(a)],
                                     ["--outer-only","--match-sha256",digest(frames(a)[0])])):
                direct=j.plan(*flags,*opts)
                if not preview:
                    fresh=j.run(direct)
                    controls.append(fresh)
                q=j.plan(*flags,"--from-index",key,*opts)
                recheck=j.run(q)
                verify(controls[i],recheck,key)
                s=recheck["summary"]
                assert s["reused_discovery_bytes"]==len(data) and s["reused_markers"]==5
                assert s["delivered"]==[6,0,1,1,1][i]
                if i==4:
                    assert recheck["receipts"][0]["sha256"]==digest(frames(a)[0])
                print("FC09i repeated",int(preview),i,controls[i]["summary"]["read_bytes"],s["read_bytes"],
                      s["reused_discovery_bytes"],s["delivered"],flush=True)
                compare(j.run(q,"resume"),recheck)
            compare(j.run(p,"resume"),produced)
        assert j.src.read_bytes()==data


def modes(exe):
    from customrules import definition,FIXED,FRAME
    a=bundle(">",3)
    for key in ("plain","none","limited","gap","partial","text","template","zip","parallel","timed","partition","limited-gap","slice"):
        with TemporaryDirectory() as td:
            root=Path(td)
            flags=["--driver","jpeg"]
            data=a
            if key=="none":
                data=bytes(len(a))
            if key=="text":
                from textsamples import examples
                data=examples()["T002"].ljust(4096,b"\0")*3
                flags=["--driver","text","--allow-partial"]
            if key=="template":
                flags=["--rule",definition(root,FIXED),"--allow-partial"]
                data=FRAME
            if key=="zip":
                from zipfile import ZipFile
                from io import BytesIO
                s=BytesIO()
                with ZipFile(s,"w") as z:
                    z.writestr("demo.txt",b"story")
                data=s.getvalue()
                flags=["--driver","zip","--driver","jpeg"]
            raw=bytes(4096)+data+bytes(8192)
            if key=="slice":
                flags+=["--read",f"411:{len(raw)-513}"]
            if key=="partition":
                from partitions import make_table,MIB
                disk,parts=make_table(512,"gpt","start=4096,size=4096,type=linux\n",size=6*MIB)
                at=parts[0]["start"]*512
                disk[at:at+len(raw)]=raw
                raw=disk
                flags+=["--partition",1]
            if key=="limited-gap":
                flags+=["--gap","75:113","--gap","7800:700"]
            if key in ("limited","limited-gap"):
                flags+=["--blocksize",4096,"--scan-block",1]
            if key=="gap":
                flags+=["--gap","12289:71"]
            if key=="partial":
                flags+=["--gap","4139:1","--allow-partial"]
            if key=="parallel":
                flags+=["--scan-workers",3]
            if key=="timed":
                flags+=["--max-scan-seconds",30]
            job=Pair(exe,root,raw)
            p=job.plan(*flags,"--save-index","--report-only")
            r=job.run(p)
            k=r["summary"]["index_id"]
            fresh=job.run(job.plan(*flags))
            q=job.plan(*flags,"--from-index",k)
            got=job.run(q)
            again=job.run(q,"resume")
            for v in (got,again):
                for f in ("candidates","receipts"):
                    assert v.get(f)==fresh.get(f),key
                assert v["summary"]["reused_index"]==k
            verify(fresh,got,k)
            assert (key=="none")== (not got["receipts"]),key
            if key in ("text","template","zip"):
                assert [v["sha256"] for v in got["receipts"]]==[digest(data)],key
            if key=="partition":
                assert got["summary"]["reused_discovery_bytes"]==2*MIB
            print("FC09i mode",key,got["summary"].get("reused_markers",0),got["summary"]["reused_discovery_bytes"],len(got["receipts"] or []),fresh["summary"]["read_bytes"]-got["summary"]["read_bytes"],flush=True)


def scope(exe):
    from customrules import definition,FIXED,FRAME
    a=bundle("<",2)
    raw=bytes(4096)+a+FRAME+bytes(8192)
    with TemporaryDirectory() as td:
        root=Path(td)
        j=Pair(exe,root,raw)
        jpeg=["--driver","jpeg"]
        p=j.plan(*jpeg,"--report-only","--save-index")
        r=j.run(p)
        key=r["summary"]["index_id"]
        take=["--from-index",key]
        for other in (["--directory","docs"],["--list-only"],
                      ["--object","4"],["--candidate","junk"],["--save-index"]):
            j.plan(*jpeg,*take,*other,fail=True)
        def denied(*args):
            opt=j.plan(*args)
            j.run(opt,fail=True)
            assert not (j.target/("job-"+opt["id"])).exists()
        for extra in (["--read",f"1:{len(raw)-1}"],["--gap","8192:17"],["--max-candidates",2],
                      ["--max-read",len(raw)-1],["--max-record",4096],["--max-expanded",4096],
                      ["--blocksize",4096,"--scan-block",1],["--driver","png"]):
            denied(*jpeg,*take,*extra)
        denied(*jpeg,"--from-index",key[:-1]+("0" if key[-1]!="0" else "1"))
        # Mixed plans are now valid. A standalone producer still cannot
        # supply one. Check this at admission with the other scope changes.
        denied(*jpeg,"--driver","ext4",*take)
        denied("--driver","ext4",*take)
        rule=definition(root,FIXED)
        saved=j.run(j.plan("--rule",rule,"--report-only","--save-index"))
        definition(root,dict(FIXED,fixed_bytes=31))
        denied("--rule",rule,"--from-index",saved["summary"]["index_id"])
        assert j.src.read_bytes()==raw
        s=j.src.stat()
        j.src.chmod(0o600)
        j.src.write_bytes(raw[:-1]+b"!")
        j.src.chmod(0o400)
        os.utime(j.src,ns=(s.st_atime_ns,s.st_mtime_ns))
        denied(*jpeg,*take)
        assert cli(exe,"query",*j.ref(p))==r
        print("FC09i scopes",5,13,flush=True)


def records(exe):
    raw=bytes(79)+bundle("<",3)+bytes(1272)
    args=["--driver","jpeg","--gap","1321:73"]
    with TemporaryDirectory() as td:
        root=Path(td)
        j=Pair(exe,root,raw)
        producer=j.plan(*args,"--report-only","--save-index")
        source=j.run(producer)
        use=["--from-index",source["summary"]["index_id"]]
        request=j.plan(*args,*use,"--outer-only")
        cached=j.run(request)
        out=snapshot(j.target)
        stats=cli(exe,"query",*j.ref(request),"--stats")
        for field in ("reused_discovery_bytes","reused_markers","read_bytes","scanned"):
            assert stats[field]==cached["summary"][field]
        total=0
        for p in (producer,request):
            path=j.work/("job-"+p["id"])/"state.json"
            original=path.read_bytes()
            envelope=json.loads(original)
            assert envelope["digest"]==digest(encoded(envelope["body"]))
            for what in ("position","groups","markers","length","key","checked","gap","gaps","cursor","scope","count","version"):
                w=json.loads(original)
                b=w["body"]
                g=b["markers"]["groups"][0]
                s=b["report"]["summary"]
                if what=="position": g["headers"][0]+=1
                if what=="groups": g["name"]="other"
                if what=="markers": g["headers"].pop()
                if what=="length": s["reused_discovery_bytes"]=1
                if what=="key":
                    k="index_id" if p is producer else "reused_index"
                    s[k]=s[k][:65]+"1"*64
                if what=="checked": b["checked"]-=1
                if what=="gap": b["markers"]["gaps"][0]["length"]-=1
                if what=="gaps": s["gaps"][0]["offset"]+=1
                if what=="cursor": b["cursor"]-=1
                if what=="scope": b["plan"]["request"]["read"]["length"]-=1
                if what=="count": s["reused_markers"]=100
                if what=="version": b["source_digest"]="f"*64
                w["digest"]=digest(encoded(b))
                altered=encoded(w)
                assert altered!=original
                path.write_bytes(altered)
                cli(exe,"query",*j.ref(p),fail=True)
                cli(exe,"query",*j.ref(p),"--stats",fail=True)
                j.run(request,"resume",fail=True)
                assert path.read_bytes()==altered and snapshot(j.target)==out
                path.write_bytes(original)
                total+=1
            compare(j.run(request,"resume"),cached)
        assert total==24 and snapshot(j.target)==out
        print("FC09i records",total,len(out),flush=True)


def stable(before,after,size):
    # Resume always re-fingerprints the authorized source, even if done.
    # No new validation or export work is permitted in a completed job.
    assert after["summary"]["read_bytes"]==before["summary"]["read_bytes"]+size
    after["summary"]["read_bytes"]=before["summary"]["read_bytes"]
    assert after==before


def many(exe):
    # Counters cover markers and evaluated alternatives, including
    # candidates withheld by a size filter. Test both limits separately.
    a=bundle("<",5)
    for name,stub,cap in (("footers",b"%%EOF",1026),("rejected",b"\xff\xd8\xff\xe1",4103)):
        with TemporaryDirectory() as td:
            root=Path(td)
            j=Pair(exe,root,stub.ljust(32,b"\0")*4097+a)
            opts=["--driver","jpeg","--driver","pdf","--max-record",2048,
                  "--report-only","--min-size",5]
            r=j.run(j.plan(*opts,"--save-index","--max-candidates",5000))
            index=r["summary"]["index_id"]
            assert len(r["candidates"])==6,len(r["candidates"])
            j.run(j.plan(*opts,"--from-index",index,"--max-candidates",cap-1),fail=True)
            q=j.plan(*opts,"--from-index",index,"--max-candidates",cap)
            used=j.run(q)
            verify(r,used,index)
            assert used["summary"]["reused_markers"]==4102
            assert not j.target.exists()
            print("FC09i crowded",name,4102,cap,len(r["candidates"]),flush=True)


def detached(j,p,q):
    # A copied marker set alone never authorizes a resume.
    folder=j.work/("job-"+p["id"])
    moved=folder.with_name("detached")
    before=j.preserve(q)
    folder.rename(moved)
    j.call("resume",q,fail=True)
    assert j.preserve(q)==before
    moved.rename(folder)


def exits(exe):
    """Crash both jobs, including before and after publication."""
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    raw=bundle("<",5)
    with TemporaryDirectory() as td:
        root=Path(td)
        path=root/"source"
        path.write_bytes(bytes((4<<20)-2)+(raw+b"!")*17)
        spec=dict(members=[dict(id="m",path=str(path))],target="m")
        args=("--driver","jpeg")
        baseline=Job(exe,worker,root/"control",spec,args)
        reports=[]
        for opts in (["--report-only"],["--outer-only"]):
            p=baseline.plan(*opts)
            baseline.call("run",p)
            reports.append(baseline.report(p))
        assert baseline.files(p,reports[1])==[raw]*17
        create=("batch","validation-batch","index-ready")
        consume=("index-loaded","validation-batch","validated","published","receipt","done")
        delivered=0
        for i,stage in enumerate(create+consume):
            j=Job(exe,worker,root/str(i),spec,args)
            p=j.plan("--save-index","--report-only")
            if i<len(create):
                j.stop(p,stage,second=stage=="validation-batch")
                j.call("resume",p)
            else:
                j.call("run",p)
            r=j.report(p)
            compare(r,reports[0])
            index=r["summary"]["index_id"]
            j.call("resume",p)
            stable(r,j.report(p),path.stat().st_size)
            q=j.plan("--from-index",index,"--outer-only")
            if i>=len(create):
                j.stop(q,stage,second=stage=="validation-batch")
                if stage=="index-loaded":
                    detached(j,p,q)
                j.call("resume",q)
            else:
                j.call("run",q)
            r=j.report(q)
            compare(r,reports[1])
            assert r["summary"]["reused_markers"]==85 and r["summary"]["reused_index"]==index
            assert j.files(q,r)==[raw]*17
            if stage=="index-loaded":
                detached(j,p,q)
            after=snapshot(j.output(q))
            j.call("resume",q)
            stable(r,j.report(q),path.stat().st_size)
            assert snapshot(j.output(q))==after
            delivered+=len(after)
        print("FC09i exits",len(create),len(consume),delivered,flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1"
    exe=Path(sys.argv[1]).resolve()
    basic(exe,Path(sys.argv[2]) if len(sys.argv)>2 else None)
    modes(exe)
    scope(exe)
    records(exe)
    many(exe)
    if os.getenv("DRE_RESTART_TEST"):
        exits(exe)

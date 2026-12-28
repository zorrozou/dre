"""Authorized logical samples from estimates, only on the lab."""
import base64
import copy
import gzip
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest,record
from copylimit import GZIP,PART,XFS,HISTORY,MIB,limit,kernel_image,require_lab
from preview import Pair,PREVIEW,LUCENE,BODY
from queryreports import output
from restart import Job,snapshot

ALLOW="--preview-budget"
REQUEST="--take"
MAX=1<<16

def stats(j,p):
    return cli(j.exe,"query",*j.ref(p),"--stats")


def args(j,p,seal,items,approve=None):
    f=j.root/"review.json"
    f.write_text(json.dumps(p))
    opts=["preview","--plan",f,"--approve",p["id"] if approve is None else approve,"--snapshot",seal]
    for v in items:opts.extend((REQUEST,v))
    return opts


def sample(j,p,seal,items,*,fail=False,approve=None):
    a=output(j.exe,*args(j,p,seal,items,approve),fail=fail)
    if fail:return
    return json.loads(a)


def extract(r):
    out=[]
    for s in r["samples"]:
        v=base64.b64decode(s["base64"],validate=True)
        assert len(v)==s["logical"]["length"] and digest(v)==s["sha256"]
        assert sum(s.get(k,0) for k in ("direct","known_zero","rebuilt","decoded"))==len(v)
        out.append(v)
    return out


def basic(exe):
    with TemporaryDirectory() as d:
        j=Pair(exe,Path(d),bytes(51)+BODY+bytes(91)+BODY)
        for bad in (-1,0,MAX+1,1<<63):
            j.plan(*GZIP,PREVIEW,ALLOW,bad,fail=True)
        j.plan(*GZIP,ALLOW,67,fail=True)
        initial=j.plan(*GZIP,PREVIEW)
        r=j.run(initial)
        a,b=[x["id"] for x in r["candidates"]]
        taps=[a+"@0:9",b+"@3:7",a+"@20:4"]
        s=stats(j,initial)
        sample(j,initial,s["snapshot"],taps,fail=True)
        assert s==stats(j,initial)
        p=j.plan(*GZIP,PREVIEW,ALLOW,23)
        r=j.run(p)
        assert r["candidates"]==cli(exe,"query",*j.ref(initial))["candidates"]
        before=stats(j,p)
        u=dict(limit=23,used=0,calls=0)
        assert before["preview_usage"]==u==r["summary"]["preview_usage"]
        seal=before["snapshot"]
        for values in ([],[a+"@0:0"],[a+"@0:-1"],[a+"@-1:1"],[a+"@0:24"],[a+"@9223372036854775807:1"],
                     [a+"@0:1"]*17,["../a@0:1"],[a+"@0:2",a+"@53:2"],[b+"@54:1"],[a+"@0:1","missing@0:1"],[a+"@0"],[a]):
            sample(j,p,seal,values,fail=True)
        sample(j,p,seal,taps,fail=True,approve=initial["id"])
        sample(j,p,s["snapshot"],taps,fail=True)
        q=copy.deepcopy(p)
        q["request"]["preview_budget"]=32
        sample(j,q,seal,taps,fail=True)
        assert before==stats(j,p)
        got=sample(j,p,seal,taps)
        expected=[BODY[:9],BODY[3:10],BODY[20:24]]
        assert got["job_id"]==p["id"] and got["from_snapshot"]==seal and extract(got)==expected
        assert [m["candidate_id"] for m in got["samples"]]==[a,b,a]
        assert all(m["direct"]==m["logical"]["length"] for m in got["samples"])
        fresh=stats(j,p)
        assert fresh["snapshot"]!=seal and fresh["preview_usage"]==got["preview_usage"]==dict(limit=23,used=20,calls=1)
        assert got["read_bytes"]>0
        after=cli(exe,"query",*j.ref(p))
        assert after["summary"]["read_bytes"]==r["summary"]["read_bytes"]+got["read_bytes"]
        assert after["candidates"]==r["candidates"] and not after.get("receipts")
        one=[a+"@1:3"]
        sample(j,p,seal,one,fail=True)
        sample(j,p,fresh["snapshot"],[a+"@1:4"],fail=True)
        assert fresh==stats(j,p)
        assert extract(sample(j,p,fresh["snapshot"],one))==[BODY[1:4]]
        spent=stats(j,p)
        assert spent["preview_usage"]==dict(limit=23,used=23,calls=2)
        sample(j,p,spent["snapshot"],[a+"@1:1"],fail=True)
        assert spent==stats(j,p)
        assert j.run(p,"resume")["summary"]["preview_usage"]==spent["preview_usage"]
        assert not list(j.target.iterdir())
        state=(j.work/("job-"+p["id"])/"state.json").read_bytes()
        assert b'"base64"' not in state and base64.b64encode(BODY[:9]) not in state
        print("RU03a two candidates, logical offsets, exact exhaustion, stale snapshot, no body in checkpoint",flush=True)


def slices(exe):
    payload=record()
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),payload)
        p=j.plan(*LUCENE,PREVIEW,ALLOW,MAX)
        a,=j.run(p)["candidates"]
        ident=a["id"]+"@"
        s=stats(j,p)
        for fields in ([ident+"0:4097"],[ident+"0:4096",ident+"55:1"]):
            sample(j,p,s["snapshot"],fields,fail=True)
        assert stats(j,p)==s
        resp=sample(j,p,s["snapshot"],[ident+"13:4096"])
        assert extract(resp)==[payload[13:4109]]
        req=[ident+str(i*16)+":256" for i in range(16)]
        assert extract(sample(j,p,stats(j,p)["snapshot"],req))==[payload[i*16:i*16+256] for i in range(16)]
        for extra in ((),limit(170)):
            q=j.plan(*LUCENE,PREVIEW,PART,"--gap","151:7","--blocksize","512","--max-file-blocks","1",ALLOW,511,*extra)
            r=j.run(q)
            prefix=r["candidates"][0]["id"]+"@"
            a=stats(j,q)
            last=177 if extra else 512
            for w in ("151:1","147:12","155:12",str(last-2)+":3"):
                sample(j,q,a["snapshot"],[prefix+"2:8",prefix+w],fail=True)
                assert a==stats(j,q)
            batch=[prefix+"70:81",prefix+"158:"+str(last-158)]
            resp=sample(j,q,a["snapshot"],batch)
            assert extract(resp)==[payload[70:151],payload[158:last]]
            assert all(x["disposition"]=="fragments" for x in resp["samples"])
            assert bool(resp["samples"][1].get("limited_from"))==bool(extra)
        print("RU03a 4096 bytes and 16 ranges, disjoint windows, finite prefix and cut at offset 177",flush=True)


def denied(exe):
    import zlib
    import struct
    nested=bytearray(record())
    nested[123:123+len(BODY)]=BODY
    struct.pack_into(">Q",nested,len(nested)-8,zlib.crc32(nested[:-8]))
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),nested)
        p=j.plan(PREVIEW,ALLOW,71,"--outer-only")
        r=j.run(p)
        inside,=[x["id"] for x in r["candidates"] if x.get("nested_report_only")]
        outer,=[x["id"] for x in r["candidates"] if x["id"]!=inside]
        s=stats(j,p)
        sample(j,p,s["snapshot"],[outer+"@122:3",inside+"@0:2"],fail=True)
        assert s==stats(j,p)
        assert extract(sample(j,p,s["snapshot"],[outer+"@122:3"]))==[nested[122:125]]
        for extra in (("--directory","docs"),("--match-sha256",digest(b"other"))):
            q=j.plan(*GZIP,PREVIEW,ALLOW,11,*extra)
            r=j.run(q)
            ident=r["candidates"][0]["id"]
            b=stats(j,q)
            sample(j,q,b["snapshot"],[ident+"@0:2"],fail=True)
            assert b==stats(j,q)
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),BODY+b"k"*4096)
        p=j.plan(*GZIP,PREVIEW,ALLOW,21,"--carve-raw-fragments","--blocksize",512,"--trim")
        r=j.run(p)
        ident=r["candidates"][0]["id"]
        s=stats(j,p)
        assert r["summary"]["preview"]["raw_files"]>0
        for name in ("RAW_FRAGMENTS.bin",ident+".trimmed",ident+".bin"):
            sample(j,p,s["snapshot"],[name+"@0:1"],fail=True)
        assert s==stats(j,p)
        assert extract(sample(j,p,s["snapshot"],[ident+"@0:21"]))==[BODY[:21]]
    print("RU03a nested peer, filtered digest, unconfirmed directory, raw and extra outputs denied",flush=True)


def finite(exe):
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),BODY+bytes(1024))
        opts=(*GZIP,PREVIEW,ALLOW,64)
        initial=j.plan(*opts)
        r=j.run(initial)
        used=r["summary"]["read_bytes"]
        a=r["candidates"][0]["id"]+"@4:23"
        for room in (0,13):
            p=j.plan(*opts,"--max-read",used+room)
            base=j.run(p)
            before=stats(j,p)
            sample(j,p,before["snapshot"],[a],fail=True)
            post=cli(exe,"query",*j.ref(p))
            assert post["summary"]["read_bytes"]==used+room
            assert post["summary"]["preview_usage"]==dict(limit=64,used=0,calls=0)
            assert post["summary"]["status"]==base["summary"]["status"]
            s=stats(j,p)
            sample(j,p,s["snapshot"],[a],fail=True)
            assert stats(j,p)==s
        seal=stats(j,initial)["snapshot"]
        body=j.src.read_bytes()
        j.src.chmod(0o600)
        j.src.write_bytes(body[:-1]+b"Z")
        j.src.chmod(0o400)
        sample(j,initial,seal,[a],fail=True)
        assert not stats(j,initial)["preview_usage"]["used"]
        assert not j.target.exists()
        print("RU03a read ceilings with 0 or 13 bytes left and changed input denied without a release",flush=True)


def compressed(exe):
    import squashfs
    image=squashfs.make({"docs/body":BODY,"docs/empty":b"","docs/other":BODY*2})
    opts=("--driver","squashfs","--include-live")
    for source in ((PREVIEW,),("--list-only",),("--max-write",len(BODY)*3),(PREVIEW,ALLOW,37)):
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),image)
            p=j.plan(*opts,"--save-index",*source)
            r=j.run(p)
            index=r["summary"]["index_id"]
            one,=[x["id"] for x in r["candidates"] if x["region"]["length"]==len(BODY)]
            other,=[x["id"] for x in r["candidates"] if x["region"]["length"]==2*len(BODY)]
            empty,=[x["id"] for x in r["candidates"] if x["region"]["length"]==0]
            orig=stats(j,p)
            sample(j,p,orig["snapshot"],[empty+"@0:1"],fail=True)
            if ALLOW not in source:
                sample(j,p,orig["snapshot"],[one+"@0:7"],fail=True)
            else:
                show=sample(j,p,orig["snapshot"],[one+"@1:37"])
                assert extract(show)==[BODY[1:38]]
                assert cli(exe,"query",*j.ref(p))["summary"]["index_id"]==index
            args=(*opts,"--from-index",index,"--candidate",one)
            actual=j.plan(*args)
            direct=j.run(actual)
            assert direct["summary"]["written"]==len(BODY) and not direct["summary"].get("preview_usage")
            for scope,sha,allow in (("docs",digest(BODY),True),("docs",digest(b"other"),False),("missing",digest(BODY),False)):
                q=j.plan(*args,PREVIEW,ALLOW,37,"--directory",scope,"--match-sha256",sha)
                review=j.run(q)
                assert review["summary"]["reused_index"]==index and "preview_usage" in review["summary"]
                before=stats(j,q)
                sample(j,q,before["snapshot"],[one+"@4:1",other+"@2:3"],fail=True)
                assert stats(j,q)==before
                result=sample(j,q,before["snapshot"],[one+"@4:37"],fail=not allow)
                if allow:
                    assert extract(result)==[BODY[4:41]]
                else:assert stats(j,q)==before
    print("RU03a four index origins, exact digest and directory checks, empty files denied",flush=True)


def layers(exe,worker):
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
        opts=(*LUCENE,PART,"--window",509)
        j=Job(exe,worker,root/"case",spec,opts)
        p=j.plan(PREVIEW,ALLOW,2048)
        j.stop(p,"validated")
        x,=j.report(p)["candidates"]
        ident=x["id"]
        describe=("--work",j.work,"--job",p["id"],"--stats")
        before=cli(exe,"query",*describe)
        taps=[ident+"@33:192",ident+"@4000:211"]
        sample(j,p,before["snapshot"],taps,fail=True)
        assert cli(exe,"query",*describe)==before
        j.call("resume",p)
        seal=cli(exe,"query",*describe)["snapshot"]
        a=sample(j,p,seal,taps)
        assert extract(a)==[body[33:225],body[4000:4211]]
        assert a["samples"][0]["rebuilt"]==80 and a["samples"][0]["direct"]==112
        assert a["preview_usage"]==dict(limit=2048,used=403,calls=1)
        assert not list(j.out.iterdir()) and not j.report(p).get("receipts")
        print("RU03a unfinished checkpoint denied, RAID5 missing member plus LVM2 snapshot, 403 bytes including 80 reconstructed",flush=True)


def offsets(exe):
    from copylimit import baseline
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),kernel_image("xfs"))
        opts=(*XFS,*HISTORY,PART)
        ref,r,all_files=baseline(j,opts)
        share=next(x for x in r["candidates"] if x["grade"]=="partial")
        focus=(*opts,"--object",share["file"]["key"]["object"])
        _,_,pieces=baseline(j,focus)
        first,second=pieces
        ident=second[0]["candidate_id"]
        assert second[0]["logical"]["offset"]==2*MIB
        p=j.plan(*focus,PREVIEW,ALLOW,64,*limit(MIB+17))
        j.run(p)
        a=stats(j,p)
        for sel in (str(MIB-1)+":2",str(2*MIB-1)+":1",str(2*MIB)+":18"):
            sample(j,p,a["snapshot"],[ident+"@"+sel],fail=True)
            assert stats(j,p)==a
        values=[ident+"@"+str(2*MIB)+":17",ident+"@"+str(MIB-13)+":13"]
        got=sample(j,p,a["snapshot"],values)
        assert extract(got)==[second[1][:17],first[1][-13:]]
        assert got["samples"][0]["part"]==dict(offset=2*MIB,length=17)
        print("RU03a XFS 2 MiB logical offset and simulated cap, gap and next byte denied",flush=True)

def altered(exe):
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),BODY*2)
        p=j.plan(*GZIP,PREVIEW,ALLOW,MAX)
        r=j.run(p)
        ident=r["candidates"][0]["id"]
        path=j.work/("job-"+p["id"])/"state.json"
        s=stats(j,p)
        take=[ident+"@3:7"]
        assert extract(sample(j,p,s["snapshot"],take))==[BODY[3:10]]
        now=stats(j,p)
        saved=path.read_bytes()
        for i in range(10):
            v=json.loads(saved)["body"]
            summary=v["report"]["summary"]
            u=summary["preview_usage"]
            if i==0:u["limit"]+=1
            if i==1:u["calls"]=0
            if i==2:u["used"]=0
            if i==3:u["used"]=MAX+1
            if i==4:u["used"]=-1
            if i==5:u["calls"]=13
            if i==6:u["used"]=4097
            if i==7:del summary["preview_usage"]
            if i==8:v["plan"]["request"]["preview_budget"]=0
            if i==9:v["plan"]["algorithm"]=v["plan"]["algorithm"].replace("+samples/1","")
            b=json.dumps(v,separators=(",",":")).encode()
            seal=digest(b)
            damaged=b'{"digest":"'+seal.encode()+b'","body":'+b+b'}'
            path.write_bytes(damaged)
            output(exe,"query",*j.ref(p),"--stats",fail=True)
            sample(j,p,seal,take,fail=True)
            j.run(p,"resume",fail=True)
            assert path.read_bytes()==damaged
        path.write_bytes(saved)
        assert stats(j,p)==now
        assert extract(sample(j,p,now["snapshot"],take))==[BODY[3:10]]
        assert not j.target.exists()
        print("RU03a ten inconsistent allowance records denied on query, preview and resume",flush=True)


def multi(exe):
    with TemporaryDirectory() as td:
        import subprocess
        j=Pair(exe,Path(td),BODY+bytes(8192))
        p=j.plan(*GZIP,PREVIEW,ALLOW,10)
        r=j.run(p)
        s=stats(j,p)
        take=[r["candidates"][0]["id"]+"@1:9"]
        cmd=args(j,p,s["snapshot"],take)
        procs=[subprocess.Popen([exe,*map(str,cmd)],stdout=subprocess.PIPE,stderr=subprocess.PIPE) for _ in range(8)]
        wins=0
        for proc in procs:
            out,err=proc.communicate(timeout=45)
            if proc.returncode==0:
                assert extract(json.loads(out))==[BODY[1:10]]
                wins+=1
            else:assert out==b""
        assert wins==1 and stats(j,p)["preview_usage"]==dict(limit=10,used=9,calls=1)
        print("RU03a one release across eight processes with the same snapshot",flush=True)

def readcost(exe):
    # Compare the physical read counter for independent calls and one batch.
    # The grants and requested bytes are identical. No model or network I/O.
    body=bytes(1<<20)+bytes(71).join([BODY]*8)
    costs=[]
    for width in (1,8):
        with TemporaryDirectory() as td:
            j=Pair(exe,Path(td),body)
            p=j.plan(*GZIP,PREVIEW,ALLOW,256)
            r=j.run(p)
            ids=[x["id"] for x in r["candidates"]]
            assert len(ids)==8
            total=0
            for start in range(0,8,width):
                s=stats(j,p)
                req=[ident+"@4:32" for ident in ids[start:start+width]]
                resp=sample(j,p,s["snapshot"],req)
                assert extract(resp)==[BODY[4:36]]*width
                total+=resp["read_bytes"]
            final=cli(exe,"query",*j.ref(p))["summary"]
            assert final["read_bytes"]-r["summary"]["read_bytes"]==total
            assert final["preview_usage"]==dict(limit=256,used=256,calls=8//width)
            costs.append(total)
    assert costs[0]>costs[1]
    print("RU03a physical read bytes",len(body),"image, eight calls",costs[0],"one batch",costs[1],"for 256 output bytes",flush=True)

def verify_driver(j,driver,checks,main,report):
    opts=(*checks,PREVIEW,ALLOW,MAX)
    p=j.plan(*opts)
    j.call("run",p)
    reviewed=j.report(p)
    assert reviewed["candidates"]==report["candidates"]
    nums=dict(requests=0,shown=0,bytes=0,known_zero=0,decoded=0,rebuilt=0)
    want=[]
    for row in report["receipts"]:
        a=row["logical"]
        n=a["length"]
        if n==0:continue
        body=(j.output(main)/row["file"]).read_bytes()
        assert digest(body)==row["sha256"] and n==len(body)
        off=n//3
        take=min(n-off,61)
        spec=row["candidate_id"]+"@"+str(a["offset"]+off)+":"+str(take)
        want.append((spec,body[off:off+take],a))
    assert want
    for i in range(0,len(want),16):
        page=want[i:i+16]
        before=cli(j.exe,"query","--work",j.work,"--job",p["id"],"--stats")
        r=sample(j,p,before["snapshot"],[v[0] for v in page])
        assert extract(r)==[v[1] for v in page],driver
        assert [s["part"] for s in r["samples"]]==[v[2] for v in page]
        for k in ("known_zero","decoded","rebuilt"):
            nums[k]+=sum(s.get(k,0) for s in r["samples"])
        nums["requests"]+=1
        nums["shown"]+=len(page)
        nums["bytes"]+=sum(len(v[1]) for v in page)
        assert r["preview_usage"]==dict(limit=MAX,used=nums["bytes"],calls=nums["requests"])
    after=j.report(p)
    assert after["candidates"]==report["candidates"] and not after.get("receipts")
    assert not j.output(p).exists() and after["summary"]["written"]==0
    print("RU03a FS05",driver,*nums.values(),flush=True)

if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    basic(exe)
    slices(exe)
    denied(exe)
    finite(exe)
    altered(exe)
    multi(exe)
    compressed(exe)
    if os.getenv("DRE_RESTART_TEST"):layers(exe,os.environ["DRE_RESTART_TEST"])
    offsets(exe)
    readcost(exe)

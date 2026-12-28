"""Observe the frozen JSON threshold separately from actual file delivery."""
import ruleledger as ledger
import gzip
import json
import os
import subprocess
import sys
from pathlib import Path
from tempfile import TemporaryDirectory
from acceptance import record
from queryreports import BODY
from preview import Pair, GZIP, LUCENE, PREVIEW, cli, digest, output
from customrules import definition, MASK, FRAME



def old_rows(legacy,raw,offsets,width,cutoff):
    with TemporaryDirectory() as tmp:
        d=Path(tmp);out=d/"out";out.mkdir()
        src=d/"i";src.write_bytes(raw)
        src.chmod(0o400)
        p=subprocess.run([legacy,src,"--json","--recover",out,"--blocksize",str(width),"--min-conf",str(cutoff)],cwd=d,capture_output=True,timeout=30,check=True)
        rows=[json.loads(z) for z in p.stdout.splitlines() if z.startswith(b"{")]
        hits={}
        for row in rows:
            if "block" not in row: continue
            k=offsets.get(row["block"]*width)
            if k is None:continue
            hits[k]=row
        assert src.read_bytes()==raw
        return hits,[p.read_bytes() for p in out.rglob("*") if p.is_file()]


def originals():
    import binlog,mp3frames,mp4boxes,matroska,lzstreams,flvtags,oggpages
    data=ledger.originals()
    sounds=mp3frames.samples()
    lz=lzstreams.samples()
    data.update({"F021":("mp3",sounds["cbr"]),"F022":("mp3",sounds["crc"]),"F023":("mp3",sounds["tag"]),
                 "F024":("flv",flvtags.samples()["metadata"]),"F025":("ogg",oggpages.samples()["interleaved"]),
                 "F026":("mkv",matroska.samples()["checksum"]),"F027":("mp4",mp4boxes.samples()["basic"]),
                 "F032":("xz",lz["xz"]["crc64"]),"F035":("lzma",lz["lzma"]["8"]),"F036":("lzma",lz["lzma"]["16"]),
                 "F064":("binlog",binlog.samples()["CRC32-rotate-1500"])})
    return dict(sorted(data.items()))


def expanded():
    import random,zlib,transloghint,ruleoverlap
    raw=random.Random(729).randbytes(16384)
    data={}
    for level in [0,2,6,9]:
        data["z"+str(level)]=("zlib",zlib.compress(raw,level))
    data["regular"]=("gzip",gzip.compress(raw,mtime=0))
    data["translog"]=("translog-hint",transloghint.block(131072))
    rows=ruleoverlap.envelopes()
    for key,entry in ruleoverlap.LABELS.items():
        data[key]=("lucene",rows[entry])
    return data


def rated():
    base=originals()
    more=expanded()
    base.update({"F028":more["regular"],"F037":more["z0"],"F038":more["z2"],"F039":more["z6"],"F040":more["z9"],"F063":more["translog"]})
    base.update({k:v for k,v in more.items() if k.startswith("F")})
    for key in ("F024","F026","F043"): del base[key]
    assert len(base)==56
    return dict(sorted(base.items()))



# Independent expected scores from the frozen executable. Never infer a
# confidence for a missing row, or judge recovered bytes by this table.
GROUPS={
  98:[4],
  97:[5,6,28,30,32,34],
  96:[11],
  95:[1,2,12,33,49],
  93:[19,42,44,45,50,51,52,56],
  92:[8,20],
  90:[3,7,15,31,54,55,57],
  88:[13,41,61],
  85:[9,10,14,18,25,27,35,47,48,64,65],
  82:[21,22,36,39],
  80:[23,37,38,40,63],
  78:[46],
  42:[16,17],
}
POINTS={f"F{i:03}":score for score,ids in GROUPS.items() for i in ids}


def prior(old,k,b,raw):
    value=POINTS[k]
    before,files=old_rows(old,raw,{0:k},4096,value)
    after,excluded=old_rows(old,raw,{0:k},4096,value+1)
    assert before[k]["confidence"]==value and k not in after,(k,before,after)
    return bool(files), bool(excluded), b in files


def matrix(exe,old):
    data=rated()
    assert set(data)==set(POINTS)
    n=raw=still=prior_exact=0
    if old:
        assert digest(old.read_bytes())==ledger.OLD[0]
    for key,(driver,b) in data.items():
        image=b+bytes((-len(b))%65536+65536)
        if old:
            saved,skipped,entire=prior(old,key,b,image)
            assert saved
            still+=skipped
            prior_exact+=entire
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),image)
            value=POINTS[key]
            spec=("--driver",driver,"--outer-only","--allow-partial","--min-conf")
            p=j.plan(*spec,value)
            r=j.run(p)
            x,=[x for x in r["candidates"] if x["region"]["offset"]==0]
            assert x["reference_score"]==dict(rule=key,points=value),(key,x.get("reference_score"))
            assert x["grade"] in ("verified","structured") or key=="F063" and x["grade"]=="partial"
            receipt,=r["receipts"]
            f=j.target/("job-"+p["id"])/receipt["file"]
            assert receipt["verified"] and f.read_bytes()==b,(key,len(b),f.stat().st_size)
            assert f.name.endswith(".part")==(key=="F063")
            n+=1
            raw+=len(b)
            q=j.plan(*spec,value+1)
            filtered=j.run(q)
            s=filtered["summary"]
            assert not filtered.get("candidates") and not s["written"] and not filtered.get("receipts"),key
            assert s["carve_selection"]["excluded_score"]>=1
            assert not (j.target/("job-"+q["id"])).exists() and list(j.target.rglob(f.name))==[f]
    print("FC09f DRE",n,"references",raw,"bytes and",n,"threshold exclusions with no output",flush=True)
    if old:
        print("FC09f prior",n,"score gates, output present above threshold",still,"whole at equality",prior_exact,flush=True)


def mixed(exe):
    import binary
    from queryreports import lines
    from copy import deepcopy
    bmp=binary.bitmap()
    image=BODY.ljust(4096,b"\0")+bmp.ljust(4096,b"\0")+FRAME
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),image)
        flags=(*GZIP,"--driver","bmp","--rule",definition(j.root,MASK),"--allow-partial")
        plain=j.plan(*flags,PREVIEW)
        r=j.run(plain)
        assert not any("reference_score" in x for x in r["candidates"])
        for v in ("-1","101","1.7"):
            j.plan(*flags,"--min-conf",v,fail=True)
        for v in ("invalid","unverified","ambiguous","mapped",""):
            j.plan(*flags,"--min-grade="+v,fail=True)
        j.plan("--driver","ext4","--min-grade","verified",fail=True)
        p=j.plan(*flags,"--min-conf",0,PREVIEW)
        assert p["id"]!=plain["id"] and p["algorithm"].endswith("+reference-score/1+report-only/1")
        fake=deepcopy(p)
        fake["request"]["carve_filter"]["min_conf"]=100
        j.run(fake,fail=True)
        j.run(p,grant=plain["id"],fail=True)
        all_hits=j.run(p)
        got={x["region"]["offset"]:(x["grade"],x.get("reference_score",{}).get("points")) for x in all_hits["candidates"]}
        assert got=={0:("verified",97),4096:("structured",90),8192:("partial",None)},got
        _,page=lines(output(exe,"query",*j.ref(p),"--jsonl"))
        assert sorted(t.get("reference_score",{}).get("points",0) for t in page)==[0,90,97]
        assert all_hits["summary"]["read_bytes"]==r["summary"]["read_bytes"]
        cases=[
            (("--min-grade","partial"),[BODY,bmp,FRAME],(0,0,0)),
            (("--min-grade","structured"),[BODY,bmp],(1,0,0)),
            (("--min-grade","verified"),[BODY],(2,0,0)),
            (("--min-conf",1),[BODY,bmp],(0,0,1)),
            (("--min-conf",91),[BODY],(0,1,1)),
            (("--min-grade","structured","--min-conf",91),[BODY],(1,1,0)),
            (("--min-grade","verified","--min-conf",98),[],(2,1,0)),
        ]
        for opts,items,excluded in cases:
            p=j.plan(*flags,*opts)
            r=j.run(p)
            s=cli(exe,"query",*j.ref(p),"--stats")
            selection=s["carve_selection"]
            counts=tuple(selection.get("excluded_"+k,0) for k in ("grade","score","unrated"))
            assert counts==excluded,(opts,selection)
            files=j.target/("job-"+p["id"])
            assert sorted(t.read_bytes() for t in files.rglob("*") if t.is_file())==sorted(items)
            assert s["candidates"]==len(items)==s["receipts"]
            assert j.run(p,"resume")["receipts"]==r["receipts"]
        limited=j.plan(*flags,"--min-conf",100,"--max-candidates",1)
        j.run(limited,fail=True)
        assert cli(exe,"query",*j.ref(limited),"--stats")["status"]=="budget_exhausted"
        assert not (j.target/("job-"+limited["id"])).exists()
    print("FC09f 7 combinations of grade, points, no reference, 9 invalid controls and cumulative allowance",flush=True)


def integrity(exe,old):
    for n,b in enumerate((BODY,BODY[:-8],BODY[:-1]+b"\x55")):
        raw=b.ljust(8192,b"\0")
        if old:
            hits,_=old_rows(old,raw,{0:"body"},4096,0)
            assert hits["body"]["confidence"]==97 and hits["body"]["status"]==("OK" if n==0 else "PARTIAL")
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),raw)
            p=j.plan(*GZIP,"--min-conf",97)
            r=j.run(p)
            assert r["summary"]["delivered"]==int(n==0)
            for x in r["candidates"] or []:
                assert x["reference_score"]["points"]==97
                assert (x["grade"]=="verified")==(n==0)
            if n:
                assert not r.get("receipts") and not list(j.target.iterdir())
    two=bytearray(record())
    import struct,zlib
    for end in (512,len(two)):
        struct.pack_into(">II",two,end-16,0xC02893E8,0)
        struct.pack_into(">Q",two,end-8,zlib.crc32(two[:end-8]))
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),two)
        p=j.plan(*LUCENE,"--min-conf",85,"--min-grade","partial","--max-size",512)
        s=j.run(p)["summary"]
        a=s["carve_selection"]
        assert (a["excluded_size"],a["excluded_grade"])==(1,1)
        assert not s["written"] and not list(j.target.iterdir())
    print("FC09f 3 gzip variants at the same 97 points and two checksum endings",flush=True)


def check_records(exe):
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),BODY)
        p=j.plan(*GZIP,"--min-conf",97,"--min-grade","verified",PREVIEW)
        j.run(p)
        path=j.work/("job-"+p["id"])/"state.json"
        original=path.read_bytes()
        for n in range(8):
            body=json.loads(original)["body"]
            x=body["report"]["candidates"][0]
            a=body["report"]["summary"]["carve_selection"]
            if n==0: del x["reference_score"]
            if n==1: x["reference_score"]["points"]=98
            if n==2: x["reference_score"]["points"]=96
            if n==3: x["reference_score"]["rule"]="F005"
            if n==4: x["grade"]="partial"
            if n==5: a["excluded_unrated"]=-1
            if n==6: a["excluded_score"]=2**63-1
            if n==7: a["excluded_grade"]=body["plan"]["request"]["budget"]["candidates"]
            b=json.dumps(body,separators=(",",":")).encode()
            path.write_bytes(b'{"digest":"'+digest(b).encode()+b'","body":'+b+b'}')
            cli(exe,"query",*j.ref(p),"--stats",fail=True)
            j.run(p,"resume",fail=True)
        path.write_bytes(original)
        assert j.run(p,"resume")["summary"]["preview"]["files"]==1
    print("FC09f 8 inconsistent threshold records rejected on query and resume",flush=True)


def restarts(exe,worker):
    import binary
    from restart import Job,compare
    image=bytes((4<<20)-1)+(BODY+binary.bitmap()+FRAME)*40
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"source"
        src.write_bytes(image)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        args=(*GZIP,"--driver","bmp","--rule",definition(root,MASK),"--allow-partial",
              "--min-conf",95,"--min-grade","partial","--scan-workers",4,"--max-scan-seconds",45)
        first=None
        for stage in ("direct","batch","validation-batch","published"):
            j=Job(exe,worker,root/stage,spec,args)
            p=j.plan()
            if first is not None:
                j.stop(p,stage)
                j.call("resume",p)
            else:
                j.call("run",p)
            r=j.report(p)
            a=r["summary"]["carve_selection"]
            assert a["excluded_score"]==a["excluded_unrated"]==40
            assert j.files(p,r)==[BODY]*40
            if first is None:
                first=r
            else:
                compare(r,first)
                assert a==first["summary"]["carve_selection"]
    print("FC09f 3 exits, 40 accepted, 40 below cutoff and 40 without a reference",flush=True)

if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("unprivileged remote test host with assertions only")
    exe=Path(sys.argv[1]).resolve()
    old=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    integrity(exe,old)
    check_records(exe)
    mixed(exe)
    if os.environ.get("DRE_RESTART_TEST"):
        restarts(exe,os.environ["DRE_RESTART_TEST"])
    matrix(exe,old)

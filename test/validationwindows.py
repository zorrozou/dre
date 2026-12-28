"""Validation-window limits, independent of read authorization and output."""
from collections import Counter
from copy import deepcopy
import gzip
import json
import os
from pathlib import Path
from random import Random
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import zlib

from customrules import definition,END
import lucene
import pdfdocs
from preview import GZIP,LUCENE,Pair,PREVIEW,BODY,cli,record,digest
from restart import Job,compare
from thresholds import rated

STREAM="--max-stream-blocks"
FOOT="--max-footer-search-blocks"
BLOCK=("--blocksize",512)
FORWARD=set("gzip zlib bzip2 xz lzma zstd lzop lz4 cpio rar ar tar translog translog-hint binlog mp3 flv ogg tiff class".split())
TRAIL=set("jpeg png gif lucene pdf".split())


def limited(exe):
    totals=Counter()
    for key,(name,b) in rated().items():
        if name not in FORWARD|TRAIL:
            continue
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),b)
            kind,flag=("stream",STREAM) if name in FORWARD else ("footer",FOOT)
            args=("--driver",name,*BLOCK,"--allow-partial","--outer-only")
            p=j.plan(*args,flag,1)
            r=j.run(p)
            s=r["summary"]["carve_selection"]
            assert s["windows"]==[dict(driver=name,kind=kind,bytes=512)]
            assert all(t["region"]["length"]<=512 for t in r["candidates"] or []),key
            files=j.target/("job-"+p["id"])
            assert all(f.stat().st_size<=512 for f in files.rglob("*") if f.is_file())
            if len(b)>512:
                assert not any(t["region"]["offset"]==0 and t["disposition"]=="complete" for t in r["candidates"] or []),key
                totals["larger"]+=1
            q=j.plan(*args,flag,(len(b)+511)//512+1)
            wide=j.run(q)
            item,=wide["receipts"]
            assert (j.target/("job-"+q["id"])/item["file"]).read_bytes()==b,key
            totals[kind]+=1
    print("FC09h 512-byte caps and wider checks",dict(totals),flush=True)


def adjacent(exe):
    def exact(n):
        return lucene.make(b"Doc",2,bytes(n-28))
    adjacent=exact(512)
    assert len(adjacent)==512
    pdf=pdfdocs.original()
    for name,blob,limit in (("lucene",adjacent,1),("pdf",pdf,2)):
        for n in (2,12,70):
            with TemporaryDirectory() as tmp:
                raw=(blob+bytes(13))*n
                j=Pair(exe,Path(tmp),raw)
                p=j.plan("--driver",name,FOOT,limit,*BLOCK,"--scan-workers",4)
                r=j.run(p)
                assert len(r["receipts"] or [])==n,(name,n,r["summary"])
                assert all((j.target/("job-"+p["id"])/t["file"]).read_bytes()==blob for t in r["receipts"])
                assert j.run(p,"resume")["candidates"]==r["candidates"]
    # Two valid CRCs for one origin, even with a misleading later marker.
    for decoy in [False,True]:
        data=bytearray(record())
        if decoy:
            data[670:677]=bytes.fromhex("3fd76c17ff0000")
        for end in (512,len(data)):
            struct.pack_into(">II",data,end-16,0xc02893e8,0)
            struct.pack_into(">Q",data,end-8,zlib.crc32(data[:end-8]))
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),data)
            p=j.plan(*LUCENE,*BLOCK,FOOT,1,"--allow-partial")
            r=j.run(p)
            assert not r.get("receipts") and not list(j.target.iterdir())
            x,=r["candidates"]
            assert x["grade"]=="unverified" and "unresolved trailer" in x["evidence"][1]["reason"]
            p=j.plan(*LUCENE,*BLOCK,FOOT,9)
            r=j.run(p)
            assert [t["grade"] for t in r["candidates"]]==["ambiguous"]*2
    print("FC09h adjacent PDF and Lucene 2,12,70; two valid ends with and without a later invalid header",flush=True)


def custom(exe):
    with TemporaryDirectory() as tmp:
        frag=b"DreT"+bytes(504)+b"Dend"
        data=frag+bytes(100)+b"Dend"+frag+frag
        path=Path(tmp)
        rule=definition(path,dict(END,max_bytes=2048))
        j=Pair(exe,path,data)
        p=j.plan("--rule",rule,*BLOCK,FOOT,1,"--allow-partial")
        r=j.run(p)
        assert len(r["receipts"])==2 and r["candidates"][0]["grade"]=="unverified"
        for t in r["receipts"]:
            assert (j.target/("job-"+p["id"])/t["file"]).read_bytes()==frag
    print("FC09h custom ambiguous trailer rejected, adjacent starts retained",flush=True)


def mixed(exe):
    log=gzip.compress(Random(5).randbytes(6000),mtime=0)
    doc=record()
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),log+doc)
        for a,b,want in [(1,1,[]),(12,1,[log]),(1,9,[doc]),(12,9,[doc,log])]:
            flags=(*GZIP,*LUCENE,*BLOCK,STREAM,a,FOOT,b)
            p=j.plan(*flags)
            assert p["algorithm"].endswith("+validation-window/1")
            r=j.run(p)
            stats=cli(exe,"query",*j.ref(p),"--stats")
            assert stats["carve_selection"]==r["summary"]["carve_selection"]
            limits={item["driver"]:item["bytes"] for item in stats["carve_selection"]["windows"]}
            assert limits==dict(gzip=a*512,lucene=b*512)
            where=j.target/("job-"+p["id"])
            assert sorted(t.read_bytes() for t in where.rglob("*") if t.is_file())==sorted(want)
        p=j.plan(*GZIP,*LUCENE,*BLOCK,STREAM,20,FOOT,20,"--max-record",4096,PREVIEW)
        r=j.run(p)
        assert all(x["bytes"]==4096 for x in r["summary"]["carve_selection"]["windows"])
        assert r["summary"]["preview"]["files"]==0
        p=j.plan(*GZIP,*BLOCK,STREAM,12,"--max-file-blocks",1,"--allow-partial")
        r=j.run(p)
        x,=r["candidates"]
        assert x["grade"]=="partial" and x["prefix_limit"]["original_grade"]=="verified"
        t,=r["receipts"]
        assert (j.target/("job-"+p["id"])/t["file"]).read_bytes()==log[:512]
    print("FC09h independent windows on one source, global record and output prefix controls",flush=True)


def controls(exe):
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),BODY+record())
        for flag in [STREAM,FOOT]:
            for value in (-1,0,2**63-1):
                j.plan(*GZIP,*LUCENE,flag,value,fail=True)
            j.plan("--driver","ext4",flag,1,fail=True)
            j.plan("--driver","text",flag,1,fail=True)
        j.plan(*GZIP,FOOT,1,fail=True)
        j.plan(*LUCENE,STREAM,1,fail=True)
        p=j.plan(*LUCENE,FOOT,1,PREVIEW)
        q=deepcopy(p)
        q["request"]["carve_filter"]["max_footer_search_blocks"]=200
        j.run(q,fail=True)
        assert not list(j.work.iterdir())
        r=j.run(p)
        assert r["summary"]["preview"]["files"]==0
        path=j.work/("job-"+p["id"])/"state.json"
        saved=path.read_bytes()
        for n in range(4):
            body=json.loads(saved)["body"]
            windows=body["report"]["summary"]["carve_selection"]["windows"]
            if n==0:windows.clear()
            if n==1:windows[0]["kind"]="stream"
            if n==2:windows[0]["bytes"]+=512
            if n==3:windows[0]["driver"]="other"
            b=json.dumps(body,separators=(",",":")).encode()
            path.write_bytes(b'{"digest":"'+digest(b).encode()+b'","body":'+b+b'}')
            cli(exe,"query",*j.ref(p),"--stats",fail=True)
            j.run(p,"resume",fail=True)
        path.write_bytes(saved)
        assert j.run(p,"resume")["summary"]["preview"]["files"]==0
    print("FC09h 12 invalid controls, altered grant and 4 inconsistent windows",flush=True)


def revisions(exe):
    seed=pdfdocs.original()
    chain=seed
    for i in range(1,6):
        chain=pdfdocs.append(chain,i)
    assert len(chain)>1024
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),chain)
        p=j.plan("--driver","pdf",*BLOCK,FOOT,2)
        assert not j.run(p).get("receipts")
        p=j.plan("--driver","pdf",*BLOCK,FOOT,20)
        r=j.run(p)
        assert len(r["receipts"])==6
        assert max(item["logical"]["length"] for item in r["receipts"])==len(chain)
    print("FC09h early PDF revision withheld when a later trailer exceeds the window",flush=True)


def restart(exe,worker):
    doc=lucene.make(b"Doc",2,bytes(512-28))
    data=bytes((4<<20)-1)+(doc+BODY)*71
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"input"
        src.write_bytes(data)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        options=(*GZIP,*LUCENE,STREAM,1,FOOT,1,*BLOCK,"--scan-workers",4,"--max-scan-seconds",40)
        first=None
        for stage in ("direct","batch","validation-batch","published"):
            j=Job(exe,worker,root/stage,spec,options)
            p=j.plan()
            if first is None:
                j.call("run",p)
            else:
                j.stop(p,stage,second=stage=="validation-batch")
                j.call("resume",p)
            r=j.report(p)
            assert Counter(j.files(p,r))==Counter({BODY:71,doc:71})
            if first is None:first=r
            else:compare(r,first)
    print("FC09h three exits on mixed windows, 142 exact deliveries",flush=True)

def larger():
    import pictures
    data=b"A"*32241
    cases={"pdf":pdfdocs.original(content=b"%"+data+b"\n"),
           "jpeg":pictures.JPEG[:-2]+pictures.block(0xfe,data)+pictures.JPEG[-2:],
           "gif":pictures.GIF[:-1]+pictures.comment(data)+pictures.GIF[-1:],
           "png":pictures.PNG[:-12]+pictures.chunk(b"tEXt",b"label\0"+data)+pictures.PNG[-12:]}
    return cases


def previous(old,root,raw,flag,num):
    src=root/"source"
    if not src.exists():
        src.write_bytes(raw)
        src.chmod(0o400)
    out=root/(flag+str(num))
    out.mkdir()
    args=[old,src,"--json","--blocksize","512","--min-conf","0","--recover",out]
    if flag:args.extend([flag,str(num)])
    p=subprocess.run(args,cwd=root,capture_output=True,timeout=30,check=True)
    rows=[(x["size"],x["status"]) for x in map(json.loads,p.stdout.splitlines()) if x.get("block")==0]
    assert src.read_bytes()==raw
    return rows,sorted(f.stat().st_size for f in out.rglob("*") if f.is_file())


def wide(exe,old):
    import ruleledger
    if old:
        assert digest(old.read_bytes())==ruleledger.OLD[0]
    for driver,b in larger().items():
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            raw=b.ljust(65536,b"\0")
            if old:
                baseline=previous(old,root,raw,"",0)
                assert baseline[0] and baseline[1]
                for n in (1,10,64):
                    assert previous(old,root,raw,FOOT,n)==baseline
            j=Pair(exe,root,raw)
            seq=("--driver",driver,*BLOCK,FOOT)
            assert not j.run(j.plan(*seq,1)).get("receipts")
            p=j.plan(*seq,64)
            r=j.run(p)
            t,=r["receipts"]
            assert (j.target/("job-"+p["id"])/t["file"]).read_bytes()==b
    print("FC09h four larger images and documents, 1 versus 64 blocks, legacy checked",bool(old),flush=True)


def old_stream(old):
    from thresholds import originals
    counts=Counter()
    for key,(name,b) in originals().items():
        if key=="F028":b=BODY
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            raw=b+bytes((-len(b))%65536+65536)
            normal=previous(old,root,raw,"",0)
            counts["cases"]+=1
            if previous(old,root,raw,STREAM,1)!=normal:
                counts["stream"]+=1
            if previous(old,root,raw,FOOT,1)!=normal:
                counts["footer"]+=1
    assert counts==Counter(cases=50,stream=21),counts
    print("FC09h frozen CLI 50 inputs, 21 changed in stream mode, 0 in footer mode",flush=True)

if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("unprivileged remote test host with assertions only")
    exe=Path(sys.argv[1]).resolve()
    old=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    mixed(exe)
    controls(exe)
    revisions(exe)
    adjacent(exe)
    custom(exe)
    limited(exe)
    wide(exe,old)
    if old:old_stream(old)
    if os.environ.get("DRE_RESTART_TEST"):
        restart(exe,os.environ["DRE_RESTART_TEST"])

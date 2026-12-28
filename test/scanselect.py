"""Start-block and length selection, with independent legacy comparisons."""
import gzip
import io
import json
import os
from pathlib import Path
from random import Random
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import zipfile
import zlib

from preview import GZIP, LUCENE, Pair, PREVIEW, cli, record


def members():
    raw=bytearray(17609)
    items={}
    for i,(start,n) in enumerate(((0,521),(4096,6200),(12288,522))):
        b=gzip.compress(Random(i+1).randbytes(n),mtime=0)
        raw[start:start+len(b)]=b
        items[start]=b
    assert list(map(len,items.values()))==[544,6223,545]
    return bytes(raw),items


def verify(exe,raw,want,*args,driver=GZIP,read=None,full=False):
    with TemporaryDirectory() as tmp:
        d=Path(tmp)
        j=Pair(exe,d,raw)
        p=j.plan(*driver,*args)
        r=j.run(p)
        s=r["summary"]
        scope=s["carve_selection"]
        stats=cli(exe,"query",*j.ref(p),"--stats")
        assert stats["carve_selection"]==scope
        assert not s["unscanned"] and s["scanned"]==scope["discovery"]["length"]
        if read is not None:
            assert scope["starts"]==dict(offset=read[0],length=read[1])
        if full:
            assert scope["discovery"]==dict(offset=0,length=len(raw))
        x={v["id"]:v for v in r["candidates"] or []}
        out=j.target/("job-"+p["id"])
        got={x[t["candidate_id"]]["region"]["offset"]:(out/t["file"]).read_bytes() for t in r["receipts"] or []}
        assert got==want,(args,list(got),list(want),s)
        assert s["delivered"]==len(want) and s["written"]==sum(map(len,want.values()))
        assert len([t for t in j.target.rglob("*") if t.is_file()])==len(want)
        again=j.run(p,"resume")
        assert again["candidates"]==r["candidates"] and again["receipts"]==r["receipts"]
        assert again["summary"]["carve_selection"]==scope and j.src.read_bytes()==raw
        return r


def controls(exe,old):
    raw,items=members()
    table=[
        ("--scan-block 0",[0]),
        ("--scan-block 1",[4096]),
        ("--scan-block 2",[]),
        ("--scan-block 3",[12288]),
        ("--scan-from 1 --scan-to 2",[4096]),
        ("--scan-from 1 --limit 1",[4096]),
        ("--limit 2 --scan-to 1",[0]),
        ("--scan-from 2 --limit 2",[12288]),
        ("--scan-to 0",list(items)),
        ("--limit 0",list(items)),
        ("--min-size 545",[4096,12288]),
        ("--min-size 6000",[4096]),
        ("--max-size 520",[]),
        ("--max-size 544",[0]),
        ("--min-size 6230",[]),
    ]
    def previous(args):
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            src,out=root/"in",root/"out"
            src.write_bytes(raw)
            src.chmod(0o400)
            out.mkdir()
            p=subprocess.run([old,src,"--blocksize","4096","--json","--recover",out,*args.split()],
                             capture_output=True,timeout=30,check=True)
            rows=[json.loads(z) for z in p.stdout.splitlines() if z.startswith(b"{")]
            hits=sorted(v["block"]*4096 for v in rows if v.get("type")=="gzip")
            files=sorted(f.read_bytes() for f in out.rglob("*") if f.is_file())
            assert src.read_bytes()==raw
            return hits,files
    divergent=0
    for args,positions in table:
        wanted={k:items[k] for k in positions}
        r=verify(exe,raw,wanted,*args.split())
        scope=r["summary"]["carve_selection"]
        assert scope["discovery"]==scope["starts"]
        if "size" in args:
            assert scope["excluded_size"]==len(items)-len(wanted)
        if old:
            hits,files=previous(args)
            assert hits==positions,(args,hits,positions)
            if "size" in args:
                assert files==sorted(items.values())
                divergent+=int(files!=sorted(wanted.values()))
            else:
                assert files==sorted(wanted.values())
    if old:
        assert divergent==5
        assert previous("--scan-block 9")==([0],[items[0]])
        assert previous("--scan-from 1 --limit 2")[0]==[4096,12288]
        print("FC09c frozen CLI",len(table),"hit sets, 5 filtered output differences, 2 range differences",flush=True)
    verify(exe,raw,{4096:items[4096]},"--scan-from",1,"--limit",2,read=(4096,8192))
    verify(exe,raw,{4096:items[4096]},"--min-size",6223,"--max-size",6223)
    verify(exe,raw,{4096:items[4096]},"--scan-block",1,"--blocksize",4096,"--window",1,read=(4096,4096))
    print("FC09c",len(table),"hit sets, inclusive lengths, two-block start window and one-byte reads",flush=True)


def boundaries(exe):
    raw,items=members()
    b=items[0]
    for bs in (512,1024,2048,4096,65536):
        pos=2*bs-1
        image=bytes(pos)+b+bytes(bs)+b
        verify(exe,image,{pos:b},"--blocksize",bs,"--scan-block",1,read=(bs,bs))
        verify(exe,image,{pos:b},"--blocksize",bs,"--scan-to",2,read=(0,2*bs))
        shifted=bytes(71)+image
        verify(exe,shifted,{pos+71:b},"--read",f"71:{len(image)}","--blocksize",bs,"--scan-block",1,read=(bs+71,bs))
    short=gzip.compress(b"end",mtime=0)
    verify(exe,bytes(8192)+short,{8192:short},"--scan-block",2,read=(8192,len(short)))
    verify(exe,raw,{},"--read","4096:4096","--scan-block",0,read=(4096,4096))
    verify(exe,raw,{0:b},"--scan-block",0,"--max-candidates",1)
    with TemporaryDirectory() as tmp:
        d=Path(tmp)
        j=Pair(exe,d,raw)
        for bad in ("--scan-block -1","--scan-block 9","--scan-block 9223372036854775807",
                    "--scan-block 1 --limit 2","--scan-block 1 --scan-to 0","--scan-from 2 --scan-to 2",
                    "--scan-from 4 --scan-to 1","--scan-from 5","--scan-to 6","--limit -1",
                    "--max-size -1","--min-size 55 --max-size 54","--min-size -1","--blocksize 33 --scan-block 0",
                    "--carve-raw-fragments --scan-block 0","--driver ext4 --min-size 9"):
            j.plan(PREVIEW,*GZIP,*bad.split(),fail=True)
        assert not list(j.work.iterdir())
        est,r=j.check(*GZIP,"--min-size",6000,"--scan-from",1)
        assert est["files"]==1 and est["bytes"]==len(items[4096])
    print("FC09c five widths, offset grant, boundary crossings, short last block, report and invalid requests",flush=True)


def partition_selection(exe):
    # Block zero is the first byte of a selected partition. A block number
    # that exists on the parent disk can still be invalid in that partition.
    data,items=members()
    disk=bytearray(65536)
    struct.pack_into("<B3sB3sII",disk,446,0,bytes(3),0x83,bytes(3),8,40)
    disk[510:512]=b"\x55\xaa"
    disk[4096:4096+len(data)]=data
    disk[24576:24576+len(items[0])]=items[0]
    for i in (0,1,3):
        off=4096+i*4096
        verify(exe,disk,{off:items[i*4096]},"--partition","1","--scan-block",i,read=(off,4096))
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),disk)
        p=j.plan(*GZIP,"--partition","1","--scan-block",5)
        j.run(p,fail=True)
        assert not list(j.target.iterdir())
    print("FC09c 3 partition-relative start blocks and parent-only block denied",flush=True)

def context(exe):
    # Two genuine checksum endings. Hiding one cannot authenticate the other.
    two=bytearray(record())
    for end in (512,len(two)):
        struct.pack_into(">II",two,end-16,0xC02893E8,0)
        struct.pack_into(">Q",two,end-8,zlib.crc32(two[:end-8]))
    for flags in (("--max-size",512),("--min-size",513)):
        report=verify(exe,two,{},*flags,driver=LUCENE,full=True)
        x,=report["candidates"]
        assert x["grade"]=="ambiguous" and x["disposition"]=="withheld"
        assert report["summary"]["carve_selection"]["excluded_size"]==1
    buf=io.BytesIO()
    with zipfile.ZipFile(buf,"w",zipfile.ZIP_STORED) as f:
        f.writestr("demo",Random(4).randbytes(8600))
    z=buf.getvalue()
    assert zipfile.ZipFile(io.BytesIO(z)).testzip() is None
    disk=bytes(53)+z
    zr=("--driver","zip")
    verify(exe,disk,{53:z},"--scan-block",0,driver=zr,full=True)
    report=verify(exe,disk,{},"--scan-block",2,driver=zr,full=True)
    assert report["summary"]["carve_selection"]["outside_start"]==1
    # The first allowed byte can be the last byte of a block.
    leaf=record()
    raw=bytes(4095)+leaf*2
    verify(exe,raw,{4095:leaf},"--scan-block",0,driver=LUCENE,full=True)
    verify(exe,raw,{4095+len(leaf):leaf},"--scan-block",2,driver=LUCENE,full=True)
    print("FC09c two independent checksum endings, archive origin before footer and split headers",flush=True)


def restarts(exe,worker):
    from restart import Job, compare
    valid=gzip.compress(Random(18).randbytes(104),mtime=0)
    small=gzip.compress(b"short",mtime=0)
    disk=small+bytes(4096-len(small))+bytes((4<<20)-5)+(small+valid)*40
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"src"
        src.write_bytes(disk)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        flags=(*GZIP,"--min-size",len(valid),"--scan-from",1)
        direct=None
        for phase in ("direct","batch","validation-batch","published"):
            j=Job(exe,worker,root/phase,spec,flags)
            p=j.plan()
            if phase=="direct":
                j.call("run",p)
            else:
                before=j.stop(p,phase)
                if phase=="batch":
                    assert before["summary"]["scanned"]==4<<20
                    assert before["summary"]["unscanned"]==len(disk)-(4<<20)-4096
                elif phase=="validation-batch":
                    assert before["summary"]["carve_selection"]["excluded_size"]==16
                j.call("resume",p)
            r=j.report(p)
            s=r["summary"]
            assert s["carve_selection"]["excluded_size"]==40
            assert s["scanned"]==len(disk)-4096 and s["unscanned"]==0
            assert j.files(p,r)==[valid]*40
            if direct is not None:compare(r,direct)
            else:direct=r
        denied=Job(exe,worker,root/"denied",spec,flags)
        p=denied.plan()
        p["request"]["carve_filter"]["from"]=0
        f=denied.root/(p["id"]+".json")
        f.write_text(json.dumps(p))
        denied.call("run",p,fail=True)
        assert not list(denied.work.iterdir()) and not list(denied.out.iterdir())
    print("FC09c 3 process exits, 40 skipped, 40 delivered, changed origin denied",flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("unprivileged remote test host with assertions only")
    exe=Path(sys.argv[1]).resolve()
    controls(exe,Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)
    boundaries(exe)
    context(exe)
    partition_selection(exe)
    if os.getenv("DRE_RESTART_TEST"):
        restarts(exe,os.environ["DRE_RESTART_TEST"])

"""EROFS physical LZ4 clusters, full and compact indexes against original bytes."""
import os
from pathlib import Path
from random import Random
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from btrfsset import index
from erofs import ARGS, B, make, trial, verify, checksum, u16, u32, put16, put32
from selectfiles import Job
from storage import storage_job, striped


def inputs():
    files={"v"+str(i):Random(80+i).randbytes(1700)+b"w456"*i*4096+bytes(3200)+Random(239+i).randbytes(7100)
           for i in range(1,15)}
    files.update({"file":Random(10).randbytes(5000)+b"abc"*8000+bytes(8192)+Random(137).randbytes(4096),
                  "short":b"data","empty":b"","plain":Random(41).randbytes(9351),"full":b"d"*262144})
    files["alias"]=files["file"]
    return files


def parts(exe,raw,files,key,lost,off=None):
    opts=["--allow-partial"]
    if off is not None:
        opts.extend(["--gap",f"{off}:1"])
    r,b=trial(exe,raw,*opts)
    paths=index(r)
    item=paths[key]
    assert item["grade"]=="partial" and item["readable"]==len(files[key])-lost["length"],item["grade"]
    count=0
    for receipt,body in zip(r["receipts"],b,strict=True):
        if receipt["candidate_id"]!=item["id"]:
            continue
        start=receipt["logical"]["offset"]
        assert body==files[key][start:start+len(body)]
        assert start+len(body)<=lost["offset"] or start>=lost["offset"]+lost["length"]
        count+=len(body)
    assert count==item["readable"] and files["plain"] in b


def check(exe,opts):
    files=inputs()
    raw,_=make(files,*opts,"--max-extent-bytes=65536")
    r,b=trial(exe,raw)
    paths=verify(r,b,files)
    assert paths["file"] is paths["alias"]
    x=paths["file"]
    runs=x["file"]["runs"]
    assert [a["state"] for a in runs]==["data","decoded","data"]
    lost=runs[1]
    assert lost["offset"]==B and lost["length"]>35000 and runs[2]["offset"]%B!=0
    head=lost["unit"]["inputs"][0]["physical"]
    assert x["content"][1]["decoding"]["output_sha256"]==digest(files["file"][B:runs[2]["offset"]])
    parts(exe,raw,files,"file",lost,head+2000)
    broken=bytearray(raw)
    broken[head:head+B]=bytes(B)
    parts(exe,bytes(broken),files,"file",lost)
    # A gap in certified padding also makes the stored unit incomplete.
    all_compressed=paths["full"]["file"]["runs"]
    assert len(all_compressed)==4 and all(x["length"]==65536 for x in all_compressed)
    middle=all_compressed[1]
    pos=middle["unit"]["inputs"][0]["physical"]
    dec=paths["full"]["content"][1]["decoding"]
    assert dec["prefix_padding"]>3000 and dec["input_sha256"]==digest(raw[pos:pos+B])
    parts(exe,raw,files,"full",middle,pos+100)
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        j=Job(exe,root,"erofs",raw)
        r,b=j.run("--include-live","--list-only","--save-index")
        assert not b
        r,b=j.run("--include-live","--from-index",r["summary"]["index_id"],"--object",x["file"]["key"]["object"],
                  "--match-sha256",digest(files["file"]))
        assert b==[files["file"]]
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        r,b=storage_job(exe,root,striped(root,raw,512,2),ARGS)
        compressed=[p["decoding"] for p in verify(r,b,files)["file"]["content"] if "decoding" in p]
        assert len(compressed)==1 and len(compressed[0]["inputs"])==8
    start=u32(raw,1064)*B+int(x["file"]["key"]["object"])*32
    layout=(u16(raw,start)>>1)&7
    assert layout==(1 if any("legacy" in t for t in opts) else 3)
    meta=start+(64 if u16(raw,start)&1 else 32)
    assert u16(raw,start+2)==0
    idx=meta+(16 if layout==1 else 8)
    mutations=[(start+16,8,32),(meta+6,1,16),(meta+4,4,16),(idx,3 if layout==1 else 0x3000,16)]
    if layout==1:
        mutations.extend([(idx+4,0,32),(idx+12,1,32),(idx+16+4,7,16),(idx+16+6,0,16),(idx+16+2,999,16)])
    else:
        mutations.extend([(idx+4,0xffffffff,32),(idx+8,0x2009,16),(idx+10,0x2000,16)])
    for off,value,bits in mutations:
        broken=bytearray(raw)
        (put16 if bits==16 else put32)(broken,off,value)
        bad=checksum(broken)
        assert bad!=raw
        r,b=trial(exe,bad)
        assert "file" not in index(r) and "alias" not in index(r) and files["plain"] in b,(opts,off-idx)
    print("ER02",layout,opts,19,"objects",sum(len(v) for k,v in files.items() if k!="alias"),
          "bytes, withheld",lost["length"],"and",middle["length"],"bad indexes",len(mutations))


if __name__=="__main__":
    if os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or not __debug__:
        raise RuntimeError("use isolated unprivileged lab")
    binary=Path(sys.argv[1]).resolve()
    for opts in [("-zlz4",),("-zlz4hc","-Elegacy-compress"),("-zlz4","-Eforce-inode-extended"),
                 ("-zlz4hc","-Elegacy-compress,force-inode-extended")]:
        check(binary,opts)

"""Independent fragment paths on new images only, in the dedicated lab."""
import os
from pathlib import Path
import re
import json
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from ext4 import tool
from lucene import make
from rawtree import BASE, fixture, leaf, put, prior, recover

METHOD = BASE[:-1]+["raw-leaves"]
OLD = ["--orphan-leaf-recovery"]


def without_parents(dense):
    script = Path(__file__).with_name("create-prior-tree.sh")
    args = ["sudo","-n","unshare","--mount","--propagation","private","/bin/bash","-s","--"]
    if dense:
        args.append("dense")
    p = subprocess.run(args, input=script.read_bytes(), capture_output=True, timeout=120)
    assert p.returncode==0,p.stderr[-800:]
    raw, data = p.stdout.split(b"\n",1)
    evidence = json.loads(raw)
    assert len(data)==128<<20
    original = data[:64<<20]
    locations = evidence["locations"]
    with TemporaryDirectory() as d:
        disk=Path(d)/"cold"
        disk.write_bytes(original)
        disk.chmod(0o400)
        rows=tool("debugfs","-R","dump_extents /lost",disk).decode().splitlines()[1:]
        assert disk.read_bytes()==original
    indexes, leaves, blocks = [], [], []
    width = 4096
    for line in rows:
        level,depth,nth,entries,start,end,physical,*rest=map(int,re.findall(r"\d+",line))
        if level<depth:
            (leaves if level+1==depth else indexes).append(physical*width)
        else:
            assert start==end==len(blocks)*(1 if dense else 2) and rest==[physical,1]
            blocks.append(physical*width)
    assert blocks==locations and len(blocks)==1536 and indexes and len(leaves)>1
    assert len(set(blocks+leaves+indexes))==len(blocks+leaves+indexes)
    prefix=b"" if dense else bytes(width)
    body=prefix.join(original[p:p+width] for p in blocks)[:evidence["length"]]
    assert digest(body)==evidence["sha256"]
    # The search receives only the surviving pages and original data in
    # their true locations. Remove the journal, volume headers, inode and
    # all higher levels, including any historical copies, from this view.
    view=bytearray(len(original))
    for pos in blocks+leaves:
        view[pos:pos+width]=original[pos:pos+width]
    assert body not in view
    for pos in indexes:
        assert view[pos:pos+width]==bytes(width)
    marks=[]
    for at in range(0,len(view),width):
        if view[at:at+2]==b"\x0a\xf3":
            magic,entries,capacity,level=struct.unpack_from("<4H",view,at)
            if capacity==340 and entries:
                assert level==0
                marks.append(at)
    assert sorted(leaves)==marks
    return view,body,locations,leaves


def kernel(exe,legacy):
    image,body,places,leaves=without_parents(True)
    width=4096
    recover(exe,image,width,expected=[])
    assert not trial(exe,image,["lucene"])[2]
    for lead in (0,351):
        source=bytes(lead)+image
        s,items,r=recover(exe,source,width,"--read",f"{lead}:{len(image)}",method=METHOD,expected=[body])
        assert s["status"]=="completed" and len(items)==1
        assert [p["physical"] for p in items[0]["content"]]==[x+lead for x in places]
        proof=" ".join(y["reason"] for y in items[0]["evidence"] if y["check"]=="prior extent pages")
        assert all(f"{pos}/0/{digest(image[pos:pos+width])}" in proof for pos in leaves)
        if legacy:
            assert prior(legacy,source,width,offset=lead,extra=OLD)[1]==[body]
        print("ET07 unparented Linux extents",len(places),"pages",len(leaves),"bytes",len(body),
              "origin",lead,"legacy",bool(legacy),flush=True)
    for addr in (leaves[1],places[905]):
        recover(exe,image,width,"--gap",f"{addr+57}:1",method=METHOD,expected=[])
        damaged=image.copy()
        damaged[addr]^=1
        recover(exe,damaged,width,method=METHOD,expected=[])
        if legacy:
            assert prior(legacy,damaged,width,extra=OLD)[1]==[]
    print("ET07 no full output after losing a leaf or a payload block",flush=True)


def compare_legacy(exe,legacy,data,n,want):
    _,c,_=recover(exe,data,n,method=METHOD,expected=want)
    if legacy:
        files=prior(legacy,data,n,extra=OLD)[1]
        assert files==sorted(want),(len(c),len(files),len(want))
    return c


def choices(exe,legacy):
    for n in (1024,2048,4096,8192,16384,32768,65536):
        data,body=fixture(n)
        # Full tree and its independent leaves give one mapping.
        [x]=compare_legacy(exe,legacy,data,n,[body])
        assert len([p for p in x["evidence"] if p["check"]=="prior extent pages"])==2
        put(data,n,4,bytes(n))
        # A nearer page with incorrect bytes precedes the correct branch.
        put(data,n,2,leaf(n,[(4,9,1),(5,15,1)]))
        put(data,n,9,b"W"*n)
        [x]=compare_legacy(exe,legacy,data,n,[body])
        assert [v["physical"]//n for v in x["content"] if v["state"]=="data"]==[19,12,8,15]
        # Keep page aliases together. A physical copy of the tail is separate.
        put(data,n,6,leaf(n,[(4,8,1),(5,15,1)]))
        put(data,n,7,leaf(n,[(4,8,1),(5,16,1)]))
        put(data,n,16,body[5*n:])
        c=compare_legacy(exe,legacy,data,n,[body,body])
        assert [x["content"][-1]["physical"]//n for x in c]==[15,16]
        assert [sum(y["check"]=="prior extent pages" for y in x["evidence"]) for x in c]==[2,1]
        assert all(any(y["check"]=="prior leaf chains" and y["result"]=="multiple" for y in x["evidence"]) for x in c)
        recover(exe,data,n,"--directory","unknown",method=METHOD,expected=[])
        # Two anchors with different locations may share a successor.
        put(data,n,7,bytes(n))
        put(data,n,6,leaf(n,[(0,20,1),(2,12,1),(3,22,32769)]))
        put(data,n,20,body[:n])
        c=compare_legacy(exe,legacy,data,n,[body,body])
        assert sorted(x["content"][0]["physical"]//n for x in c)==[19,20]
        # All overlapping intervals must agree on physical identity and type.
        data,body=fixture(n)
        put(data,n,4,bytes(n))
        put(data,n,3,leaf(n,[(2,12,1),(3,22,32769),(4,8,1),(5,15,1)]))
        compare_legacy(exe,legacy,data,n,[body])
        put(data,n,13,body[2*n:3*n])
        for rows in (
            [(2,13,1),(3,22,32769),(4,8,1),(5,15,1)],
            [(2,12,1),(3,23,32769),(4,8,1),(5,15,1)],
            [(2,12,1),(4,8,1),(5,15,1)],
            [(4,8,1),(5,15,1),(6,1,1)],
            [(4,8,1),(5,15,1),(6,19,1)],
        ):
            put(data,n,3,leaf(n,rows))
            compare_legacy(exe,legacy,data,n,[])
        # Cross-leaf unknown bytes cannot silently become a sparse hole.
        put(data,n,1,leaf(n,[(0,19,1),(2,12,1)]))
        put(data,n,3,leaf(n,[(4,8,1),(5,15,1)]))
        compare_legacy(exe,legacy,data,n,[])
    print("ET07 seven sizes, alternate paths, earlier false branch, aliases, shared suffix, full overlap and gap rejection",flush=True)


def endpoints(exe):
    import zlib
    n=1024
    short=make(b"BlockTreeTermsDict",9,b"A"*92)
    raw=short+b"X"*(n+56-len(short))+struct.pack(">II",0xc02893e8,0)
    long=raw+struct.pack(">Q",zlib.crc32(raw))
    disk=bytearray(n*16)
    put(disk,n,1,leaf(n,[(0,10,1)]))
    put(disk,n,2,leaf(n,[(1,7,1)]))
    put(disk,n,10,long[:n])
    put(disk,n,7,long[n:])
    _,c,_=recover(exe,disk,n,method=METHOD,expected=[])
    assert [x["file"]["size"] for x in c]==[len(short),len(long)]
    assert all(x["file"]["require_digest"] for x in c)
    for value in (short,long):
        recover(exe,disk,n,"--match-sha256",digest(value),method=METHOD,expected=[value])
    recover(exe,disk,n,"--max-record",n,method=METHOD,expected=[])
    print("ET07 two endings across leaves, independent digests and exact block cap",flush=True)


def many(exe,worker):
    from restart import Job,compare
    n,count=1024,129
    body=make(b"BlockTreeTermsDict",3,b"H"*(n+74))
    data=bytearray(n*(count*2+9))
    put(data,n,1,leaf(n,[(0,2,1)]))
    put(data,n,2,body[:n])
    for i in range(count):
        put(data,n,i+3,leaf(n,[(1,5+count+i,1)]))
        put(data,n,5+count+i,body[n:])
    with TemporaryDirectory() as d:
        root=Path(d)
        source=root/"disk"
        source.write_bytes(data)
        source.chmod(0o400)
        spec=dict(members=[dict(id="data",path=str(source))],target="data")
        def job(name):
            return Job(exe,worker,root/name,spec,[*METHOD,"--prior-block-size",n])
        opts=["--save-index","--match-sha256",digest(b"hold back all deliverables"),"--max-candidates",count]
        def run(name,stop=False):
            j=job(name)
            p=j.plan(*opts)
            if stop:
                part=j.stop(p,"filesystem-batch")
                assert len(part["candidates"])==128
                j.call("resume",p)
            else:
                j.call("run",p)
            r=j.report(p)
            assert len(r["candidates"])==count and not r.get("receipts")
            j.call("resume",p)
            compare(j.report(p),r)
            return j,r
        j,ref=run("direct")
        other,r=run("restart",True)
        compare(ref,r)
        target=ref["candidates"][-1]["id"]
        p=j.plan("--from-index",ref["summary"]["index_id"],"--candidate",target,"--match-sha256",digest(body))
        j.call("run",p)
        assert j.files(p,j.report(p))==[body]
        b=job("small")
        p=b.plan("--max-candidates",count-1)
        for command in ("run","resume"):
            b.call(command,p,fail=True)
            assert b.report(p)["summary"]["status"]=="budget_exhausted" and not b.output(p).exists()
        assert source.read_bytes()==data
    print("ET07 129 valid leaf mappings, stopped at 128, restarted and selected last from index, budget 128 refused",flush=True)


if __name__=="__main__":
    assert os.environ.get("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    exe=Path(sys.argv[1]).resolve()
    legacy=Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None
    choices(exe,legacy)
    endpoints(exe)
    if worker:=os.environ.get("DRE_RESTART_TEST"):
        many(exe,Path(worker).resolve())
    if os.environ.get("DRE_PRIVATE_MOUNT")=="1":
        kernel(exe,legacy)

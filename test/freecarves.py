"""Cross-check only-free carving independently of filesystem delivery."""
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record, run_job
import lucene


def capture(args):
    return subprocess.check_output(args,stderr=subprocess.PIPE,timeout=35,text=True)


def xfs_files(files,need=64):
    """Build an offline image without mounting. Report independently mapped blocks."""
    with TemporaryDirectory() as d:
        root=Path(d)
        source,proto=root/"fs",root/"proto"
        with source.open("xb") as f:
            f.truncate(384<<20)
        lines=["boot","0 0","d--755 0 0"]
        keys={}
        for i,(key,b) in enumerate(files.items()):
            name=f"p{i:02d}"
            t=root/name
            assert not any(c.isspace() for c in str(t))
            t.write_bytes(b)
            lines.append(f"{name} ---644 0 0 {t}")
            keys[name]=key
        proto.write_text("\n".join(lines+["$",""]))
        capture(["mkfs.xfs","-f","-q","-b","size=4096","-m","crc=1,reflink=1",
                 "-d","agcount=4","-p",proto,source])
        def db(*cmds):
            return capture(["xfs_db","-r",*(x for cmd in cmds for x in ("-c",cmd)),source])
        sb=db("sb 0","p agblocks blocksize")
        per=int(re.search(r"agblocks = (\d+)",sb)[1])
        assert per*4096*4==source.stat().st_size and "blocksize = 4096" in sb
        def at(ag,block):
            return (int(ag)*per+int(block))*4096
        mapped={}
        data=bytearray(source.read_bytes())
        for name,key in keys.items():
            info=db("path /"+name,"bmap -d","print core.size")
            ag,block,count=re.findall(r"data offset 0 startblock \d+ \((\d+)/(\d+)\) count (\d+) flag 0",info)[0]
            pos=at(ag,block)
            assert data[pos:pos+len(files[key])]==files[key]
            assert int(count)*4096>=len(files[key]) and "core.size = "+str(len(files[key])) in info
            mapped[key]=pos
        places=[]
        for ag,num,size in re.findall(r"^ *(\d+) +(\d+) +(\d+) *$",db("freesp -d"),re.M):
            if int(size)>=need+2:
                places.append(at(ag,int(num)+1))
        assert places and not any(data[places[-1]:places[-1]+need*4096])
        return data,mapped,places[-1]

def run(exe,name,data,*flags,live=False,driver="lucene"):
    with TemporaryDirectory() as tmp:
        args=["--driver",name,"--driver",driver,"--free-carves-only",*flags]
        if live: args+=["--include-live"]
        s,c,r=run_job(exe,Path(tmp),data,args)
        assert all(("carve_space" in x)==(x["driver"]==driver) for x in c)
        hits={x["region"]["offset"]:x for x in c if x["driver"]==driver}
        for x in hits.values():
            assert x["carve_space"]["driver"]["name"]==name
            if x["carve_space"]["state"]!="free":
                assert x["disposition"]=="withheld" and x["carve_space"]["blocker"]["length"]>0
                assert all(z["candidate_id"]!=x["id"] for z in r)
        return s,hits,[x for x in c if x["driver"]==name],r


def placements(name):
    from ext4 import tool
    body=record()
    if name=="xfs":
        data,live,free=xfs_files({"x":body})
        return data,live["x"],free,None
    if name in ("ext4","ntfs"):
        with TemporaryDirectory() as d:
            volume,original=Path(d)/"disk",Path(d)/"original"
            original.write_bytes(body)
            with volume.open("xb") as f:
                f.truncate(48<<20)
            if name=="ext4":
                tool("mkfs.ext4","-Fq","-b",4096,volume)
                tool("debugfs","-w","-R",f"write {original} /live",volume)
                info=tool("dumpe2fs",volume).decode()
                runs=re.search(r"^  Free blocks: (.*)$",info,re.M)[1]
                free=next(int(m[1])*4096 for m in re.finditer(r"(\d+)-(\d+)",runs) if int(m[2])-int(m[1])>42)
                gap=int(re.search(r"Block bitmap at (\d+)",info)[1])*4096+7
            else:
                tool("mkntfs","-Q","-F","-s",512,"-c",4096,volume)
                tool("ntfscp",volume,original,"/live")
                bitmap=tool("ntfscat","-i",6,volume)
                free=bitmap.index(bytes(8),32)*8*4096
                cluster=int(re.search(rb"^\s+0\s+(\d+)\s+\d+\s*$",tool("ntfscluster","-I",6,volume),re.M)[1])
                gap=cluster*4096+free//4096//8
            data=bytearray(volume.read_bytes())
            return data,data.index(body),free,gap
    if name=="hfsplus":
        import hfsplus
        raw=bytearray(hfsplus.image("plus"))
        live=raw.index(b"archive"*2052)
        start=1024
        unit=hfsplus.u32(raw,start+40)
        bitmap=hfsplus.u32(raw,start+112+16)*unit
        length=hfsplus.u32(raw,start+112+20)*unit
        assert length>=2048
        pos=raw.index(bytes(8),bitmap+8,bitmap+length)
        free=(pos-bitmap)*8*unit
        assert 0<free<len(raw)-65536
        return raw,live,free,pos
    from fat import fixture,get,originals
    raw=bytearray(fixture("32" if name=="fat" else "exfat"))
    live=raw.index(originals()["project/pieces.dat"][:4096])
    if name=="fat":
        table=get(raw,14,2)*512
        size=get(raw,36,4)*512
        heap=table+size*2
        unit=raw[13]*512
        idx=next(i for i in range(256,(len(raw)-heap)//unit-64,64)
                 if all(raw[p+i*4:p+i*4+256]==bytes(256) for p in (table,table+size)))
        return raw,live,heap+(idx-2)*unit,table+idx*4
    unit=1 << (raw[108]+raw[109])
    heap=get(raw,88,4)<<raw[108]
    root=heap+(get(raw,96,4)-2)*unit
    slot,=[i for i in range(root,root+unit,32) if raw[i]==0x81]
    bitmap=heap+(get(raw,slot+20,4)-2)*unit
    pos=raw.index(bytes(8),bitmap+8,bitmap+get(raw,slot+24,8))
    return raw,live,heap+(pos-bitmap)*8*unit,pos

def verify_allocations(exe):
    body=record()
    for name in ("ext4","ntfs","fat","exfat","hfsplus","xfs"):
        raw,live,free,gap=placements(name)
        raw[live:live+len(body)]=body
        raw[free:free+len(body)]=body
        if name=="xfs":
            gap=3*(len(raw)//4)+int.from_bytes(raw[102:104],"big")+3
        s,hits,files,r=run(exe,name,raw)
        assert set(hits)=={live,free}
        assert hits[live]["carve_space"]["state"]=="used" and hits[live]["disposition"]=="withheld"
        assert hits[free]["carve_space"]["state"]=="free" and hits[free]["disposition"]=="complete"
        assert [z["sha256"] for z in r if z["candidate_id"]==hits[free]["id"]]==[digest(body)]
        s,hits,_,r=run(exe,name,raw,"--gap",f"{gap}:1")
        assert hits[free]["carve_space"]["state"]=="unknown" and s["status"]=="partial"
        assert hits[live]["carve_space"]["state"] in ("unknown","used")
        if name=="fat":
            raw[gap:gap+4]=b"\xff\xff\xff\x0f"
            s,hits,_,r=run(exe,name,raw)
            assert hits[free]["carve_space"]["state"]=="conflict" and s["status"]=="partial"
        if name in ("ext4","ntfs"):
            s,hits,_,r=run(exe,name,b"/"*83+raw,"--read",f"83:{len(raw)}","--match-sha256",digest(body))
            assert hits[free+83]["carve_space"]["state"]=="free" and hits[live+83]["carve_space"]["state"]=="used"
            assert s["digest_checks"]==2 and s["digest_matches"]==len(r)==1
        print("FC07a",name,"mapped",live,"free",free,"metadata gap withheld",flush=True)


def claimed(exe):
    from ext4 import kernel_image
    data=bytearray(kernel_image("xfs-join"))
    body=record()
    at=data.index(body)
    tail=lucene.make(b"Lucene90CompoundData",1,b"tail"*81)
    extra=at+len(body)+4
    assert data[extra:extra+len(tail)]==bytes(len(tail))
    data[extra:extra+len(tail)]=tail
    s,hits,files,r=run(exe,"xfs",data,"--check-stream","lucene")
    assert len(hits)==2 and len(files)==len(r)==1 and r[0]["sha256"]==digest(body)
    assert all(x["carve_space"]["state"]=="claimed" for x in hits.values())
    assert s["withheld"]==2 and s["stream_records"]==1 and s["written"]==len(body)
    assert r[0]["candidate_id"]==files[0]["id"] and files[0]["region"]["length"]==len(body)
    print("FC07a XFS deletion, independently found body and tail, 1 mapped delivery",flush=True)


def endings(exe):
    body=record()
    other=lucene.make(b"Lucene90CompoundData",2,b"part"*256)
    live={"perfect":body,"truncated":other[:-8]}
    data,loc,free=xfs_files(live)
    # Complete a checksum after EOF, in the final allocated block. This
    # must never grow the file or appear in its logical stream.
    at=loc["truncated"]
    data[at+len(other)-8:at+len(other)]=other[-8:]
    data[free:free+len(body)]=body
    s,hits,files,r=run(exe,"xfs",data,"--check-stream","lucene",live=True)
    assert len(files)==2 and len(hits)==len(r)==3
    assert sorted(x["sha256"] for x in r)==sorted(map(digest,[body,body,other[:-8]]))
    assert hits[at]["carve_space"]["state"]=="used" and hits[at]["grade"]=="verified"
    assert hits[free]["carve_space"]["state"]=="free" and s["streams_checked"]==2
    short,=[f for f in files if f["file"]["size"]==len(other)-8]
    assert all(x["grade"]!="verified" for x in short["stream_check"].get("records") or [])
    print("FC07a XFS end of file vs raw checksum, distinct second copy preserved",flush=True)


def striped_job(exe,worker):
    from storage import striped
    from restart import Job,compare
    raw,at,free,_=placements("ext4")
    body=record()
    raw[free:free+len(body)]=body
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=striped(root,raw,4096,4)
        args=["--driver","ext4","--driver","lucene","--free-carves-only"]
        ref=None
        for stage in ("direct","validated","published"):
            job=Job(exe,worker,root/stage,spec,args)
            p=job.plan()
            if stage!="direct":
                job.stop(p,stage)
                job.call("resume",p)
            else: job.call("run",p)
            r=job.report(p)
            assert job.files(p,r)==[body]
            states={x["region"]["offset"]:x["carve_space"]["state"] for x in r["candidates"]}
            assert states=={at:"used",free:"free"}
            if ref is not None: compare(r,ref)
            else: ref=r
            job.call("resume",p)
            compare(job.report(p),r)
    print("FC07a striped ext4 free carve, validation and publication restarts",flush=True)

def fat_origin(exe):
    from fat import get
    with TemporaryDirectory() as d:
        volume=Path(d)/"fat"
        with volume.open("xb") as f:
            f.truncate(32<<20)
        capture(["mkfs.fat","-a","-F","16","-R","3","-s","8","-S","512",volume])
        raw=bytearray(volume.read_bytes())
    unit=raw[13]*512
    root=(get(raw,14,2)+get(raw,22,2)*raw[16])*512
    start=root+get(raw,17,2)*32
    assert unit==4096 and start%unit!=0
    at=start+unit*8
    raw[root:root+11]=b"\xe5ELETED BIN"
    raw[root+11]=32
    raw[root+26:root+28]=(10).to_bytes(2,"little")
    raw[root+28:root+32]=(100).to_bytes(4,"little")
    raw[at:at+100]=b"f"*100
    short=lucene.make(b"Lucene90CompoundData",1,b"C"*110)
    for i in (at-256,at+unit-256,at+unit):
        raw[i:i+len(short)]=short
    s,hits,files,r=run(exe,"fat",raw)
    states={k-at:v["carve_space"]["state"] for k,v in hits.items()}
    print("FC07a FAT16 grid",start%unit,states,len(files),len(r))
    assert states=={-256:"free",unit-256:"claimed",unit:"free"}
    assert len(files)==1 and sorted(x["sha256"] for x in r)==sorted(map(digest,[b"f"*100,short,short]))


def fragments(exe):
    raw,at,free,_=placements("ext4")
    body=record()
    raw[free:free+len(body)]=body
    s,h,_,r=run(exe,"ext4",raw,"--allow-partial","--gap",f"{at+110}:3","--gap",f"{free+110}:3")
    assert h[at]["disposition"]=="withheld" and h[free]["disposition"]=="fragments"
    assert s["status"]=="partial" and len(r)==2
    assert all(x["candidate_id"]==h[free]["id"] for x in r)
    assert sorted(x["sha256"] for x in r)==sorted(map(digest,[body[:110],body[113:]]))
    for options in (["--directory","reports"],["--max-record",len(body)-1]):
        s,h,_,r=run(exe,"ext4",raw,*options)
        assert h[free]["carve_space"]["state"]=="free" and not r
    print("FC07a gaps, fragments only in free copy, directory and range limits",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("DRE_PRIVATE_MOUNT")=="1"
    exe=Path(sys.argv[1]).resolve()
    verify_allocations(exe)
    claimed(exe)
    endings(exe)
    fat_origin(exe)
    fragments(exe)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        striped_job(exe,Path(worker))

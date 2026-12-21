"""Independent EROFS device-slot, directory and chunk mapping oracles."""
from pathlib import Path
import json
import os
from random import Random
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from btrfsset import index
from ext4 import tool
from extmeta import crc, put16, put32, u16, u32
from selectfiles import Job
from storage import storage_job, striped

B=4096
ARGS=["--driver","erofs","--include-live"]


def checksum(data):
    put32(data,1028,0)
    put32(data,1028,crc(data[1024:B]))
    return bytes(data)


def records(entries):
    head=bytearray()
    text=bytearray()
    for name,nid,kind in sorted(entries):
        head+=struct.pack("<QHBB",nid,12*len(entries)+len(text),kind,0)
        text+=name
    return head+text


def mini():
    disk=bytearray(3*B)
    put32(disk,1024,0xe0f5e1e2)
    put32(disk,1032,3)
    disk[1036]=12
    put16(disk,1038,36)
    put32(disk,1040,14)
    put32(disk,1060,3)
    put32(disk,1104,4)
    disk[1072:1088]=bytes(range(16))
    def ino(nid,mode,links,size,layout,start=0xffffffff,payload=b""):
        at=nid*32
        struct.pack_into("<HHHHIIII",disk,at,layout<<1,0,mode,links,size,0,start,nid)
        disk[at+32:at+32+len(payload)]=payload
    root=records([(b".",36,2),(b"..",36,2),(b"again",48,1),(b"empty",52,1),
                  (b"file",48,1),(b"refs",54,1),(b"tree",64,2)])
    ino(36,0o40755,3,len(root),2,payload=root)
    expected={}
    disk[B:2*B]=Random(1717).randbytes(B)
    disk[2*B:]=Random(7117).randbytes(B)
    suffix=b"last-19-bytes......"
    ino(48,0o100644,2,B+len(suffix),2,1,suffix)
    expected["file"]=expected["again"]=bytes(disk[B:2*B])+suffix
    ino(52,0o100644,1,0,0)
    expected["empty"]=b""
    ino(54,0o100644,1,2*B+7,4,0,struct.pack("<III",2,0xffffffff,2))
    expected["refs"]=bytes(disk[2*B:])+bytes(B)+bytes(disk[2*B:2*B+7])
    group=[(f"item{i}".encode(),74+i*2,1) for i in range(9)]
    sub=records([(b".",64,2),(b"..",36,2),*group])
    ino(64,0o40755,2,len(sub),2,payload=sub)
    for name,nid,_ in group:
        ino(nid,0o100644,1,len(name),2,payload=name)
        expected["tree/"+name.decode()]=name
    return checksum(disk),expected


def trial(exe,data,*opts,live=True):
    with TemporaryDirectory() as d:
        return Job(exe,Path(d),"erofs",data).run(*(["--include-live"] if live else []),*opts)


def verify(r,b,expected):
    data=index(r)
    assert set(data)==set(expected),(set(expected)-set(data),set(data)-set(expected),r["filesystems"])
    byid={rec["candidate_id"]:out for rec,out in zip(r["receipts"],b,strict=True)}
    assert len(byid)==len(b)==len({x["id"] for x in data.values()})
    for name,original in expected.items():
        x=data[name]
        assert x["grade"]=="mapped" and byid[x["id"]]==original,name
        assert any(p["proven"] and p["path"]==name for p in x["file"]["links"])
    assert r["filesystems"][0]["status"]=="completed"
    return data


def basic(exe):
    raw,expected=mini()
    r,b=trial(exe,raw)
    paths=verify(r,b,expected)
    assert paths["again"] is paths["file"] and len(b)==12
    assert [x["state"] for x in paths["refs"]["file"]["runs"]]==["data","known_zero","data"]
    assert not trial(exe,raw,live=False)[1]
    assert sorted(trial(exe,raw,"--directory","tree")[1])==sorted(v for k,v in expected.items() if k.startswith("tree/"))
    with TemporaryDirectory() as d:
        root=Path(d)
        j=Job(exe,root,"erofs",raw)
        r,b=j.run("--include-live","--list-only","--save-index")
        assert not b
        r,b=j.run("--include-live","--from-index",r["summary"]["index_id"],"--object","48")
        assert b==[expected["file"]]
    with TemporaryDirectory() as d:
        root=Path(d)
        r,b=storage_job(exe,root,striped(root,raw,512,2),ARGS)
        verify(r,b,expected)
    r,b=trial(exe,raw,"--allow-partial","--gap",f"{2*B+3}:1")
    damaged=index(r)["refs"]
    assert damaged["readable"]==len(expected["refs"])-2
    pieces=[]
    for p,body in zip(r["receipts"],b,strict=True):
        if p["candidate_id"]!=damaged["id"]:
            continue
        lo=p["logical"]["offset"]
        assert body==expected["refs"][lo:lo+len(body)]
        pieces.append((lo,len(body)))
    assert pieces==[(0,3),(4,4092),(4096,4096),(8192,3),(8196,3)],pieces
    print("ER01 independent 12 objects 13 paths, inline, dedup, sparse, 1 lost physical byte -> 2 gaps, stripe and index")


def invalid(exe):
    raw,expected=mini()
    root=36*32+32
    sub=64*32+32
    n=0
    for offset,value,fmt in [(1024,1,"I"),(1060,4,"I"),(1038,1,"H"),(1104,0x400,"I"),
            (root+8,83,"H"),(root+12,48,"Q"),(root+2*12,36,"Q"),
            (root+2*12+10,2,"B"),(root+12+8,84,"H"),(root+12+11,1,"B")]:
        mutant=bytearray(raw)
        struct.pack_into("<"+fmt,mutant,offset,value)
        r,b=trial(exe,checksum(mutant))
        assert not b,(offset,r["filesystems"])
        n+=1
    for i in (1024,1035,1094,1152,root+100):
        mutant=bytearray(raw);mutant[i]^=1
        assert not trial(exe,bytes(mutant))[1]
        assert not trial(exe,raw,"--gap",f"{i}:1")[1]
        n+=2
    for offset,value,fmt,omit in [(sub+12,52,"Q","subtree"),(48*32+6,3,"H","both"),
            (54*32+32,0,"I","refs"),(54*32+32,1,"I","ref-file"),
            (54*32+32,9,"I","refs"),(54*32+16,64,"I","refs")]:
        mutant=bytearray(raw)
        struct.pack_into("<"+fmt,mutant,offset,value)
        r,b=trial(exe,checksum(mutant))
        got=set(index(r))
        if omit=="subtree":
            assert got=={"file","again","empty","refs"}
        elif omit=="both":
            assert got==set(expected)-{"file","again"}
        elif omit=="ref-file":
            assert got==set(expected)-{"file","again","refs"}
        else:
            assert got==set(expected)-{"refs"}
        n+=1
    print("ER01 isolated",n,"header, directory, collision, parent, link, checksum or slot faults")


def tree():
    data={"file":Random(10).randbytes(5000)+b"abc"*8000+bytes(8192)+Random(137).randbytes(4096),
          "foo":b"x"*33,"empty":b"","report/数据.bin":Random(7).randbytes(33029),"zero":bytes(16384),
          "dir/nested/last":bytes(range(251))*17}
    for i in range(280):
        data[f"many/row-{i:04d}-abcdefghijklmnopqrstuv"]=Random(i).randbytes(21+i%50)
    data["alias"]=data["file"]
    return data


def make(files,*opts,external=False,block=4096):
    with TemporaryDirectory() as d:
        root=Path(d);src=root/"tree";disk=root/"disk";blob=root/"aux";out=root/"out"
        src.mkdir()
        for k,data in files.items():
            if k=="alias":
                continue
            path=src/k
            path.parent.mkdir(parents=True,exist_ok=True)
            path.write_bytes(data)
        if "alias" in files:
            (src/"alias").hardlink_to(src/"file")
        (src/"link").symlink_to("file")
        ext=[f"--blobdev={blob}"] if external else []
        tool("mkfs.erofs","-b",block,"-d0","-T","12345","-U","22ab4411-017f-4eab-a485-f4a818cb5010",
             "-x-1",*opts,*ext,disk,src)
        dev=[f"--device={blob}"] if external else []
        tool("fsck.erofs",*dev,f"--extract={out}",disk)
        for k,data in files.items():
            got=(out/k).read_bytes()
            if external and k=="zero" and not got:
                # erofs-utils 1.9.1 extract may leave an all-hole file
                # at length zero. Inspect and stream the same inode.
                assert data==bytes(16384)
                assert b"Size: 16384 " in tool("dump.erofs",*dev,"--path=/zero",disk)
                got=tool("dump.erofs",*dev,"--path=/zero","--cat",disk)
                print("ER01 all-hole length 16384 via dump.erofs --cat, fsck extraction length 0")
            assert got==data,k
        return disk.read_bytes(),blob.read_bytes() if external else None


def native(exe):
    files=tree()
    for opts,block in [([],4096),(["-Eforce-inode-extended"],4096),(["-Enoinline_data"],4096),
                       (["--chunksize=8192"],4096),(["--chunksize=4096"],1024)]:
        raw,_=make(files,*opts,block=block)
        r,b=trial(exe,raw)
        paths=verify(r,b,files)
        assert paths["file"] is paths["alias"]
        print("ER01 native",opts,block,len(b),"objects",len(paths),"paths",sum(map(len,b)),"bytes")


def attach(root,raw,body,missing=False,gap=None):
    primary=root/"primary"
    primary.write_bytes(raw)
    primary.chmod(0o400)
    peer=dict(id="external")
    if missing:
        peer["missing_bytes"]=len(body)
    else:
        extra=root/"extra"
        extra.write_bytes(body)
        extra.chmod(0o400)
        peer["path"]=str(extra)
        if gap is not None:
            peer["gaps"]=[dict(offset=gap,length=1)]
    return dict(members=[dict(id="img",path=str(primary)),peer],views=[],target="img",
                attachments=[dict(id="aux",view="external",role="erofs-1")])


def external(exe):
    files={k:v for k,v in tree().items() if not k.startswith("many/")}
    raw,aux=make(files,"--chunksize=4096",external=True)
    auth=["--member-sha256","aux="+digest(aux)]
    def run(data=raw,body=aux,*flags,missing=False,gap=None):
        with TemporaryDirectory() as d:
            root=Path(d)
            return storage_job(exe,root,attach(root,data,body,missing,gap),[*ARGS,*flags])
    r,b=run(raw,aux,*auth)
    paths=verify(r,b,files)
    assert r["verified_members"]==[dict(id="aux",bytes=len(aux),sha256=digest(aux))]
    assert paths["file"] is paths["alias"]
    first=paths["file"]["file"]["runs"]
    assert any(x["state"]=="known_zero" for x in first)
    assert not trial(exe,raw)[1]
    assert not run(raw,aux[:-1])[1]
    r,b=run(raw,aux,"--allow-partial",missing=True)
    assert bytes(16384) in b
    assert index(r)["file"]["readable"]==4096 and index(r)["file"]["grade"]=="partial"
    assert index(r)["zero"]["readable"]==16384
    r,b=run(raw,aux,"--allow-partial",gap=8195)
    item=index(r)["file"]
    assert item["readable"]==len(files["file"])-2
    for rec,data in zip(r["receipts"],b,strict=True):
        if rec["candidate_id"]==item["id"]:
            pos=rec["logical"]["offset"]
            assert data==files["file"][pos:pos+len(data)]
    # Replace only the auxiliary input and require its original digest.
    wrong=bytearray(aux)
    wrong[0]^=255
    r,b=run(raw,wrong)
    assert files["file"] not in b and index(r)["file"]["grade"]=="mapped"
    assert any(x["check"]=="EROFS auxiliary device" for x in index(r)["file"]["file"]["evidence"])
    with TemporaryDirectory() as t:
        root=Path(t)
        spec=attach(root,raw,wrong)
        path=root/"graph.json"
        path.write_text(json.dumps(spec))
        work,out=root/"work",root/"out"
        work.mkdir()
        out.mkdir()
        args=["plan","--storage",path,"--work",work,"--output",out,*ARGS,*auth]
        p=cli(exe,*args)
        path.write_text(json.dumps(p))
        cli(exe,"run","--plan",path,"--approve",p["id"],fail=True)
        assert not list(out.iterdir())
        for role in ("erofs-0","erofs-01","erofs-2","other"):
            spec["attachments"][0]["role"]=role
            path.write_text(json.dumps(spec))
            cli(exe,*args,fail=True)
    # Corrupt only the selected file's slot ID, then repair the SB CRC.
    bad=bytearray(raw)
    nid=int(paths["file"]["file"]["key"]["object"])
    pos=u32(raw,1064)*4096+nid*32+32
    assert u16(raw,pos+2)==1
    put16(bad,pos+2,2)
    r,b=run(checksum(bad))
    assert set(index(r))==set(files)-{"file","alias"}
    print("ER01 external",len(raw),len(aux),"bytes, bound SHA-256, 6 objects, 7 names, missing, slot faults and one repeated byte isolated")


if __name__=="__main__":
    if os.geteuid()==0 or not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("use designated unprivileged lab")
    exe=Path(sys.argv[1]).resolve()
    basic(exe)
    invalid(exe)
    if os.getenv("DRE_FLASH")=="1":
        external(exe)
        native(exe)

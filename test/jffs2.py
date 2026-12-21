"""Independent JFFS2 images, main area only. No MTD or host mounts."""
import os
from pathlib import Path
from random import Random
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import zlib

from acceptance import digest
from selectfiles import Job
from storage import striped, storage_job


def crc(x):
    return zlib.crc32(x,0xffffffff)^0xffffffff


class Nodes:
    def __init__(self,order):
        self.order=order
        self.data=bytearray()
        self.pos={}

    def pack(self,s,*args):
        return struct.pack(self.order+s,*args)

    def start(self,key,kind,length):
        self.pos[key]=len(self.data)
        h=self.pack("HHI",0x1985,kind,length)
        return h+self.pack("I",crc(h))

    def emit(self,x):
        self.data+=x+b"\xff"*((-len(x))%4)

    def entry(self,key,parent,name,num,rev,kind=8):
        name=name if isinstance(name,bytes) else name.encode()
        b=self.start(key,0xe001,40+len(name))+self.pack("4IBBH",parent,rev,num,0,len(name),kind,0)
        self.emit(b+self.pack("II",crc(b),crc(name))+name)

    def ino(self,key,num,rev,size,start,body,codec=0,mode=0o100644,stored=None):
        if stored is None:
            stored={0:body,1:b"",6:zlib.compress(body)}.get(codec,body)
        b=(self.start(key,0xe002,68+len(stored))+
           self.pack("3IHH7IBBH",num,rev,mode,0,0,size,0,0,0,start,len(stored),len(body),codec,0,0))
        self.emit(b+self.pack("II",crc(stored),crc(b))+stored)

    def image(self):
        return bytes(self.data).ljust(65536,b"\xff")


def mini(order="<"):
    n=Nodes(order)
    n.emit(n.start("marker",0x2003,12))
    n.entry("dir",1,"folder",2,0,4)
    n.ino("directory",2,1,0,0,b"",mode=0o40755)
    n.entry("main",2,"written.bin",3,2)
    n.entry("alias",1,"second.bin",3,1)
    n.entry("gone",2,"gone.bin",4,3)
    n.entry("unlink",2,"gone.bin",0,4,0)
    n.ino("deleted",4,1,23,0,b"first deletion contents")
    original=Random(98).randbytes(5000)+b'Z'*3192
    n.ino("patch",3,2,8192,500,b"patched!")
    n.ino("base",3,1,8192,0,original,6)
    n.ino("cut",3,3,6987,0,b"")
    n.ino("grow",3,4,7000,6987,bytes(13),1)
    final=original[:500]+b"patched!"+original[508:6987]+bytes(13)
    expected={"folder/written.bin":final,"second.bin":final}
    n.entry("rtime",2,"repeat",5,5)
    n.ino("compressed",5,1,410,0,b"W"*410,2,stored=b"W\xffW\x99")
    expected["folder/repeat"]=b"W"*410
    n.entry("old",2,"other.bin",3,6)
    n.entry("removeAlias",2,"other.bin",0,7,0)
    for i in range(14):
        name=f"item{i:02d}"
        n.entry(name,2,name,10+i,8+i)
        body=Random(i+40).randbytes(i*2)
        n.ino("i"+name,10+i,1,len(body),0,body)
        expected["folder/"+name]=body
    return n.image(),expected,n


def trial(exe,img,*args):
    with TemporaryDirectory() as tmp:
        return Job(exe,Path(tmp),"jffs2",bytes(img)).run(*args)


def published(r,b):
    byid={x["id"]:x for x in r.get("candidates") or []}
    out={}
    for p,data in zip(r.get("receipts") or [],b,strict=True):
        x=byid[p["candidate_id"]]
        assert p["verified"] and p["sha256"]==digest(data)
        if x["file"]["status"]=="deleted":
            continue
        assert x["grade"]=="mapped"
        for l in x["file"]["links"]:
            assert l["visibility"]=="visible" and l["proven"] and l["path"] not in out
            out[l["path"]]=data
    return out


def object_at(r,num):
    return next(v for v in r["candidates"] if v["file"]["key"]["object"]==str(num))


def basic(exe):
    for order in ("<",">"):
        img,expected,n=mini(order)
        r,b=trial(exe,img,"--include-live")
        assert published(r,b)==expected and len(b)==17 and r["summary"]["status"]=="completed"
        item=object_at(r,3)["file"]
        assert [p["offset"] for p in item["runs"]]==[0,500,508,6987]
        assert item["runs"][2]["unit"]["skip"]==508
        assert len(item["links"])==2 and item["status"]=="live"
        r,b=trial(exe,img)
        assert b==[b"first deletion contents"]
        x=object_at(r,4)["file"]
        assert x["status"]=="deleted" and not x["links"][0]["proven"]
        assert not trial(exe,img,"--directory","folder")[1]
        r,b=trial(exe,img,"--directory","folder","--include-live")
        assert len(b)==16 and b"first deletion contents" not in b
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            j=Job(exe,root,"jffs2",img)
            r,b=j.run("--include-live","--list-only","--save-index")
            assert not b
            r,b=j.run("--include-live","--from-index",r["summary"]["index_id"],"--object","3")
            assert b==[expected["second.bin"]]
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            spec=striped(root,img,512,2)
            r,b=storage_job(exe,root,spec,["--driver","jffs2","--include-live"])
            assert published(r,b)==expected
        print("JFFS2 independent",order,"17 objects, 18 names, terminal deletion, index, stripe, hard links",r["summary"]["written"],"bytes")


def faults(exe):
    img,expected,n=mini()
    original=expected["second.bin"]
    args=["--include-live","--allow-partial"]
    for tag,delta,readable,spans in [
            ("patch",72,6992,[(0,500),(508,6479),(6987,13)]),
            ("base",80,21,[(500,8),(6987,13)])]:
        where=n.pos[tag]+delta
        flipped=bytearray(img)
        flipped[where]^=8
        for image,more in [(flipped,[]),(img,["--gap",f"{where}:1"])]:
            r,b=trial(exe,image,*args,*more)
            x=object_at(r,3)
            assert x["grade"]=="partial" and x["readable"]==readable
            slices=[]
            for rec,body in zip(r["receipts"],b,strict=True):
                if rec["candidate_id"]!=x["id"]:
                    continue
                off=rec["logical"]["offset"]
                assert body==original[off:off+len(body)]
                slices.append((off,len(body)))
            assert slices==spans
    print("JFFS2 payload CRC and missing bytes preserve offsets 6992/7000 or 21/7000, no older replacement")
    for tag,delta in [
            ("marker",8),("dir",4),("main",28),("gone",40),("unlink",36),
            ("unlink",20),("cut",28),("cut",64),("patch",56),("directory",16),
            ("iitem00",1),("iitem12",13)]:
        where=n.pos[tag]+delta
        flipped=bytearray(img)
        flipped[where]^=1
        for image,more in [(flipped,[]),(img,["--gap",f"{where}:1"])]:
            r,b=trial(exe,image,*args,*more)
            assert not b,(tag,delta,more,r["summary"])
    for case in ("duplicate","type","loss","truncate","codec","unknown","zero","obsolete","stream","same-rank","unsafe"):
        _,_,m=mini()
        if case=="duplicate":
            m.ino("new",3,2,10,0,b"other")
        elif case=="type":
            m.ino("new",3,5,0,0,b"",mode=0o40755)
        elif case=="loss":
            m.ino("new",3,6,7000,500,b"changed!")
        elif case=="truncate":
            m.ino("new",3,5,11,0,b"")
            m.ino("later",3,6,7000,6990,b"abcdefghij")
        elif case=="codec":
            m.ino("new",3,5,7000,400,b"corrupt",0xfe)
        elif case=="unknown":
            m.emit(m.start("new",0xe020,12))
        elif case=="zero":
            m.ino("new",3,5,7000,400,b"corrupt",1,stored=b"9")
        elif case=="obsolete":
            m.ino("new",3,5,10,0,b"shouldskip")
            m.data[m.pos["new"]+3]&=0xdf
        elif case=="stream":
            m.ino("new",3,5,7000,400,b"corrupt",6,stored=b"bad")
        elif case=="same-rank":
            m.entry("new",2,"name",3,2)
        elif case=="unsafe":
            m.entry("new",2,"..",3,49)
        r,b=trial(exe,m.image(),*args)
        if case in ("unknown","unsafe"):
            assert not b
        elif case in ("type","duplicate"):
            assert all(v["file"]["key"]["object"]!="3" for v in r["candidates"])
        elif case=="obsolete":
            assert published(r,b)==expected
        elif case=="same-rank":
            assert published(r,b)=={"second.bin":original} and b"first deletion contents" not in b
        else:
            assert object_at(r,3)["readable"]==dict(loss=8,truncate=21).get(case,6993),case
    print("JFFS2 24 metadata faults, 11 conflicts, non-contiguous history, unsupported and invalid streams")


def lzo_nodes(order):
    def repeat(value,size):
        q,r=divmod(size-35,255)
        return b"\x12"+value+b"\x20"+bytes(q)+bytes([r+1])+b"\0\0\x11\0\0"
    n=Nodes(order)
    n.emit(n.start("marker",0x2003,12))
    n.entry("entry",1,"updated",2,1)
    n.entry("other",1,"former",3,2)
    n.entry("removed",1,"former",0,3,0)
    n.ino("old",3,1,1024,0,b"Y"*1024,7,stored=repeat(b"Y",1024))
    # Deliberately store the later revision first, then truncate and
    # expand. The previous version cannot patch a damaged replacement.
    n.ino("new",2,2,8192,500,b"P"*512,7,stored=repeat(b"P",512))
    n.ino("base",2,1,8192,0,b"B"*8192,7,stored=repeat(b"B",8192))
    n.ino("cut",2,3,6987,0,b"")
    n.ino("grow",2,4,7000,6987,bytes(13),1)
    return n,b"B"*500+b"P"*512+b"B"*5975+bytes(13)


def lzo(exe):
    for order in ("<",">"):
        n,expected=lzo_nodes(order)
        img=n.image()
        args=("--include-live","--allow-partial")
        r,b=trial(exe,img,"--include-live")
        assert published(r,b)=={"updated":expected} and sorted(b)==sorted([expected,b"Y"*1024])
        assert trial(exe,img)[1]==[b"Y"*1024]
        obj=object_at(r,2)
        assert [p["offset"] for p in obj["content"]]==[0,500,1012,6987]
        left,new,right=[p["decoding"] for p in obj["content"][:3]]
        assert left["inputs"]==right["inputs"]!=new["inputs"]
        assert left["output_sha256"]==right["output_sha256"]==digest(b"B"*8192)
        assert right["output_offset"]==1012 and new["actual_size"]==512
        for tag,slices in (("new",[(0,500),(1012,5975),(6987,13)]),
                           ("base",[(500,512),(6987,13)])):
            at=n.pos[tag]
            size,=struct.unpack_from(order+"I",img,at+48)
            last=at+68+size-1
            for how in ("gap","checksum","framing","short","short-payload"):
                data=bytearray(img)
                more=[]
                if how=="gap":
                    more=["--gap",f"{last}:1"]
                elif how=="short":
                    struct.pack_into(order+"I",data,at+52,511 if tag=="new" else 8191)
                    struct.pack_into(order+"I",data,at+64,crc(data[at:at+60]))
                elif how=="short-payload":
                    # Keep the revision's range intact. Shorten the actual
                    # LZO1X match by one output byte and update stored CRC.
                    assert data[last-5]>1 and data[last-4:last-2]==bytes(2)
                    data[last-5]-=1
                    struct.pack_into(order+"I",data,at+60,crc(data[at+68:last+1]))
                else:
                    data[last]^=1
                    if how=="framing":
                        struct.pack_into(order+"I",data,at+60,crc(data[at+68:last+1]))
                report,out=trial(exe,data,*args,*more)
                x=object_at(report,2)
                # A changed dsize with a valid inode CRC describes a
                # distinct 511-byte write, leaving byte 1011 in the base.
                narrow=how=="short" and tag=="new"
                spans=[(0,500),(1011,5976),(6987,13)] if narrow else slices
                want=expected[:1011]+b"B"+expected[1012:] if narrow else expected
                assert x["grade"]=="partial" and x["readable"]==sum(z for _,z in spans),(tag,how,x["readable"])
                delivered=[(rec["logical"]["offset"],body) for rec,body in zip(report["receipts"],out,strict=True)
                           if rec["candidate_id"]==x["id"]]
                assert delivered==[(a,want[a:a+z]) for a,z in spans],(tag,how)
                assert b"Y"*1024 in out
        # Full decoding budgets apply even when only two outer slices
        # of an older node are referenced.
        for limit,ok in [(2*8192+512-1,False),(2*8192+512,True)]:
            rr,bb=trial(exe,img,"--include-live","--object","2","--max-expanded",str(limit))
            assert bb==([expected] if ok else [])
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            spec=striped(root,img,512,2)
            rr,bb=storage_job(exe,root,spec,["--driver","jffs2","--include-live"])
            assert sorted(bb)==sorted([expected,b"Y"*1024])
        print("JF LZO",order,"deleted 1024, live 7000, newer node lost 6488 remain, base lost 525, 10 errors and budget passed",flush=True)


def make(exe,order,codec,markers):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        source=root/"source"
        source.mkdir()
        expected={
            "sub/empty":b"",
            "sub/intro":b"Z"*7000,
            "sub/记录.bin":("测试样本"*4096).encode(),
            "sub/data/blob":Random(31).randbytes(165321),
            "sub/data/second":bytes(range(225))*321,
            **{f"sub/item-{j}":Random(500+j).randbytes(19+j) for j in range(49)}}
        for key,value in expected.items():
            dest=source/key
            dest.parent.mkdir(parents=True,exist_ok=True)
            dest.write_bytes(value)
        os.link(source/"sub/intro",source/"intro-copy")
        (source/"sub/symlink").symlink_to("../intro-copy")
        total=sum(map(len,expected.values()))
        expected["intro-copy"]=expected["sub/intro"]
        image=root/"image"
        args=["mkfs.jffs2",order,"-f","-s","4096","-e","65536","-t","-p","-r",source,"-o",image]
        if not markers:
            args.append("-n")
        args+=dict(zlib=["-x","rtime"],rtime=["-x","zlib"],lzo1x=["-X","lzo","-x","rtime","-x","zlib"],raw=["-m","none"],default=[])[codec]
        subprocess.run(args,check=True,timeout=30,capture_output=True)
        dump=subprocess.check_output(["jffs2dump",order,"-c",image],timeout=20,stderr=subprocess.STDOUT)
        assert b"Wrong" not in dump and b"CRC failed" not in dump and b"intro-copy" in dump
        data=image.read_bytes()
        r,b=trial(exe,data,"--include-live")
        assert published(r,b)==expected,(codec,r["summary"],r["filesystems"])
        assert len(b)==54 and sum(map(len,b))==total
        used={a["unit"]["codec"] for x in r["candidates"] for a in x["file"].get("runs",()) if a.get("unit")}
        assert (used==set() if codec=="raw" else codec=="default" or used=={codec}),used
        if codec=="lzo1x":
            if before:=os.getenv("DRE_BEFORE_LZO"):
                old,prev=trial(Path(before).resolve(),data,"--include-live")
                matched=published(old,prev)
                assert matched.items()<=expected.items() and len(prev)<54
                print("JF LZO before and after",order,markers,len(prev),len(b),sum(map(len,prev)),total,flush=True)
            if markers and os.getenv("DRE_RESTART_TEST"):
                from restart import verify_indexed_files
                unique={k:v for k,v in expected.items() if k!="intro-copy"}
                image.chmod(0o400)
                verify_indexed_files(exe,image,"jffs2",unique,"sub/记录.bin")
                assert image.read_bytes()==data
        print("JFFS2 mkfs",order,codec,markers,len(data),len(b),len(expected),total,"bytes",sorted(used))


if __name__=="__main__":
    if os.geteuid()==0 or not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("use designated lab with assertions")
    binary=Path(sys.argv[1]).resolve()
    basic(binary)
    faults(binary)
    lzo(binary)
    if os.getenv("DRE_FLASH")=="1":
        for order in ("-l","-b"):
            for markers in (True,False):
                make(binary,order,"lzo1x",markers)
            for codec in ("raw","zlib","rtime","default"):
                make(binary,order,codec,codec in ("default","zlib"))

"""Build sealed fast-commit transitions on detached, empty Linux volumes."""
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

from active import pin
from extentdigest import flags
from extmeta import crc, fix_super, inode, put16, put32, seed, u16, u32
from formerlog import log_blocks
from journalring import be, put
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import require_lab

METHOD=("--method","fast-commit")
MAGIC=0xc03b3998
INLINE=bytes((n*59+23)%255+1 for n in range(37))
MORE=bytes((n*97+7)%255+1 for n in range(89))
REUSED=b"active, newer generation"
OLD_NAME=b"first.bin"
NAME=b"before.bin"
NEW_NAME=b"after.bin"


def mk(bs,files=None):
    require_lab()
    with tempfile.TemporaryDirectory() as tmp:
        image=Path(tmp,'fc.img')
        with image.open("xb") as f:
            f.truncate(32<<20)
        cmd=["mkfs.ext4","-q","-F","-I","256","-O","fast_commit,inline_data,^orphan_file","-b",str(bs),"-N","512","-E","nodiscard,lazy_itable_init=0,lazy_journal_init=0",image]
        if files:
            folder=Path(tmp,"files")
            folder.mkdir()
            for name,body in files.items():
                assert Path(name).name==name and name not in (".","..")
                with (folder/name).open("xb") as f:
                    for i in range(0,len(body),bs):
                        if any(body[i:i+bs]):
                            f.seek(i)
                            f.write(body[i:i+bs])
                    f.truncate(len(body))
            cmd[-1:-1]=["-d",str(folder)]
        subprocess.run(cmd,timeout=60,check=True)
        return bytearray(image.read_bytes())

def tag(kind,payload):
    return struct.pack("<HH",kind,len(payload))+payload


def named(kind,num,label,parent=2):
    return tag(kind,struct.pack("<II",parent,num)+label)


def seal(bs,events,tid,head=False,old=False):
    body=tag(9,struct.pack("<II",0,tid)) if head else b""
    body+=b"".join(events)
    sized=struct.pack("<HHI",8,bs-len(body)-4-int(old),tid)
    body+=sized
    body+=struct.pack("<I",crc(body,0))
    assert len(body)<=bs-int(old)
    return body.ljust(bs,b"\0")


def commit(x,seq,targets):
    # The ordinary transaction writes the base state. No FC record
    # is included here or applied to the home positions.
    bs=1024<<u32(x,1048)
    base=crc(x[1128:1144])
    desc=bytearray(bs)
    struct.pack_into(">III",desc,0,MAGIC,1,seq)
    payload=[]
    for i,target in enumerate(targets):
        data=x[target*bs:(target+1)*bs]
        assert len(data)==bs and be(data,0)!=MAGIC
        evidence=crc(data,crc(desc[8:12],base))
        struct.pack_into(">IIII",desc,12+16*i,target,10 if i==len(targets)-1 else 2,0,evidence)
        payload.append(data)
    put(desc,bs-4,crc(desc,base))
    last=bytearray(bs)
    struct.pack_into(">III",last,0,MAGIC,2,seq)
    put(last,16,crc(last,base))
    return [desc,*payload,last]


def extent(block,count=2):
    return struct.pack("<IHHI",0,count,0,block)


def node(x,n,g,body,*,where=None,legacy=False,links=1):
    raw=bytearray(256)
    put16(raw,0,0x81a4)
    put32(raw,4,len(body))
    put16(raw,26,links)
    put32(raw,32,0x10000000 if where is None else 0x80000)
    put32(raw,100,g)
    put16(raw,128,32)
    put32(raw,144,1575990000+n)
    if where is not None:
        raw[40:64]=struct.pack("<HHHHI",0xf30a,1,4,0,0)+extent(where)
        put32(raw,28,4*(1024<<u32(x,1048))//1024)
    else:
        raw[40:40+min(60,len(body))]=body[:60]
        put32(raw,160,0xea020000)
        extra=body[60:]
        at=(256-len(extra))&~3
        assert at>=188
        raw[164:184]=struct.pack("<BBHIII4s",4,7,at-164 if extra else 0,0,len(extra),0,b"data")
        raw[at:at+len(extra)]=extra
    check=crc(raw,crc(struct.pack("<II",n,g),seed(x)))
    put16(raw,124,check&65535)
    put16(raw,130,check>>16)
    size=160 if legacy or where is not None else 256
    return tag(6,struct.pack("<I",n)+raw[:size])


class Source:
    def __init__(self,bs):
        self.bs=bs
        x=mk(bs)
        self.slots=log_blocks(x)
        put32(x,1120,u32(x,1120)|4)
        fix_super(x)
        self.tid=0 if bs==1024 else 8
        s=self.slots[0]
        hdr=bytearray(x[s:s+bs])
        put(hdr,40,0x33)
        hdr[80]=4
        self.fc=be(hdr,16)-be(hdr,84)+1
        pin(hdr,1,(self.tid-1)&0xffffffff)
        self.bitmap=u32(x,(u32(x,1044)+1)*bs)
        bits=x[self.bitmap*bs:(self.bitmap+1)*bs]
        self.data=next(i*8+u32(x,1044) for i,b in enumerate(bits) if not b)
        self.payload=bytes((n*5+31)%251+1 for n in range(bs+39))
        x[self.data*bs:self.data*bs+len(self.payload)]=self.payload
        meta=inode(x,2)//bs
        self.ordinary=[hdr,*commit(x,(self.tid-1)&0xffffffff,[self.bitmap,meta])]
        self.base=x
        self.target=flags(14,142,self.payload)
        self.original=[INLINE,self.payload,MORE]

    def image(self,problem="ok",old=False):
        x=self.base.copy()
        bs=self.bs
        tid=self.tid
        first=node(x,13,131,INLINE,legacy=old)
        other=node(x,15,153,MORE)
        later=node(x,13,131 if problem=="same" else 134,REUSED)
        block=self.data
        if problem=="active":block=u32(x,inode(x,2)+60)
        if problem=="log":block=self.slots[self.fc]//bs
        if problem=="bitmap":block=self.bitmap
        if problem=="end":block=len(x)//bs-1
        item=node(x,14,142,self.payload,where=block)
        location=block+int(problem=="range")
        add=tag(1,struct.pack("<I",14)+extent(location))
        if problem=="bad-inode":
            first=first[:-1]+bytes([first[-1]^1])
        if problem=="overwritten":
            x[self.data*bs]^=0x80
        operations=[
            [first,named(3,13,OLD_NAME),first],
            [item,add,named(3,14,b"file.ext"),item],
            [other,named(3,15,b"more"),other],
            [named(5,13,OLD_NAME)],
            [named(5,15,b"more")],
            [named(5,14,b"file.ext")],
            [later,named(3,13,NAME),later],
            [named(4,13,NEW_NAME),named(5,13,NAME),later],
        ]
        if problem=="unmatched":operations[3]=[named(5,13,b"missing")]
        if problem=="parent":operations[3]=[named(5,13,OLD_NAME,12)]
        if problem=="escape":operations[0][1]=named(3,13,b"../trap")
        if problem=="overwrite-name":operations[2][1]=named(3,15,OLD_NAME)
        if problem=="no-image":operations[0]=[named(3,13,OLD_NAME)]
        if problem=="missed":operations[1].remove(add)
        if problem=="duplicate":operations[1].insert(1,add)
        if problem=="count":operations[-1].pop(1)
        if problem=="two-links":operations[3]=[named(4,13,NAME),named(5,13,OLD_NAME)];operations=operations[:6]
        if problem=="used-later":
            obj=node(x,16,164,self.payload,where=self.data)
            operations.append([obj,tag(1,struct.pack("<I",16)+extent(self.data)),named(3,16,b"live"),obj])
        if problem=="old":tid=(tid-1)&0xffffffff
        groups=[seal(bs,t,tid,i==0,old)for i,t in enumerate(operations)]
        for i,data in enumerate(self.ordinary):
            pos=self.slots[i]
            x[pos:pos+bs]=data
        for i,data in enumerate(groups):
            pos=self.slots[self.fc+i]
            x[pos:pos+bs]=data
        if problem=="bad-head":x[self.slots[self.fc]+8]^=1
        if problem=="bad-first":x[self.slots[self.fc]+36]^=1
        if problem=="bad-last":x[self.slots[self.fc+5]+9]^=1
        if problem=="ordinary":x[self.slots[2]+57]^=1
        if problem=="missing":
            off=self.slots[self.fc+5]
            x[off:off+bs]=bytes(bs)
        if problem=="ordinary-only":
            off=self.slots[0]
            b=x[off:off+bs]
            put(b,40,0x13)
            pin(b,1,(self.tid-1)&0xffffffff)
            x[off:off+bs]=b
        return bytes(x)


def check(src,r,bodies,img):
    assert sorted(bodies)==sorted(src.original), (list(map(len,bodies)),r["filesystems"])
    assert REUSED not in bodies
    assert r["filesystems"][0]["status"]=="completed"
    candidates={c["id"]:c for c in r["candidates"]}
    for rec,val in zip(r["receipts"],bodies,strict=True):
        c=candidates[rec["candidate_id"]]
        row=c["file"]
        assert c["version"].startswith("replay-fc-")
        assert any(e["check"]=="ext4 fast commit" and e["result"]=="sealed" for e in c["evidence"])
        item,=row["links"]
        assert not item["proven"]
        name,gen={INLINE:("first.bin",131),MORE:("more",153),src.payload:("file.ext",142)}[val]
        assert item["path"]==name and int(row["key"]["generation"])==gen
        assert len(row["runs"])==(2 if val==MORE else 1)
        if val==src.payload:
            assert any(e["check"]=="extent content" and e["result"]=="unverified" for e in c["evidence"])
        for piece in row["runs"]:
            at=piece["physical"]
            off=piece["offset"]
            size=piece["length"]
            assert img[at:at+size]==val[off:off+size]
            assert (at//src.bs*src.bs in src.slots[src.fc:])==(val!=src.payload)


def resume(exe,src,img):
    worker=Path(os.environ["DRE_RESTART_TEST"])
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        spec=striped(root,b"!"*513+img+b"?"*((4<<20)-513),1<<20,4)
        ref=None
        for stage in ("direct","probe","filesystem-batch","validated","reserved","writing","intent","published"):
            job=Restart(exe,worker,root/stage,spec,("--driver","ext4"))
            p=job.plan(*METHOD,"--read",f"513:{len(img)}")
            if stage=="direct":
                job.call("run",p)
            else:
                job.stop(p,stage)
                job.call("resume",p)
            r=job.report(p)
            check(src,r,job.files(p,r),img)
            if ref is None:
                ref=r
            compare(r,ref)
            job.call("resume",p)
            compare(job.report(p),ref)
    print("ET05b.4 four sources offset 513, seven exits and repeated resume",flush=True)


def main(exe):
    for bs in (1024,2048,4096):
        src=Source(bs)
        for old in (False,True):
            img=src.image(old=old)
            with tempfile.TemporaryDirectory() as tmp:
                job=Job(exe,Path(tmp),"ext4",img)
                r,b=job.run(*METHOD)
                check(src,r,b,img)
                r,b=job.run(*METHOD,*src.target)
                assert b==[src.payload] and r["candidates"][0]["file"]["require_digest"]
                r,b=job.run(*METHOD,"--list-only")
                assert len(r["candidates"])==3 and not b
                _,b=job.run(*METHOD,"--directory","first.bin")
                assert not b
                for other in ("journal","replay"):
                    r,b=job.run("--method",other)
                    assert not b
        print("ET05b.4 two layouts",bs,"three objects each",sum(map(len,src.original)),"bytes, target and raw addresses",flush=True)
    controls=("active","bitmap","log","range","missed","duplicate","used-later","end",
              "bad-first","bad-head","bad-last","old","ordinary","ordinary-only",
              "missing","bad-inode","same","parent","escape","overwrite-name","no-image",
              "count","two-links","unmatched","overwritten")
    for case in controls:
        with tempfile.TemporaryDirectory() as tmp:
            img=src.image(case)
            j=Job(exe,Path(tmp),"ext4",img)
            r,b=j.run(*METHOD)
            want=[]
            if case in ("bad-last","missing","range","active","bitmap","log","missed","duplicate","used-later"):
                want=[INLINE,MORE]
            if case=="two-links":
                want=[MORE,src.payload]
            if case=="overwritten":
                modified=bytes([src.payload[0]^0x80])+src.payload[1:]
                want=[INLINE,MORE,modified]
                assert src.payload not in b
            assert sorted(b)==sorted(want),(case,list(map(len,b)),r["filesystems"])
            if case=="bad-last":
                assert r["filesystems"][0]["status"]=="partial"
            if case not in ("count","two-links"):
                r,b=j.run(*METHOD,*src.target)
                assert not b,(case,"target")
    with tempfile.TemporaryDirectory() as tmp:
        j=Job(exe,Path(tmp),"ext4",src.image())
        for flags_ in (flags(14,141,src.payload),flags(14,142,b"x"*len(src.payload)),flags(13,131,INLINE)):
            _,b=j.run(*METHOD,*flags_)
            assert not b
    print("ET05b.4",len(controls),"controls, later reuse, two links, overwrite and three other rejected targets",flush=True)
    resume(exe,src,src.image())


if __name__=="__main__":
    main(Path(sys.argv[1]).resolve())

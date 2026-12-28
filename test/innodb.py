"""CRC32-mode file-per-table tablespace envelopes and upstream comparisons."""
import os
from pathlib import Path
import struct
import sys

from acceptance import digest
from binary import trial
from formatcases import no_export,score
from recordcases import incomplete,restart


def entry(v):
    for _ in range(8):v=(v>>1)^(0x82f63b78 if v&1 else 0)
    return v


TABLE=tuple(entry(v) for v in range(256))


def crc(b):
    result=0xffffffff
    for ch in b:result=(result>>8)^TABLE[(result^ch)&255]
    return result^0xffffffff


def protect(b):
    v=crc(b[4:26])^crc(b[38:-8])
    b[-8:-4]=b[0:4]=struct.pack(">I",v)
    b[-4:]=b[20:24]


def build(width=16384,ident=327,*,sdi=True,reserved=2,tail=False):
    # Synthetic page envelopes, not complete B-tree contents.
    code=width.bit_length()-10 if width!=16384 else 0
    flags=(int(sdi)<<14)|(code<<6)|33
    types=[8,5,3]+([17853] if sdi else [])+[17855,24,23]
    total=len(types)+reserved
    extent=max(64,(1<<20)//width)
    pages=[]
    for i,kind in enumerate(types):
        p=bytearray(width)
        struct.pack_into(">IIIQH",p,4,i,0xffffffff,0xffffffff,92750+i,kind)
        struct.pack_into(">I",p,34,ident)
        if i==0:
            struct.pack_into(">5I",p,38,ident,0,total,extent,flags)
            struct.pack_into(">I",p,170,2)
            p[174:174+extent//4]=b"\xff"*(extent//4)
            for slot in range(len(types)-int(tail)):
                p[174+slot//4]&=~(1<<(2*(slot%4)))
        protect(p)
        pages.append(bytes(p))
    return b"".join(pages)+bytes(width*reserved)


def samples():
    return {f"{size}-{typ}":build(size,sdi=typ=="sdi",tail=typ!="sdi")
            for size in (4096,8192,16384,32768,65536) for typ in ("sdi","basic")}


def rewrite(raw,i,offset,fmt,v,width=4096,renew=True):
    a=i*width
    p=bytearray(raw[a:a+width])
    struct.pack_into(">"+fmt,p,offset,v)
    if renew:protect(p)
    return raw[:a]+bytes(p)+raw[a+width:]


def checks(exe):
    width=4096
    b=build(width)
    flags=int.from_bytes(b[54:58],"big")
    bad=[rewrite(b,0,i,fmt,v) for i,fmt,v in (
        (4,"I",1),(24,"H",9),(34,"I",8),(38,"I",8),(46,"I",2),(50,"I",65),
        (50,"I",512),(54,"I",flags|2),(54,"I",flags|2048),(54,"I",flags|4096),
        (54,"I",flags|8192),(54,"I",flags|65536),(54,"I",64),(54,"I",32),
        (170,"I",0),(170,"I",6),(174,"B",255))]
    bad.extend(rewrite(b,i,24,"H",8) for i in (1,2))
    bad.extend(rewrite(b,i,off,"B",b[width*i+off]^1,renew=False)
               for i,off in ((0,0),(0,88),(0,4095),(1,34),(1,511),(2,4090)))
    bad.append(rewrite(b,4,24,"H",17853))
    for x in bad:no_export(exe,"innodb",x)
    for i in (0,25,37,122,4096,8193):
        no_export(exe,"innodb",b,"--gap",f"{i}:1")
    no_export(exe,"innodb",b,"--match-sha256",digest(b[:-1]))
    no_export(exe,"innodb",b,"--directory","x")
    no_export(exe,"innodb",b,"--read",f"11:{len(b)-11}")
    no_export(exe,"innodb",b,"--max-record",8191)
    for i,off,fmt,v in ((3,24,"H",8),(4,4,"I",5),(4,34,"I",222),
                        (5,24,"H",14),(6,24,"H",65535)):
        incomplete(exe,"innodb",rewrite(b,i,off,fmt,v),b[:i*width])
    for i in (3,4,6):
        zero=b[:i*width]+bytes(width)+b[(i+1)*width:]
        incomplete(exe,"innodb",zero,b[:i*width])
    for i in (3,7,8):
        incomplete(exe,"innodb",b,b[:i*width],"--gap",f"{i*width+101}:1")
    incomplete(exe,"innodb",b,b[:-width],"--max-record",len(b)-1)
    incomplete(exe,"innodb",b[:-7],b[:-width])
    damaged=b[:-2]+b"\x01\x00"
    incomplete(exe,"innodb",damaged,b[:-width])
    # The page 0 CRC protects the declared count. Do not claim anything
    # after it, even when the following bytes are zero.
    at=(4<<20)-25
    _,c,r=trial(exe,bytes(at)+b+bytes(380),["innodb"],"--max-record",len(b))
    assert len(r)==len(c)==1 and c[0]["region"]==dict(offset=at,length=len(b)) and r[0]["sha256"]==digest(b)
    print("FC07f InnoDB",len(bad),"invalid spaces, 14 prefixes, 6 early gaps, filters and seam",flush=True)


def next_group(exe):
    w=4096
    # Descriptor at page 4096. Use actual zero bytes for every free page.
    initial=build(w)
    total=w+256
    b=bytearray(initial)+bytearray((total-len(initial)//w)*w)
    struct.pack_into(">II",b,46,total,total)
    for i in range(1,16):
        row=150+i*88
        struct.pack_into(">I",b,row+20,1)
        b[row+24:row+88]=bytes([255])*64
    p=b[:w]
    protect(p)
    b[:w]=p
    for i,kind in ((0,9),(1,5)):
        a=(w+i)*w
        p=bytearray(initial[i*w:(i+1)*w])
        struct.pack_into(">I",p,4,w+i)
        struct.pack_into(">H",p,24,kind)
        if i==0:p[174:174+64]=bytes([250])+bytes([255])*63
        protect(p)
        b[a:a+w]=p
    raw=bytes(b)
    _,c,r=trial(exe,raw,["innodb"])
    assert len(r)==len(c)==1 and r[0]["sha256"]==digest(raw)
    corrupt=rewrite(raw,w,174,"B",234)
    incomplete(exe,"innodb",corrupt,corrupt[:(w+2)*w])
    unowned=rewrite(raw,w,174,"B",251)
    incomplete(exe,"innodb",unowned,unowned[:w*w])
    print("FC07f InnoDB later descriptor group",total,"pages, changed allocation stops prefix",flush=True)


def logical(exe):
    from squashfs import make
    from streams import exercise,one
    b=build(16384)
    data=make({"table":b,"cut":b[:-1]},block=65536,alias=False)
    s,c,r=exercise(exe,data,"squashfs",formats=("innodb",))
    assert s["streams_checked"]==len(c)==len(r)==2
    assert {y["sha256"] for y in r}=={digest(b),digest(b[:-1])}
    for x in c:
        rec=one(x["stream_check"]["records"])
        full=x["file"]["size"]==len(b)
        assert rec["grade"]==("verified" if full else "partial")
        assert rec["region"]["length"]==len(b)-(0 if full else 16384)
    print("FC07f InnoDB two logical files with verified and partial grades",flush=True)


def upstream(exe):
    from dbwriter import originals
    total={}
    for n in (4096,8192,16384,32768,65536):
        cases=originals(pagesize=n)
        assert len(cases)==4
        for key,b in cases.items():
            assert len(b)%n==0 and int.from_bytes(b[46:50],"big")==len(b)//n
            total[str(n)+key]=b
    score(exe,"innodb",total,dict.fromkeys(total,"verified"))
    print("FC07f InnoDB 20 MySQL tablespaces, 5 page sizes, innochecksum and ibd2sdi",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    exe=Path(sys.argv[1]).resolve()
    if os.getenv("DRE_MYSQL_BASE"):
        upstream(exe)
    else:
        items=samples()
        score(exe,"innodb",items,dict.fromkeys(items,"verified"))
        checks(exe)
        logical(exe)
        if worker:=os.getenv("DRE_RESTART_TEST"):
            next_group(exe)
            restart(exe,Path(worker),"innodb",[build(4096,ident=i+1) for i in range(145)],at_checkpoint=64)

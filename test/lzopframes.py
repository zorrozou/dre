"""Independent lzop container layout and ordered block controls."""
import ctypes as c
import os
from pathlib import Path
from random import Random
import struct
import subprocess
import sys
import zlib

from acceptance import digest
from binary import trial
from formatcases import score, no_export, seam

MAGIC=bytes.fromhex("894c5a4f000d0a1a0a")


def word(n):
    return struct.pack(">I",n)


def header(flags,version=0x1040,delta=0,name=b"",extra=b"",method=1,level=5,needed=0x940):
    z=zlib.crc32 if flags&4096 else zlib.adler32
    h=struct.pack(">HH",version,0x20a0)
    h+=struct.pack(">HBB",needed,method,level) if version>=0x940 else bytes([method])
    h+=word(flags)
    if flags&2048:
        h+=word(delta)
    h+=word(0)+word(1)
    if version>=0x940:
        h+=word(0)
    h+=bytes([len(name)])+name
    b=MAGIC+h+word(z(h))
    if flags&64:
        more=word(len(extra))+extra
        b+=more+word(z(more))
    return b


def block(flags,plain,data=None):
    if data is None:
        data=plain
    b=word(len(plain))+word(len(data))
    if flags&1:
        b+=word(zlib.adler32(plain))
    if flags&256:
        b+=word(zlib.crc32(plain))
    if len(data)<len(plain):
        if flags&2:
            b+=word(zlib.adler32(data))
        if flags&512:
            b+=word(zlib.crc32(data))
    return b+data


def encode(plain):
    lib=c.CDLL("liblzo2.so.2")
    fn=lib.lzo1x_1_compress
    fn.argtypes=[c.c_void_p,c.c_size_t,c.c_void_p,c.POINTER(c.c_size_t),c.c_void_p]
    fn.restype=c.c_int
    out=c.create_string_buffer(len(plain)+len(plain)//16+128)
    n=c.c_size_t(len(out))
    work=c.create_string_buffer(1<<20)
    assert fn(plain,len(plain),out,c.byref(n),work)==0 and n.value<len(plain)
    decoded=c.create_string_buffer(len(plain))
    verify=lib.lzo1x_decompress_safe
    verify.argtypes=fn.argtypes
    verify.restype=c.c_int
    actual=c.c_size_t(len(plain))
    assert verify(out,n.value,decoded,c.byref(actual),None)==0
    assert actual.value==len(plain) and decoded.raw==plain
    return out.raw[:n.value]


def reference(args,body):
    p=subprocess.run(["lzop",*args],input=body,capture_output=True,timeout=20)
    assert p.returncode==0,(args,p.returncode,p.stderr[-160:])
    return p.stdout


def originals(exe):
    items={}
    external=os.getenv("DRE_LZOP")=="1"
    def add(name,raw,plain):
        if external:
            assert reference(["-dc"],raw)==plain,name
        items[name]=raw
    add("empty",header(1)+word(0),b"")
    for flags in (0,1,0x1100,0x1141,0x303):
        sample=bytes(range(157))
        title=b"archive-"+b"n"*247 if flags==1 else b""
        add("literal-"+str(flags),header(flags,name=title,extra=b"extra")+block(flags,sample)+word(0),sample)
    for version in (0x900,0x930,0x940):
        add("old-"+str(version),header(1,version=version,level=0)+block(1,b"data")+word(0),b"data")
    first=b"A"*677
    second=b"another"
    multi=header(1)+block(1,first)+block(1,second)+word(0)
    add("ordered",multi,first+second)
    manual=b"abcd"*133
    compressed=bytes.fromhex("15616263642000f00c00110000")
    frame=header(0x1303,method=3,level=9)+block(0x1303,manual,compressed)+word(0)
    add("both-checks",frame,manual)
    if external:
        for level in (1,3,9):
            # Level 9 keeps the checksum even with --no-checksum in 1.04.
            flags_list=[[],["--crc32"]]
            if level!=9:
                flags_list.append(["--no-checksum"])
            for flags in flags_list:
                plain=b"first-part"*26215+Random(87).randbytes(266721)
                # Freeze the four-byte timestamp for reproducible original hashes.
                raw=reference(["-c","-"+str(level),*flags],plain)
                assert raw[:9]==MAGIC and raw[33]==0
                h=raw[9:25]+word(1)+raw[29:34]
                z=zlib.crc32 if int.from_bytes(h[8:12],"big")&4096 else zlib.adler32
                raw=MAGIC+h+word(z(h))+raw[38:]
                add(f"level-{level}-{flags}",raw,plain)
        for delta in range(1,17):
            sample=Random(27+delta).randbytes(4097)+b"delta-test"*26931
            raw=reference(["-c","--filter="+str(delta)],sample)
            assert raw[37]==0 and raw[21:25]==word(delta)
            h=raw[9:29]+word(1)+raw[33:38]
            add("delta-"+str(delta),MAGIC+h+word(zlib.adler32(h))+raw[42:],sample)
        plain=b"big-independent"*157286
        data=encode(plain)
        raw=header(0x1343,extra=b"extra field")+block(0x1343,plain,data)+word(0)
        # The lab lzop executable cannot decode large blocks. This one was
        # independently checked through liblzo2 in encode().
        items["large"]=raw
        seam(exe,"lzop",raw,9,len(plain))
    changed=header(1)+block(1,second)+block(1,first)+word(0)
    _,c,r=trial(exe,changed,["lzop"])
    assert c[0]["grade"]=="structured" and digest(changed)==r[0]["sha256"]
    no_export(exe,"lzop",changed,"--match-sha256",digest(multi))
    seam(exe,"lzop",frame,9,len(manual))
    return items


def faults(exe,items):
    # Both kinds of checksum on both decoded and compressed data.
    p=items["both-checks"]
    for offset in (10,13,25,34,38,42,46,50,54,58,62,66):
        q=bytearray(p)
        q[offset]^=1
        no_export(exe,"lzop",q)
    p=items["literal-4417"]
    for offset in (42,47,55,66):
        q=bytearray(p)
        q[offset]^=1
        no_export(exe,"lzop",q,grade="invalid")
    for opts in [dict(flags=1,method=4),dict(flags=1,level=10),dict(flags=1,needed=0x1050),
                 dict(flags=2049,delta=17),dict(flags=1025),dict(flags=16385)]:
        no_export(exe,"lzop",header(**opts)+word(0),grade="unverified")
    for raw in [header(2)+word(0),header(512)+word(0),header(1,version=0x800)+word(0),
                header(0)+word(5)+word(0),header(0)+word(7)+word(8)+bytes(8),
                header(0)+word(1048576)+word(5)+b"\x12x\x11\0\0"+word(0)]:
        no_export(exe,"lzop",raw,grade="invalid")
    for raw in [header(0)+word(67108865),header(64)[:38]+word(1048577)]:
        no_export(exe,"lzop",raw,grade="unverified")
    print("FC04g lzop altered checks, block reordering, wrong level, unsupported filter, size and split flags passed",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Use the designated lab")
    exe=Path(sys.argv[1]).resolve()
    items=originals(exe)
    score(exe,"lzop",items,{k:"structured" for k in items},Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)
    faults(exe,items)

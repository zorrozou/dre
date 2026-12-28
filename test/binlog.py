"""Independent v4 binlog writer and tests, with optional MySQL-generated logs."""
import json
import os
from pathlib import Path
import struct
import sys
from zlib import crc32

from acceptance import digest
from binary import trial
from formatcases import score, no_export
from recordcases import incomplete, restart


def event(pos,t,body,crc=True,*,flags=0,shift=0,size=None):
    n=19+len(body)+4*crc if size is None else size
    h=struct.pack("<IBIIIH",1750000000,t,23,n,pos+n+shift,flags)
    b=h+body
    return b+struct.pack("<I",crc32(b)) if crc else b


def description(crc=True,*,active=False,alg=None,version=4,header=19,shift=0,change=False):
    sizes=bytearray(42)
    for t,n in ((2,13),(4,8),(15,57+42),(19,8),(30,10),(31,10),(32,10),(33,42),(34,42)):
        sizes[t-1]=n
    if change: sizes[3]=0
    settings=struct.pack("<H50sIB",version,b"8.4.0-test",1750000000,header)
    body=settings+sizes+bytes([int(crc) if alg is None else alg])
    raw=bytearray(b"\xfebin"+event(4,15,body,shift=shift))
    if active: raw[21]|=1
    return bytes(raw)


def query(n):
    return struct.pack("<IIBHH",4,0,1,0,0)+b"t\0SELECT '"+b"data"*n+b"'"


def build(crc=True,rotate=False,n=400):
    raw=description(crc)
    raw+=event(len(raw),2,query(n),crc)
    raw+=event(len(raw),16,struct.pack("<Q",15),crc)
    if rotate:
        return raw+event(len(raw),4,struct.pack("<Q",4)+b"next.000002",crc)
    return raw+event(len(raw),3,b"",crc)


def samples():
    return {f"{mode}-{end}-{n}":build(mode=="CRC32",end=="rotate",n)
            for mode in ("CRC32","NONE") for end in ("stop","rotate") for n in (1,1500,21000)}


def grades(items):
    return {k:"verified" if k.startswith("CRC32") else "structured" for k in items}


def flip(b,i):
    a=bytearray(b)
    a[i]^=1
    return bytes(a)


def broken(exe):
    head=description()
    off=len(head)
    full=build()
    one=full[:off]+event(off,2,query(400))
    before=full[:-23]
    assert full.startswith(one) and before+event(len(before),3,b"")==full
    bad=[full[:x] for x in (1,8,12,22,off-1,off,off+2,off+37,len(one)-1)]
    bad+=[flip(full,i) for i in (0,8,13,17,25,74,79,off-5,off-1,off+4,off+9,off+13,off+76,len(one)-1)]
    bad+=[description(**kw)+full[off:] for kw in
          (dict(version=3),dict(header=18),dict(change=True),dict(alg=2),dict(shift=-1))]
    bad+=[head+event(off,t,body) for t,body in (
        (0,b"no"),(1,b"no"),(15,b"a"*280),(45,b"next"),(2,b"X"*15),
        (2,query(5)[:14]+b"A"+query(5)[15:]),(3,b"x"),(4,bytes(8)+b"next"),
        (4,struct.pack("<Q",4)+b"\x00"),(4,b"\xff"*521),(16,b"1"))]
    bad+=[head+event(off,3,b"",shift=-1),head+event(off,3,b"",size=0),
          head+event(off,2,b"",size=0xffffff00)]
    for raw in bad:
        no_export(exe,"binlog",raw)
    for at in (0,12,off-1,off+1,off+70,len(one)-3):
        no_export(exe,"binlog",full,"--gap",f"{at}:1")
    no_export(exe,"binlog",full,"--read",f"1:{len(full)-1}")
    no_export(exe,"binlog",full,"--max-record",len(one)-2)
    no_export(exe,"binlog",full,"--directory","d")
    no_export(exe,"binlog",full,"--match-sha256",digest(before))
    for raw in (one,one+b"!?"*20,one+event(len(one),16,b"short"),
                flip(full,len(one)+19),flip(full,len(before)-2),
                one+event(len(one),16,bytes(8),shift=3)):
        incomplete(exe,"binlog",raw,one)
    for raw in (before,full[:-1],flip(full,-1),before+event(len(before),3,b"over")):
        incomplete(exe,"binlog",raw,before)
    incomplete(exe,"binlog",full,one,"--gap",f"{len(one)+20}:1")
    incomplete(exe,"binlog",full,before,"--max-record",len(full)-1)
    incomplete(exe,"binlog",flip(full,21),flip(full,21))
    plain=build(False,n=21000)
    no_export(exe,"binlog",plain,"--gap","71553:1")
    # Without payload checksums, a structurally valid change stays structural.
    different=flip(plain,300)
    _,c,r=trial(exe,different,["binlog"])
    assert c[0]["grade"]=="structured" and r[0]["sha256"]==digest(different)
    offset=(4<<20)-3
    _,c,r=trial(exe,b"x"*offset+full+b"extra",["binlog"],"--gap",f"{offset+len(full)}:1")
    assert len(c)==len(r)==1 and c[0]["region"]["offset"]==offset and r[0]["sha256"]==digest(full)
    for raw in (full,build(rotate=True)):
        _,c,r=trial(exe,raw,["binlog"])
        assert len(c)==len(r)==1 and "SELECT" not in json.dumps(c) and "next.000002" not in json.dumps(c)
    print("FC04q binlog",len(bad),"short or inconsistent, 13 prefix cases, checksum scope, gaps, filters and seam",flush=True)


def dense(exe):
    limit=1<<18
    start=description()
    wire=bytearray(start)
    for i in range(limit):
        wire.extend(event(len(wire),16,struct.pack("<Q",i+1)))
    def close(a):
        return bytes(a)+event(len(a),3,b"")
    at_limit=close(wire[:-31])
    _,c,r=trial(exe,at_limit,["binlog"])
    assert len(c)==len(r)==1 and c[0]["grade"]=="verified" and r[0]["sha256"]==digest(at_limit)
    incomplete(exe,"binlog",close(wire),bytes(wire))
    print("FC04q event cap",limit,"checked, next event excluded",len(wire),"bytes",flush=True)


def reference(exe,old):
    import dbwriter
    items=dbwriter.originals()
    assert len(items)==8
    for k in ("NONE-active","CRC32-active"):
        a=items.pop(k)
        assert a[21]&1
        incomplete(exe,"binlog",a,a)
    assert len(items)==6 and all(not v[21]&1 for v in items.values())
    score(exe,"binlog",items,grades(items),old)
    print("FC04q mysqlbinlog verified 6 closed logs, 2 open snapshots as prefixes",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    exe=Path(sys.argv[1]).resolve()
    old=Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None
    items=samples()
    score(exe,"binlog",items,grades(items),old)
    broken(exe)
    if os.getenv("DRE_BINLOG_STRESS")=="1":
        dense(exe)
    if os.getenv("DRE_MYSQL_BASE"):
        reference(exe,old)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        parts=[build(True,i%2==0,n=i) for i in range(145)]
        restart(exe,Path(worker),"binlog",parts,at_checkpoint=64)

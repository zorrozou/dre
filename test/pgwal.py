"""PostgreSQL WAL segment boundaries, continuations and record CRC32C."""
from collections import Counter
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from formatcases import no_export,score
from recordcases import incomplete

PAGE=8192
SIZE=1<<20
MAGIC=[0xd101,0xd106,0xd10d,0xd110,0xd113,0xd116,0xd118]


def crc(b):
    value=0xffffffff
    for x in b:
        value^=x
        for _ in range(8):
            value=(value>>1)^(0x82f63b78 if value&1 else 0)
    return value^0xffffffff


def record(previous,body=b"",info=0x20,rm=0):
    header=struct.pack("<IIQBBH",len(body)+24,0,previous,info,rm,0)
    return header+struct.pack("<I",crc(body+header))+body


def page(wire,magic,base,at,left):
    flags=4+2*(not at)+(left!=0)
    struct.pack_into("<HHIQI",wire,at,magic,flags,1,base+at,left)
    if at==0:
        struct.pack_into("<QII",wire,24,7919273,len(wire),PAGE)
        return 40
    return at+24


def segment(magic=0xd118,lengths=(24,24),*,number=3,head=0,wrong=None,details=False):
    # Layout fixtures only. Bodies of no-op records are opaque to the carver.
    wire=bytearray(SIZE)
    base=number*SIZE
    pos=page(wire,magic,base,0,head)
    assert 0<=head<PAGE-40
    wire[pos:pos+head]=b"k"*head
    pos=(pos+head+7)&~7
    prev=base-64
    starts=[]
    ends=[]
    for i,n in enumerate((*lengths,24)):
        if not pos%PAGE:
            pos=page(wire,magic,base,pos,0)
        starts.append(pos)
        info=0x40 if i==len(lengths) else 0x20
        body=bytes([i%127+1])*(n-24)
        encoded=record(prev,body,info)
        if wrong and i==wrong[0]:
            encoded=wrong[1](prev,body,info)
        prev=base+pos
        left=memoryview(encoded)
        while left:
            if not pos%PAGE:
                pos=page(wire,magic,base,pos,len(left))
            count=min(PAGE-pos%PAGE,len(left))
            assert pos+count<=SIZE
            wire[pos:pos+count]=left[:count]
            left=left[count:]
            pos+=count
        pos=(pos+7)&~7
        ends.append(pos)
    return (bytes(wire),starts,ends) if details else bytes(wire)


def samples():
    seq=[(24,71),(24,8109,101,27000),(8136,100),(8144,121),(8152,136),(37001,103),(25,78,10091)]
    cases={str(i+12):segment(v,seq[i]) for i,v in enumerate(MAGIC)}
    cases["inherited"]=segment(0xd118,(125,11001),head=91)
    return cases


def change(raw,i,value=None):
    b=bytearray(raw)
    if value is None:b[i]^=1
    else:struct.pack_into("<I",b,i,value)
    return bytes(b)


def broken(exe):
    b,starts,ends=segment(lengths=(24,17325,80),details=True)
    assert starts[:2]==[40,64] and ends[-1]<PAGE*3
    bad=[change(b,i) for i in (0,1,2,8,16,32,36,45,56,58,60)]
    bad.extend(change(b,i,n) for i,n in (
        (4,0),(32,1<<19),(32,0x300000),(32,1<<31),(36,4096),(40,23),(40,1<<30)))
    bad.extend(b[:i] for i in (18,39,61,63))
    bad.extend(segment(wrong=(0,fn)) for fn in (
        lambda p,v,t:record(p+SIZE,v,t),
        lambda p,v,t:record(p,v,t|4),
        lambda p,v,t:record(p,v,t,77),
        lambda p,v,t:record(p,b"a",0x40)))
    for i,x in enumerate(bad):
        try: no_export(exe,"pgwal",x)
        except AssertionError as e: raise AssertionError(('bad',i)) from e
    for i in (0,15,31,39,41,60):
        no_export(exe,"pgwal",b,"--gap",f"{i}:1")
    no_export(exe,"pgwal",b,"--read",f"1:{len(b)-1}")
    no_export(exe,"pgwal",b,"--directory","other")
    no_export(exe,"pgwal",b,"--match-sha256",digest(b[:-1]))
    # The high part of the segment address can only be cross-checked
    # against subsequent positions, not by the first record's checksum.
    moved=change(b,12)
    incomplete(exe,"pgwal",moved,moved[:64])
    for i in (64+22,PAGE-1,PAGE,PAGE+2,PAGE+4,PAGE+8,PAGE+16,2*PAGE+16,ends[1]-7):
        incomplete(exe,"pgwal",change(b,i),b[:64])
    wrong=segment(lengths=(24,17325,80),wrong=(1,lambda p,v,t:record(p-8,v,t)))
    incomplete(exe,"pgwal",wrong,b[:64])
    for i in (66,107,8400,16299):
        incomplete(exe,"pgwal",b,b[:64],"--gap",f"{i}:1")
    incomplete(exe,"pgwal",b,b[:64],"--max-record",11233)
    incomplete(exe,"pgwal",b[:ends[1]-7],b[:64])
    for raw in (change(b,ends[-1]),change(b,SIZE-1),b[:-1]):
        incomplete(exe,"pgwal",raw,b[:ends[-1]])
    # A valid switch record alone cannot certify nonzero trailing bytes.
    incomplete(exe,"pgwal",b,b[:ends[-1]],"--gap",f"{SIZE-10}:1")
    at=(4<<20)-1
    _,c,r=trial(exe,bytes(at)+b+b"x",["pgwal"],"--max-record",SIZE,"--gap",f"{at+SIZE}:1")
    assert len(c)==len(r)==1 and c[0]["region"]==dict(offset=at,length=SIZE) and r[0]["sha256"]==digest(b)
    print("FC07e WAL",len(bad),"invalid first records and headers, 21 prefix cases, seam, gaps and limits",flush=True)


def logical(exe):
    from squashfs import make
    from streams import exercise,one
    b=segment(lengths=(8112,158))
    data=make({"one":b,"two":b[:-1]},alias=False,block=65536)
    s,c,r=exercise(exe,data,"squashfs",formats=("pgwal",))
    assert s["streams_checked"]==len(c)==len(r)==2
    assert {v["sha256"] for v in r}=={digest(b),digest(b[:-1])}
    for x in c:
        rec=one(x["stream_check"]["records"])
        if x["file"]["size"]==SIZE:
            assert rec["grade"]=="verified" and rec["region"]["length"]==SIZE
        else:
            assert rec["grade"]=="partial" and rec["region"]["length"]<SIZE-1
    print("FC07e WAL one whole, one partial in two logical files",flush=True)


def official(exe):
    from pgwriter import originals
    for checks,mb in ((True,1),(False,1),(True,16)):
        _,wal=originals(checks,mb)
        expected={}
        wire=bytearray(73)
        for base,b in wal.items():
            assert int.from_bytes(b[8:16],"little")==base
            expected[len(wire)]=digest(b)
            wire.extend(b)
        s,c,r=trial(exe,wire,["pgwal"])
        assert len(c)==len(r)==len(wal) and s["written"]==len(wire)-73
        got={x["candidate_id"]:x["sha256"] for x in r}
        grades=Counter()
        for x in c:
            pos=x["region"]["offset"]
            assert expected.pop(pos)==got[x["id"]] and x["region"]["length"]==mb*SIZE
            if wire[pos+2]&1:assert x["grade"]=="structured"
            grades[x["grade"]]+=1
        assert not expected and set(grades)<={"verified","structured"}
        if mb==16:assert grades=={"verified":1}
        else:assert len(wal)>3 and grades["structured"]>0
        print("FC07e pg_waldump",mb,"MiB",checks,len(wal),"segments",dict(grades),flush=True)


def resume(exe,worker):
    from restart import Job,compare
    from storage import striped
    items=[segment(number=i+3) for i in range(67)]
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=striped(root,b"".join(items),16384,4)
        def test(name,stop):
            job=Job(exe,worker,root/name,spec,["--driver","pgwal","--window",65536])
            p=job.plan()
            if stop:
                stage=job.stop(p,"validation-batch",second=True)
                assert len(stage["candidates"])==64 and not stage.get("receipts")
                job.call("resume",p)
            else:job.call("run",p)
            report=job.report(p)
            assert len(report["candidates"])==len(items) and job.files(p,report)==items
            job.call("resume",p)
            compare(report,job.report(p))
            return report
        compare(test("resumed",True),test("direct",False))
    print("FC07e WAL 4 members, 67 segments, interrupted validation and repeated resume",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    exe=Path(sys.argv[1]).resolve()
    if os.getenv("DRE_PG_BASE"):
        official(exe)
    else:
        items=samples()
        score(exe,"pgwal",items,{k:"structured" if k=="inherited" else "verified" for k in items})
        broken(exe)
        logical(exe)
        if worker:=os.getenv("DRE_RESTART_TEST"):
            resume(exe,Path(worker))

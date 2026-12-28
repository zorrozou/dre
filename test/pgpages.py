"""Independent PostgreSQL 8 KiB heap page originals and reference checks."""
from collections import Counter
import json
import os
from pathlib import Path
import struct
import sys

from acceptance import digest
from binary import trial
from formatcases import no_export,score
from recordcases import restart


SIZE=8192


def page(block=0,n=3,*,checks=False,redirect=False,nulls=0):
    b=bytearray(SIZE)
    top=SIZE
    for i in range(1,n+1):
        if i==1 and redirect:
            struct.pack_into("<I",b,24,(2<<15)|2)
            continue
        attrs=nulls or 2
        start=(23+((attrs+7)//8 if nulls else 0)+7)&~7
        value=f"sample value {i}".encode()
        data=struct.pack("<i",i)+bytes([((len(value)+1)<<1)|1])+value if not nulls else b""
        total=start+len(data)
        top-=(total+7)&~7
        struct.pack_into("<I",b,24+(i-1)*4,total<<17|1<<15|top)
        struct.pack_into("<IIIHHHHHB",b,top,77+i,0,0,block>>16,block&65535,i,attrs,0x902 if not nulls else 0x901,start)
        b[top+start:top+total]=data
    struct.pack_into("<II6HI",b,0,1,0x240,0,0,24+4*n,top,SIZE,SIZE+4,0)
    if checks:
        fix_sum(b,block)
    return bytes(b)


def fix_sum(b,block):
    # Numeric page-format constants as eight consecutive 128-bit groups.
    seed=bytes.fromhex(
        "5b1f36e9b852596002ab50aa1de66d2a"
        "79ff467a9bb9f8a3217e7cd283e13d2c"
        "f8d4474fe39eb97042c6ae16993216fa"
        "7b093b5d98daff3cf718902a0b1c9cdb"
        "e58f764b187636bc5d7b3bb1e73de7de"
        "92bec979cca6c0b2304a097985aa43d4"
        "783125bb6ca8eaa2e407eac64b5cfc3e"
        "9fbf8c7615ca20bef2ca9fd3959bd756")
    b[8:10]=b"\0\0"
    words=struct.unpack("<2048I",b)
    result=block
    for lane,(h,) in enumerate(struct.iter_unpack(">I",seed)):
        for v in words[lane::32]+(0,0):
            h^=v
            h=(16777619*h^(h>>17))&0xffffffff
        result^=h
    struct.pack_into("<H",b,8,1+result%65535)


def samples():
    return {f"{mode}-{k}":page(i,n,checks=mode=="checked",**opts)
            for mode in ("checked","structure")
            for k,i,n,opts in (("first",0,1,{}),("multi",77031,115,{}),("hot",206,8,dict(redirect=True)),
                                ("null",91,10,dict(nulls=23)),("wide",0xffe00001,1,dict(nulls=1600)))}



def bad_pages(exe):
    one=page(71,1,checks=True)
    source=page(71,4,checks=True)
    first=struct.unpack_from("<H",source,24)[0]&0x7fff
    def patch(b,off,fmt,value,renew=True):
        a=bytearray(b)
        struct.pack_into("<"+fmt,a,off,value)
        if renew: fix_sum(a,71)
        return bytes(a)
    bad=[patch(source,i,"H",v) for i,v in [
        (10,8),(12,24),(12,39),(12,8192),(12,24+292*4),(14,24),(14,8193),(14,8188),(14,8192),
        (16,8176),(18,0x2003),(first+18,1601),(first+20,0x909)]]
    bad.extend(patch(source,first+22,"B",n) for n in (0,15,23,32,247))
    line=struct.unpack_from("<I",source,24)[0]
    bad.append(patch(source,28,"I",line))
    bad.extend(patch(source,24,"I",w) for w in (
            77,first|3<<15,1<<17|3<<15,1<<16,1<<16|1,1<<16|19,1<<17|1<<16|2,
            0xffff8000,1<<15|23<<17|first,1<<15|24<<17|first+1,1<<15|24<<17|4096))
    bad.extend(patch(source,off,"B",source[off]^1,False) for off in (0,8,9,20,91,5000,first+4,8191))
    bad.extend((patch(one,24,"I",0),patch(one,24,"I",3<<15),patch(one,first+16,"H",2),
                patch(one,first+14,"H",44)))
    for raw in bad: no_export(exe,"pgheap",raw)
    # A zero checksum leaves only structural evidence. The physical read
    # position must not be assumed to be a relation-relative page number.
    raw=patch(source,8,"H",0,False)
    _,c,r=trial(exe,raw,["pgheap"])
    assert c[0]["grade"]=="structured" and r[0]["sha256"]==digest(raw)
    assert "sample value" not in json.dumps(c)
    for i in (0,8,16,19,24,506,first,8191):
        no_export(exe,"pgheap",source,"--gap",f"{i}:1")
    for n in (4,20,24,671,8191):
        no_export(exe,"pgheap",source[:n])
    no_export(exe,"pgheap",source,"--read","1:8191")
    no_export(exe,"pgheap",source,"--match-sha256",digest(one))
    no_export(exe,"pgheap",source,"--directory","other")
    no_export(exe,"pgheap",source,"--max-record",8191)
    at=(4<<20)-17
    _,c,r=trial(exe,bytes(at)+source+b"*",["pgheap"],"--max-record",8192,"--gap",f"{at+8192}:1")
    assert len(c)==len(r)==1 and c[0]["region"]==dict(offset=at,length=8192)
    assert r[0]["sha256"]==digest(source)
    # A lost middle page does not hide a complete following page.
    _,c,r=trial(exe,source+source+one,["pgheap"],"--gap","8448:121","--allow-partial")
    assert [x["sha256"] for x in r]==[digest(source),digest(one)]
    print("FC07d heap",len(bad),"inconsistent page variants, 8 gaps, 5 cuts, filters, seam and next page",flush=True)


def logical(exe):
    from squashfs import make
    from streams import exercise,one
    a,b=page(17,checks=True),page(31)
    data=make({"some-table":a+b+a[:-1]},alias=False)
    s,c,r=exercise(exe,data,"squashfs",formats=("pgheap",))
    assert len(c)==s["streams_checked"]==1
    records=one(c)["stream_check"]["records"]
    assert [(x["region"]["offset"],x["grade"]) for x in records]==[(0,"verified"),(8192,"structured"),(16384,"unverified")]
    assert one(r)["sha256"]==digest(a+b+a[:-1])
    print("FC07d heap mixed pages and partial tail in one logical delivery",flush=True)


def upstream(exe):
    from pgwriter import originals
    for checked in (True,False):
        files,_=originals(checked)
        index=files.pop("many_pkey")
        assert len(index)>8192 and len(index)%SIZE==0
        expected={}
        wire=bytearray(b"k"*73+index)
        for k,b in files.items():
            assert b and len(b)%SIZE==0
            wire+=bytes(17)
            for i in range(0,len(b),SIZE):
                expected[len(wire)]=digest(b[i:i+SIZE])
                wire+=b[i:i+SIZE]
        s,c,r=trial(exe,wire,["pgheap"])
        assert len(c)==len(r)==len(expected)>100 and s["written"]==SIZE*len(expected)
        found={x["candidate_id"]:x["sha256"] for x in r}
        grades=Counter(x["grade"] for x in c)
        assert grades=={"verified" if checked else "structured":len(expected)},grades
        for x in c:
            assert x["region"]["length"]==SIZE
            assert expected.pop(x["region"]["offset"])==found[x["id"]]
        assert not expected
        print("FC07d upstream",checked,len(files),"relations",len(r),"pages",len(index)//SIZE,"index pages excluded",flush=True)


if __name__=="__main__":
    assert os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0 and __debug__
    exe=Path(sys.argv[1]).resolve()
    if os.getenv("DRE_PG_BASE"):
        upstream(exe)
    else:
        items=samples()
        score(exe,"pgheap",items,{k:"verified" if k.startswith("checked") else "structured" for k in items})
        bad_pages(exe)
        logical(exe)
        if worker:=os.getenv("DRE_RESTART_TEST"):
            restart(exe,Path(worker),"pgheap",[page(i,checks=i%2==0) for i in range(145)],at_checkpoint=64)

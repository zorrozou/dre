"""ET08i. Independently decode opt-in attributes, timestamps and block units."""
from copy import deepcopy
import os
import json
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from extmeta import u16,u32,fix_inode,fix_super,inode,put16,put32,crc,inode_seed
from inodes import Inspect,OPT,GEO,LIVE,numbers,make,reference
from restart import encoded

DETAIL="--inode-details"


def stamp(b,low,offset,end):
    t=struct.unpack_from("<i",b,low)[0]
    v=dict(low=u32(b,low),state="seconds",seconds=t)
    if offset+4<=end:
        high=u32(b,offset)
        v.update(extra=high,seconds=t+2**32*(high%4),state="invalid_fraction")
        if high//4<10**9:v.update(state="nanoseconds",nanoseconds=high//4)
    return v


def check_fields(raw,v):
    n=v["number"]
    at=inode(raw,n)
    b=raw[at:at+u16(raw,1112)]
    values=v["fields"]
    a=values["details"]
    if u32(raw,1024+72):
        assert a==dict(creator_os=u32(raw,1024+72),state="unsupported_creator")
        return
    huge=bool(u32(raw,1124)&8)
    wide=bool(u32(raw,1120)&128)
    flag=bool(u32(b,32)&0x40000)
    extra=u16(b,128) if len(b)>128 else 0
    end=128+extra
    x=dict(extra_size=extra,uid=u16(b,2)+65536*u16(b,120),gid=u16(b,24)+65536*u16(b,122),
        version_low=u32(b,36),wide_address=wide,huge_enabled=huge,
        attribute_block=u32(b,104)+(u16(b,118)*2**32 if wide else 0),
        atime=stamp(b,8,140,end),ctime=stamp(b,12,132,end),mtime=stamp(b,16,136,end))
    if v["record_check"]=="passed":
        x["checksum_raw"]=u16(b,124)+(u16(b,130)*65536 if extra>=4 else 0)
    if end>=148:x["created"]=stamp(b,144,148,end)
    if end>=156:x["version_high"]=u32(b,152)
    if end>=160:x["project_raw"]=u32(b,156)
    state="decoded"
    if any(x.get(key,{}).get("state")=="invalid_fraction" for key in ("atime","ctime","mtime","created")):
        state="partial"
    if flag and not huge:
        state="partial"
        x["usage_state"]="feature_conflict"
    else:
        n=u32(b,28)+(u16(b,116)*2**32 if huge else 0)
        x.update(usage_state="decoded",usage=dict(count=n,bytes=str(n*((1024<<u32(raw,1048)) if flag else 512)),
            unit="filesystem_block" if flag else "sector_512"))
    assert a==dict(state=state,linux=x,creator_os=0),(a,x)


def compare(path,v,geo):
    old=reference(path,v["number"],v,geo)
    if not old:return
    a=v["fields"]["details"]
    r=old["derived"]
    if a["state"]=="unsupported_creator":return
    x=a["linux"]
    assert r["uid"]==x["uid"] and r["gid"]==x["gid"]
    assert r["file_acl"]==x["attribute_block"] and r["extra_fields_end"]==128+x["extra_size"]
    if "checksum_raw" in x:assert r["checksum_raw"]==x["checksum_raw"]
    if "usage" in x:
        u=x["usage"]
        assert r["blocks_raw"]==u["count"] and r["blocks_bytes"]==int(u["bytes"])
        assert {"512_byte_sectors":"sector_512","filesystem_blocks":"filesystem_block"}[r["blocks_unit"]]==u["unit"]
    else:assert r["blocks_raw"] is None and r["blocks_bytes"] is None
    for k in ("atime","ctime","mtime","created"):
        name="crtime" if k=="created" else k
        if k not in x:
            assert name not in r["times"]
            continue
        t=x[k]
        if t["state"]!="invalid_fraction":
            assert r["times"][name].split(" ")[0]==f"{t['seconds']}.{t.get('nanoseconds',0):09d}"


def checks(exe,raw,truth,size,kind):
    by={name:int(i) for i,_,name in truth}
    ids=sorted(set(by.values())|{2})
    with TemporaryDirectory() as tmp:
        j=Inspect(exe,Path(tmp),raw)
        args=numbers(ids)
        p=j.plan(*args,LIVE,DETAIL)
        minimal=j.plan(*args,LIVE)
        assert "+inode-details/1" in p["algorithm"] and minimal["id"]!=p["id"]
        assert not minimal["request"].get("inode_details")
        assert j.plan(DETAIL,LIVE,*numbers(reversed(ids)))==p
        j.run(p,grant=minimal["id"],fail=True)
        j.run(minimal,grant=p["id"],fail=True)
        assert not list(j.work.iterdir())
        rich,cost=j.run(p)
        base,prior=j.run(minimal)
        assert prior["read_bytes"]==cost["read_bytes"]
        assert rich["status"]==base["status"]=="completed"
        assert j.run(p,"resume")[0]==rich
        simple=deepcopy(rich)
        count=0
        for v in simple["observations"]:
            check_fields(raw,v)
            compare(j.path,v,simple["geometry"])
            x=v["fields"].pop("details")["linux"]
            count+=3+("created" in x)
        assert simple==base
        quiet,_=j.run(j.plan(*args,DETAIL))
        assert [v for v in quiet["observations"] if "fields" in v]==[
            v for v in rich["observations"] if v["allocation"]=="free"]
        assert len([v for v in quiet["observations"] if "fields" in v])==2
        assert j.path.read_bytes()==raw
        print("ET08i fields",size,kind,len(ids),count,cost["read_bytes"],flush=True)


def variants(exe,raw,truth):
    no=next(int(i) for i,_,k in truth if k==b"late")
    start=inode(raw,no)

    def observe(b,expect="decoded",old=True):
        with TemporaryDirectory() as tmp:
            job=Inspect(exe,Path(tmp),b)
            p=job.plan(OPT,no,DETAIL)
            r,s=job.run(p)
            assert r==job.run(p,"resume")[0]
            assert s["status"]==r["status"]==("completed" if expect=="decoded" else "partial")
            v=r["observations"][0]
            assert v["state"]=="observed" and v["fields"]["details"]["state"]==expect
            check_fields(b,v)
            if old:compare(job.path,v,r["geometry"])
            assert job.path.read_bytes()==b
            return v["fields"]["details"]["linux"]

    def sample(extra=32,flag=False,enable=True,invalid=0):
        b=bytearray(raw)
        def write(i,n):put32(b,start+i,n)
        # Choose all four possible second extensions. Keep every byte
        # outside the declared region nonzero to detect accidental reads.
        put16(b,start+128,extra)
        for i in (2,24,116,118,120,122):put16(b,start+i,0xffff-i)
        for i,n in ((8,0x80000000),(12,0xffffffff),(16,0x7fffffff),(144,1),(28,0xffffffff),
                    (36,0x7ffffffe),(104,0xfedcba98),(152,0xbadfeed),(156,0x81234567)):
            write(i,n)
        for epoch,i in enumerate((132,136,140,148)):
            write(i,4*(10**9 if i==invalid else 999999999)+epoch)
        write(32,(u32(b,start+32)&~0x40000)+int(flag)*0x40000)
        put32(b,1124,(u32(b,1124)&~8)+int(enable)*8)
        fix_super(b)
        if extra:fix_inode(b,no)
        else:
            put16(b,start+124,0)
            put16(b,start+130,0xffff)
            put16(b,start+124,crc(b[start:start+u16(b,1112)],inode_seed(b,no))%65536)
        return b

    for extra in range(0,33,4):
        x=observe(sample(extra))
        assert x["uid"]>65535 and x["gid"]>65535 and x["attribute_block"]>2**32
        assert x["ctime"]["seconds"]==-1
        if extra>=16:assert x["atime"]["seconds"]==6442450944
        if extra>=24:assert x["created"]["seconds"]==12884901889
    for flag,enable in ((True,True),(False,False),(True,False)):
        x=observe(sample(flag=flag,enable=enable),"partial" if flag and not enable else "decoded")
        if flag and enable:assert int(x["usage"]["bytes"])>2**53
    for i in (132,136,140,148):
        x=observe(sample(invalid=i),"partial")
        assert sum(x[k]["state"]=="invalid_fraction" for k in ("atime","mtime","ctime","created"))==1
    print("ET08i synthetic 9 active lengths, 3 unit variants, 4 invalid fractions",flush=True)


def controls(exe,raw,truth):
    n=next(int(i) for i,_,name in truth if name==b"late")
    with TemporaryDirectory() as d:
        j=Inspect(exe,Path(d),raw)
        for a in ((GEO,),("--list-only",),("--inspect-directories",),("--inspect-allocation","0:4096"),(OPT,n,"--report-only")):
            j.plan(DETAIL,*a,fail=True)
        p=j.plan(OPT,n,DETAIL)
        tiny=j.plan(OPT,n)
        complete,_=j.run(p)
        basic,_=j.run(tiny)
        for plan,body,other,amount in ((p,complete,basic,13),(tiny,basic,complete,1)):
            f=j.work/("job-"+plan["id"])/"state.json"
            original=f.read_bytes()
            for k in range(amount):
                data=json.loads(original)
                r=data["body"]["report"]["inode_inspection"]
                v=r["observations"][0]
                a=v["fields"].get("details",{})
                x=a.get("linux")
                if k==0:v["fields"]=deepcopy(other["observations"][0]["fields"])
                if k==1:x["usage"]["bytes"]=str(int(x["usage"]["bytes"])+1)
                if k==2:x["atime"]["seconds"]+=1
                if k==3:x["ctime"]["nanoseconds"]=10**9
                if k==4:x["extra_size"]=512
                if k==5:del x["created"]
                if k==6:del x["project_raw"]
                if k==7:x["usage"]["count"]+=1
                if k==8:x["mtime"]["extra"]^=2
                if k==9:del x["checksum_raw"]
                if k==10:x["usage"]["unit"]="filesystem_block"
                if k==11:a["state"]="partial"
                if k==12:r["geometry"]["creator_os"]=1
                data["digest"]=digest(encoded(data["body"]))
                altered=encoded(data)
                f.write_bytes(altered)
                j.query(plan,fail=True)
                j.run(plan,"resume",fail=True)
                assert f.read_bytes()==altered
            f.write_bytes(original)
            assert j.run(plan,"resume")[0]==body
        print("ET08i controls 5 incompatible plans, 14 altered states, no writes",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("use a private remote lab")
    exe=Path(sys.argv[1]).resolve()
    for size in (1024,2048,4096):
        for kind in ("inline","inline-old","inline-large"):
            raw,truth=make(size,kind)
            checks(exe,raw,truth,size,kind)
            if size==4096 and kind=="inline":
                variants(exe,raw,truth)
                controls(exe,raw,truth)
    if os.getenv("DRE_INODE_REFERENCE"):print("ET08i reference matched")

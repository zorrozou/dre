"""NT04b. Mixed named streams across real attribute-list records."""
from tempfile import TemporaryDirectory
from pathlib import Path
import os
import sys
from hashlib import shake_256,sha256
import re
import struct
from ntlist import insert,oracle,list_layout,job
from ntfs import layout
from ext4 import tool

def make(cluster,count=18):
    with TemporaryDirectory() as folder:
        root=Path(folder)
        image=root/"volume"
        with image.open("xb") as f:f.truncate(48<<20)
        tool("mkntfs","-F","-Q","-C","-s",512,"-c",cluster,image)
        unit=16*cluster
        def mixed(key):
            x=key.encode() or b"default"
            return (x*unit)[:unit]+bytes(unit)+shake_256(x).digest(unit)+b"last"*511
        known={"":mixed("")}
        for i in range(count):
            name=f"s{i:02}"
            known[name]=mixed(name) if i%4==0 else shake_256(name.encode()).digest(100+i)
        for name,data in known.items():insert(image,data,name)
        oracle(image,known)
        raw=image.read_bytes()
        listing=tool("ntfscat","-a","32",image,"/report")
        mapping=tool("ntfscluster","-I","64",image).decode()
        return raw,known,listing,mapping


def positions(raw,known,listing,mapping,*,all_runs=False):
    # Independent ntfs-3g operations enumerate the run order, references
    # and each live stream. No DRE offset is used to select a fault.
    cluster=layout(raw)[1]
    encoded=mapping.split("0x20 - non-resident",1)[1].split("0x",1)[0]
    def spans(text):
        return [(int(a),int(b),int(c)) for a,b,c in
                re.findall(r"^\s*(\d+)\s+(-?\d+)\s+(\d+)\s*$",text,re.M)]
    offsets=[]
    for vcn,lcn,n in spans(encoded):
        assert vcn==len(offsets) and lcn>0
        offsets.extend((lcn+i)*cluster for i in range(n))
    assert len(offsets)==(len(listing)+cluster-1)//cluster
    assert b"".join(raw[o:o+cluster] for o in offsets)[:len(listing)]==listing
    i=0
    data={}
    names=[]
    while i<len(listing):
        kind,n,chars,off,low,ref,instance=struct.unpack_from("<IHBBQQH",listing,i)
        assert 26<=n<=len(listing)-i
        name=listing[i+off:i+off+2*chars].decode("utf-16-le")
        if kind==48:names.append(ref&((1<<48)-1))
        if kind==128:
            assert low==0 and name not in data
            data[name]=ref&((1<<48)-1)
        i+=n
    assert set(data)==set(known) and len(set(data.values()))>1
    refs=list_layout(raw)
    assert data=={q[4]:q[2] for q in refs if q[1]==128}
    assert refs[0][0]==offsets[0] and refs[-1][0]//cluster==offsets[-1]//cluster
    records=re.split(r"^\s*0x80 - (?:non-)?resident\s*$",mapping,flags=re.M)[1:]
    assert len(records)==len(data),(len(records),len(data))
    bodies={}
    unit=16*cluster
    for name,lines in zip(data,records,strict=True):
        locations={}
        for vcn,lcn,n in spans(lines):
            if lcn<0:continue
            for v in range(n):locations[vcn+v]=(lcn+v)*cluster
        if len(known[name])<=unit:
            if all_runs and locations:
                assert locations.keys()=={0}
                bodies[name]=locations
            continue
        assert all(k in locations for k in [0,32,48])
        assert b"".join(raw[locations[i]:locations[i]+cluster] for i in range(32,48))==known[name][2*unit:3*unit]
        bodies[name]=locations
    assert sum(32 in v for v in bodies.values())==6
    name_record,=names
    return offsets,data,bodies,name_record


def verify(r,payloads,truth,faults=None,has_name=True,deleted=False):
    faults=faults or {}
    items=r["candidates"] or []
    by={x["id"]:x for x in items}
    names={x["file"]["key"].get("stream",""):x for x in items}
    assert len(names)==len(items)==len(by)==len(truth) and set(names)==set(truth)
    assert len({x["file"]["key"]["object"] for x in items})==1
    actual={name:[] for name in truth}
    for t,got in zip(r["receipts"] or [],payloads,strict=True):
        key=by[t["candidate_id"]]["file"]["key"]
        name=key.get("stream","")
        pos=t["logical"]["offset"]
        assert t["verified"] and t["sha256"]==sha256(got).hexdigest()
        assert len(got)==t["logical"]["length"] and got==truth[name][pos:pos+len(got)]
        actual[name].append((pos,len(got)))
    for name,x in names.items():
        o=x["file"]
        assert o["size"]==len(truth[name]) and o["status"]==("deleted" if deleted else "live")
        assert [p["path"] for p in o.get("links",[]) if p.get("proven")]==(["report"] if has_name else [])
        assert any(a["check"]=="NTFS attribute list" for a in o["evidence"])
        holes,parts=faults.get(name,([],[(0,len(truth[name]))]))
        assert x["grade"]==("partial" if holes else "mapped")
        assert x["readable"]==len(truth[name])-sum(n for p,n in holes)
        assert sorted(actual[name])==parts,(name,actual[name],parts)
        assert [(z["offset"],z["length"]) for z in x["content"] if z["state"]=="missing"]==holes
    return names


def exercise(exe,cluster):
    raw,truth,listing,mapping=make(cluster)
    offsets,refs,mixed,name_record=positions(raw,truth,listing,mapping)
    assert len(offsets)==(2 if cluster==512 else 1)
    unit=16*cluster
    r,b=job(exe,raw)
    intact=verify(r,b,truth)
    for name in mixed:
        assert [(v["state"],v["length"]) for v in intact[name]["content"]]==[
            ("decoded",unit),("known_zero",unit),("data",unit),("decoded",2044)]
        assert all(v["decoding"]["codec"]=="lznt1" for v in intact[name]["content"][::3])
    def gaps(*holes):
        return [v for p in holes for v in ("--gap",f"{p}:1")]
    damaged=[mixed["s16"][0]+1,mixed["s16"][32]+89,mixed[""][48]+1]
    parts={"":([(3*unit,2044)],[(0,unit),(unit,unit),(2*unit,unit)]),
           "s16":([(0,unit),(2*unit+89,1)],[(unit,unit),(2*unit,89),(2*unit+90,unit-90),(3*unit,2044)])}
    r,b=job(exe,raw,*gaps(*damaged),"--allow-partial")
    names=verify(r,b,truth,parts)
    assert r["summary"]["status"]=="partial" and len(b)==24
    assert {k:v["id"] for k,v in intact.items()}=={k:v["id"] for k,v in names.items()}
    # No partial export without a grant. Other streams are independent.
    r,b=job(exe,raw,*gaps(*damaged))
    verify(r,b,truth,{k:(v[0],[]) for k,v in parts.items()})
    assert len(b)==17
    # Lose a separate extension record, the first compressed unit of a
    # named stream, and the tail of the default stream in the same job.
    mft,_,record=layout(raw)
    target=refs["s08"]
    assert target==name_record and target!=64 and target!=refs["s16"]
    pos=mft+target*record
    assert raw[pos:pos+4]==b"FILE"
    remain={k:v for k,v in truth.items() if refs[k]!=target}
    assert len(remain)==13 and set(parts)<=set(remain)
    r,b=job(exe,raw,*gaps(pos+17,*damaged),"--allow-partial")
    verify(r,b,remain,parts,has_name=target!=name_record)
    assert r["filesystems"][0]["issues"]
    # Loss of either list extent breaks all stream bindings.
    for where in offsets:
        r,b=job(exe,raw,*gaps(where+2,*damaged),"--allow-partial")
        assert not b and not r["candidates"] and r["filesystems"][0]["issues"]
    # Explicit selection on the same image cannot claim the default stream.
    r,b=job(exe,raw,"--candidate",intact["s16"]["id"],*gaps(*damaged),"--allow-partial")
    verify(r,b,{"s16":truth["s16"]},{"s16":parts["s16"]})
    assert len(b)==4
    print("NT04b mixed",cluster,len(truth),len(mixed),len(offsets),len(remain),
          sum(map(len,truth.values())),sum(map(len,b)),name_record==target,flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Run in the isolated lab")
    for c in (512,1024,2048,4096):
        exercise(Path(sys.argv[1]).resolve(),c)

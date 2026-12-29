"""NT05e. Confirm a nonresident $MFT attribute list before enumeration."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ntboot import new,num,erased
from ntlist import raw_attrs
from nttable import linked,active,bit,run_attr,assemble,put,independent,chain_proof
from selectfiles import Job as ImageJob


def external(source,n=2):
    data,meta=linked(source,n)
    out=bytearray(data)
    c,r,vb=meta["c"],meta["r"],meta["vb"]
    m,head,attrs=raw_attrs(data,0)
    listed,=[a for _,a in attrs if num(a,0,4)==0x20]
    payload=listed[24:]
    assert len(payload)==32*(4+n)<c
    lcn=next(i for i in range((7<<20)//c,len(data)//c-1) if not active(out,vb,i))
    start=lcn*c
    out[start:start+len(payload)]=payload
    bit(out,vb,lcn,1)
    # Keep the allocation tail distinct from the actual list bytes.
    out[start+len(payload):start+c]=bytes([0xa7])*(c-len(payload))
    header=bytearray(64)
    put(header,0,0x20,4)
    header[8]=1
    put(header,40,c,8)
    put(header,48,len(payload),8)
    put(header,56,len(payload),8)
    attr=run_attr(header,num(listed,14,2),lcn,0,1)
    root=assemble(head,[attr if a==listed else a for _,a in attrs])
    mirror=meta["mirror"]
    out[m:m+r]=out[mirror:mirror+r]=root
    meta.update(start=start,lcn=lcn,size=len(payload))
    return bytes(out),meta


def proof(report,n):
    chain_proof(report,n)
    for x in report["candidates"]:
        item,=[e for e in x["evidence"] if e["check"]=="MFT attribute list"]
        assert ", nonresident list," in item["reason"]


def spread(source):
    data,m=linked(source,13)
    out=bytearray(data)
    c,r,vb=m["c"],m["r"],m["vb"]
    pos,head,attrs=raw_attrs(data,0)
    listing,=[a for _,a in attrs if num(a,0,4)==0x20]
    payload=listing[24:]
    assert len(payload)==544 and c==512
    # Put the second cluster BEFORE the first on disk. Its last
    # entry belongs to the table bitmap. No adjacent fall-through.
    locs=[next(i for i in range(j*(1<<20)//c,(j+1)*(1<<20)//c)
               if not active(out,vb,i)) for j in (8,7)]
    for k,lcn in enumerate(locs):
        bit(out,vb,lcn,1)
        out[lcn*c:(lcn+1)*c]=payload[k*c:(k+1)*c].ljust(c,b"\xa7")
    a=bytearray(80)
    put(a,0,0x20,4)
    put(a,4,len(a),4)
    a[8]=1
    put(a,14,num(listing,14,2),2)
    put(a,24,1,8)
    put(a,32,64,2)
    put(a,40,2*c,8)
    put(a,48,len(payload),8)
    put(a,56,len(payload),8)
    for i,d in enumerate((locs[0],locs[1]-locs[0])):
        a[64+5*i:69+5*i]=bytes([0x31,1])+d.to_bytes(3,"little",signed=True)
    root=assemble(head,[a if x==listing else x for _,x in attrs])
    out[pos:pos+r]=out[m["mirror"]:m["mirror"]+r]=root
    assert len(out)==len(source)
    return bytes(out),m,locs


def crossing(exe):
    from indexed import deny
    source,expected=new(512,512)
    raw,m,locs=spread(source)
    independent(raw,expected)
    with TemporaryDirectory() as td:
        j=ImageJob(exe,Path(td),"ntfs",raw)
        r,files=j.run("--include-live","--save-index")
        assert sorted(files)==sorted(expected)
        proof(r,13)
        for loc in locs:
            deny(j,"--include-live","--gap",f"{loc*512}:1")
        r,files=j.run("--include-live","--gap",f"{locs[1]*512+32}:480")
        assert sorted(files)==sorted(expected)
        proof(r,13)
        assert (j.root/"source").read_bytes()==raw
    print("NT05e crossing",13,len(locs),len(files),sum(map(len,files)),flush=True)


def edited(raw,m):
    _,head,attrs=raw_attrs(raw,0)
    at,a=next((pos,a) for pos,a in attrs if num(a,0,4)==0x20)

    def replaced(attr):
        sample=bytearray(raw)
        root=assemble(head,[attr if x==a else x for _,x in attrs])
        for offset in (m["m"],m["mirror"]):
            sample[offset:offset+m["r"]]=root
        return sample

    for label,off,length,value in (
        ("flags",12,2,1),("sparse-flag",12,2,0x8000),("start",16,8,1),("last",24,8,1),
        ("pairs",32,2,65),("unit",34,2,1),("allocation",40,8,m["c"]*2),
        ("no-size",48,8,0),("initialized",56,8,m["size"]-1),
        ("sparse",64,1,1),("count",65,1,0),("outside",66,3,0x7fffff)):
        attr=bytearray(a)
        put(attr,off,value,length)
        yield label,replaced(attr)
    for size in (m["size"]-32,m["size"]+32,m["size"]+1,32*69):
        attr=bytearray(a)
        for off in (48,56):
            put(attr,off,size,8)
        yield f"length-{size}",replaced(attr)
    # The remaining bytes of a partially occupied cluster are not a
    # second copy of the list. No extra allocation is needed either.
    attr=run_attr(a,num(a,14,2),m["lcn"],0,2)
    put(attr,40,m["c"]*2,8)
    yield "surplus",replaced(attr)
    other=bytearray(raw)
    other[m["mirror"]+at+66]^=1
    yield "mirror",other
    free=bytearray(raw)
    bit(free,m["vb"],m["lcn"],0)
    yield "bitmap",free
    # A valid-looking list located in a different system stream cannot
    # corroborate itself. Keep the entire root pair in agreement.
    _,_,log=raw_attrs(raw,2)
    logdata,=[x for _,x in log if num(x,0,4)==0x80]
    from nttable import physical
    for label,unit in (("log",physical(logdata)[0]),("mft-tail",sum(m["segments"][-1][1:])-1)):
        assert active(raw,m["vb"],unit)
        moved=replaced(run_attr(a,num(a,14,2),unit,0,1))
        dst=unit*m["c"]
        moved[dst:dst+m["size"]]=raw[m["start"]:m["start"]+m["size"]]
        yield label,moved
    for label,offset in (("type",0),("length",4),("second-instance",32+24),
                         ("owner",64+16),("first-sequence",96+22),
                         ("later-instance",128+24),("bitmap-instance",160+24)):
        item=bytearray(raw)
        item[m["start"]+offset]^=1
        yield label,item


def conflicts(exe):
    from indexed import deny
    from restart import snapshot
    source,expected=new(512,4096)
    raw,m=external(source)
    n=0
    for label,changed in edited(raw,m):
        assert bytes(changed)!=raw and len(changed)==len(raw)
        with TemporaryDirectory() as td:
            j=ImageJob(exe,Path(td),"ntfs",bytes(changed))
            try:deny(j,"--include-live","--save-index")
            except Exception:
                print("unexpected",label,flush=True)
                raise
            assert not snapshot(j.out)
        n+=1
    assert n==28,n
    p=m["start"]
    holes=[p,p+96,p+m["size"]-1,m["vb"]+m["lcn"]//8,m["mirror"],m["extensions"][1]]
    with TemporaryDirectory() as td:
        j=ImageJob(exe,Path(td),"ntfs",raw)
        for i in holes:
            deny(j,"--include-live","--gap",f"{i}:1")
        r,files=j.run("--include-live","--gap",f'{p+m["size"]}:{m["c"]-m["size"]}')
        proof(r,2)
        assert sorted(files)==sorted(expected)
        r,others=j.run("--include-live","--gap",f'{m["user"]}:1')
        assert others==expected[2:] and r["summary"]["status"]=="partial"
        proof(r,2)
        assert (j.root/"source").read_bytes()==raw
    print("NT05e conflicts",n,len(holes),len(files),len(others),flush=True)


if __name__=="__main__":
    from nttable import layouts,native,versions,interrupt
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    exe=Path(sys.argv[1]).resolve()
    previous=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    layouts(exe,previous,external,proof,"NT05e")
    if os.getenv("DRE_PRIVATE_MOUNT")=="1":
        native(exe,previous,external,proof,"NT05e")
    conflicts(exe)
    crossing(exe)
    if previous:versions(exe,previous,"7",tag="NT05e")
    if os.getenv("DRE_RESTART_TEST"):
        interrupt(exe,external,"NT05e")

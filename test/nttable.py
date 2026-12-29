"""NT05d. Synthetic NTFS primary table with linked data records."""
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from ext4 import tool
from ntboot import CURRENT_NTFS,new,num,erased
from ntfs import layout
from ntlist import raw_attrs
from restart import Job,compare,snapshot
from selectfiles import Job as ImageJob


def put(b,i,value,size):
    b[i:i+size]=value.to_bytes(size,"little")


def physical(attr):
    # All seed volumes use a single initial NTFS mapping pair here.
    start=num(attr,32,2)
    sizes=attr[start]
    n=sizes&15
    m=sizes>>4
    assert n and m and not attr[start+1+n+m]
    length=num(attr,start+1,n)
    return num(attr,start+1+n,m),length


def run_attr(seed,id_,lcn,start,units):
    # Each continuation has its own mapping-pair origin. All size
    # fields reside only on the lowest VCN attribute record.
    attr=bytearray(seed[:64])
    assert 0<units<65536 and 0<lcn<1<<23
    width=1 if units<256 else 2
    attr+=bytes([0x30+width])+units.to_bytes(width,"little")+lcn.to_bytes(3,"little")+bytes(4-width)
    put(attr,4,len(attr),4)
    put(attr,14,id_,2)
    put(attr,16,start,8)
    put(attr,24,start+units-1,8)
    put(attr,32,64,2)
    if start:attr[40:64]=bytes(24)
    return attr


def entry(attr,index,seq):
    v=bytearray(32)
    v[:4]=attr[:4]
    put(v,4,32,2)
    v[7]=26
    if attr[8]:v[8:16]=attr[16:24]
    put(v,16,index+(seq<<48),8)
    v[24:26]=attr[14:16]
    return v


def fix(b):
    b=bytearray(b)
    usa,slots=struct.unpack_from("<HH",b,4)
    stride=len(b)//(slots-1)
    for i in range(1,slots):
        b[usa+2*i:usa+2*i+2]=b[i*stride-2:i*stride]
        b[i*stride-2:i*stride]=b[usa:usa+2]
    return b


def assemble(head,attrs):
    b=bytearray(len(head))
    off=num(head,20,2)
    b[:off]=head[:off]
    for a in attrs:
        b[off:off+len(a)]=a
        off+=len(a)
    assert off+8<=len(head)
    put(b,off,0xffffffff,4)
    put(b,24,off+8,4)
    put(b,40,1+max(num(a,14,2) for a in attrs),2)
    return fix(b)


def active(raw,base,index):
    return raw[base+index//8]>>(index%8)&1


def bit(raw,base,index,flag):
    off=base+index//8
    raw[off]=raw[off]&~(1<<(index%8))|flag<<(index%8)


def linked(source,n=2):
    assert n in (1,2,13)
    out=bytearray(source)
    m,c,r=layout(source)
    mirror=num(source,56)*c
    _,head,attrs=raw_attrs(source,0)
    table={num(a,0,4):a for _,a in attrs}
    assert set(table)=={16,48,128,176}
    first,total=physical(table[128])
    assert first*c==m and total*c==num(table[128],40)
    rb=physical(table[176])[0]*c
    volume,=[a for _,a in raw_attrs(source,6)[2] if num(a,0,4)==128]
    vb,units=physical(volume)
    vb*=c
    assert units*c>=len(out)//c//8
    assert num(table[128],48)>=66*r
    # The first linked record is in the original prefix. The next
    # one is inside a relocated piece, beyond that prefix.
    slots=[16,40][:n]
    cuts=[0,32*r//c,56*r//c][:n+1]+[total]
    if n==13:
        # Enough references to cross a 512-byte cluster boundary.
        assert c==512 and r==1024
        slots=[16]+list(range(32,44))
        cuts=[0]+[i*r//c for i in range(32,57,2)]+[total]
    assert sorted(set(cuts))==cuts and cuts[1]*c==32*r
    segments=[(0,first,cuts[1])]
    for k in range(1,n+1):
        count=cuts[k+1]-cuts[k]
        # Move into a free interval, away from the original location.
        target=next(i for i in range(((k*2+9 if n==13 else k*11)<<20)//c,len(out)//c-count-1)
                    if all(not active(out,vb,i+j) for j in range(count)))
        assert target>first+total
        start=first+cuts[k]
        assert all(active(out,vb,start+j) for j in range(count))
        out[target*c:(target+count)*c]=source[start*c:(start+count)*c]
        out[start*c:(start+count)*c]=bytes(count*c)
        for j in range(count):
            bit(out,vb,start+j,0)
            bit(out,vb,target+j,1)
        segments.append((cuts[k],target,count))
    def where(ino):
        start,lcn,_=next(x for x in segments if x[0]*c<=ino*r<(x[0]+x[2])*c)
        return (lcn-start)*c+ino*r
    seq=num(head,16,2)
    data=run_attr(table[128],num(table[128],14,2),first,0,cuts[1])
    listing=[entry(a,0,seq) for a in (table[16],table[48],data)]
    for i,slot in enumerate(slots):
        start,lcn,count=segments[i+1]
        assert not active(out,rb,slot) and (slot+1)*r<=start*c
        attr=run_attr(table[128],0,lcn,start,count)
        b=bytearray(head)
        put(b,16,i+3,2)
        put(b,18,0,2)
        put(b,32,seq<<48,8)
        put(b,44,slot,4)
        out[where(slot):where(slot)+r]=assemble(b,[attr])
        listing.append(entry(attr,slot,i+3))
        bit(out,rb,slot,1)
    listing.append(entry(table[176],0,seq))
    a=bytearray(24)+b"".join(listing)
    put(a,0,0x20,4)
    put(a,4,len(a),4)
    put(a,14,num(head,40,2),2)
    put(a,16,len(a)-24,4)
    put(a,20,24,2)
    root=assemble(head,[table[16],a,table[48],data,table[176]])
    out[m:m+r]=out[mirror:mirror+r]=root
    assert len(out)==len(source) and where(64)!=m+64*r
    for i in (64,65):
        assert out[where(i):where(i)+r]==source[m+i*r:m+(i+1)*r]
    meta=dict(m=m,c=c,r=r,mirror=mirror,slots=slots,extensions=list(map(where,slots)),rb=rb,vb=vb,
              user=where(64),segments=segments)
    return bytes(out),meta


def independent(raw,expected):
    with TemporaryDirectory() as td:
        path=Path(td)/"volume"
        path.write_bytes(raw)
        path.chmod(0o400)
        for args,want in zip(((),("-n","notes"),()),expected,strict=True):
            name="/other" if want==expected[-1] else "/note"
            assert tool("ntfscat",*args,path,name)==want
        assert path.read_bytes()==raw


def chain_proof(r,n):
    for x in r["candidates"]:
        item,=[e for e in x["evidence"] if e["check"]=="MFT attribute list"]
        assert item["result"]=="corroborated" and item["reason"].startswith(f"{n+1} MFT data segments")
        assert x["file"]["key"]["object"] not in ("0","16","40")
        assert x["grade"]=="mapped"


def layouts(exe,previous,build=linked,check_proof=chain_proof,tag="NT05d"):
    from indexed import deny
    from ntboot import check
    for s,c in ((512,4096),(512,1024),(4096,4096),(512,8192)):
        source,expected=new(s,c)
        for n in (1,2):
            raw,m=build(source,n)
            independent(raw,expected)
            with TemporaryDirectory() as td:
                j=ImageJob(exe,Path(td),"ntfs",raw)
                r,files=j.run("--include-live","--save-index")
                check_proof(r,n)
                assert sorted(files)==sorted(expected) and len(files)==len(r["candidates"])==3
                assert all(rec["verified"] and rec["sha256"]==digest(b)
                           for rec,b in zip(r["receipts"],files,strict=True))
                key=r["summary"]["index_id"]
                reused,again=j.run("--include-live","--from-index",key)
                compare(reused,r)
                assert again==files
                chosen,stream=j.run("--include-live","--from-index",key,"--match-sha256",digest(expected[1]))
                assert stream==[expected[1]] and chosen["summary"]["digest_matches"]==1
                assert not j.run("--include-live","--directory","unrelated")[1]
                assert not j.run()[1]
                assert (j.root/"source").read_bytes()==raw
            fallback=check(exe,erased(raw),expected)
            check_proof(fallback,n)
            print(tag,"streams",s,c,n,len(files),sum(map(len,files)),flush=True)
            if previous:
                with TemporaryDirectory() as td:
                    old=ImageJob(previous,Path(td),"ntfs",raw)
                    deny(old,"--include-live")
                    print(tag,"previous",s,c,n,0,len(files),flush=True)


def native(exe,previous,build=linked,check_proof=chain_proof,tag="NT05d"):
    from ext4 import kernel_image
    from indexed import deny
    source=kernel_image("ntfs")
    large=b"DRE-kernel-data\n"*8192+b"EndOfRecord"
    want=[large,b"",b"abc"]
    for n in (1,2):
        raw,m=build(source,n)
        with TemporaryDirectory() as td:
            j=ImageJob(exe,Path(td),"ntfs",raw)
            path=j.root/"source"
            for alias in ("/project/alive","/project/active-link"):
                assert tool("ntfscat",path,alias)==b"live"
            listing,none=j.run("--list-only","--save-index")
            assert not none and len(listing["candidates"])==3
            r,files=j.run("--from-index",listing["summary"]["index_id"])
            assert sorted(files)==sorted(want)
            check_proof(r,n)
            for x in r["candidates"]:
                assert x["file"]["status"]=="deleted" and not any(v["proven"] for v in x["file"].get("links",[]))
            assert not j.run("--directory","project")[1]
            _,live=j.run("--include-live","--directory","project")
            assert live==[b"live"]
            mixed,files=j.run("--include-live","--save-index")
            assert sorted(files)==sorted(want+live)
            active,=[x for x in mixed["candidates"] if x["file"]["status"]=="live"]
            assert {v["path"] for v in active["file"]["links"] if v["proven"]}=={"project/alive","project/active-link"}
            assert path.read_bytes()==raw
        if previous:
            with TemporaryDirectory() as td:
                deny(ImageJob(previous,Path(td),"ntfs",raw),"--include-live")
        print(tag,"deletion",n,len(want),sum(map(len,want)),len(files),sum(map(len,files)),flush=True)


def versions(exe,previous,old="6",current=CURRENT_NTFS,tag="NT05d"):
    source,expected=new(512,4096)
    for before,after,v in ((previous,exe,old),(exe,previous,current)):
        with TemporaryDirectory() as td:
            path=Path(td)/"input"
            path.write_bytes(source)
            path.chmod(0o400)
            spec=dict(members=[dict(id="m",path=str(path))],target="m")
            j=Job(before,None,Path(td)/"stage",spec,("--driver","ntfs","--include-live"))
            p=j.plan("--save-index")
            assert p["filesystems"][0]["version"]==v
            j.call("run",p)
            r=j.report(p)
            assert sorted(j.files(p,r))==sorted(expected)
            saved=j.preserve(p)
            j.exe=after
            j.call("resume",p,fail=True)
            denied=j.plan("--from-index",r["summary"]["index_id"])
            j.call("run",denied,fail=True)
            assert not j.output(denied).exists() and j.preserve(p)==saved
            clean=j.plan("--save-index")
            j.call("run",clean)
            assert sorted(j.files(clean,j.report(clean)))==sorted(expected)
            print(tag,"version",v,len(expected),flush=True)


def edits(raw,m):
    # Change one assertion at a time on the generated volume. The
    # on-disk copy order and valid update sequences stay independent.
    r=m["r"]
    root=m["m"]
    backup=m["mirror"]
    _,head,attrs=raw_attrs(raw,0)
    by_kind={num(a,0,4):pos for pos,a in attrs}
    listed=by_kind[32]+24
    data=by_kind[128]
    a,b=m["extensions"]
    first=raw[a:a+r]
    at=num(first,20,2)
    for name,position in (("root",root),("mirror",backup),("extension",a),("later",b)):
        item=bytearray(raw)
        item[position+r-1]^=1
        yield name+"-incomplete",item
    for name,pos,size in (("root-id",listed+16,2),("stream-id",listed+64+24,2),("entry-slot",listed+96+16,2),
                          ("entry-epoch",listed+96+22,2),("entry-offset",listed+96+8,2),
                          ("later-binding",listed+128+24,2),("first-range",data+24,2),
                          ("allocation-size",data+40,8),("initialized",data+56,8)):
        item=bytearray(raw)
        changed=bytearray(head)
        put(changed,pos,num(changed,pos,size)^1,size)
        item[root:root+r]=item[backup:backup+r]=fix(changed)
        yield name,item
    for name,off in (("copy-disagreement",backup+18),("record-id",a+44),("child-epoch",b+16),
                     ("child-parent",b+32),("child-free",a+22),("child-kind",a+at),("instance",b+at+14),
                     ("flags",b+at+12),("child-range",b+at+24),("child-start",a+at+16)):
        item=bytearray(raw)
        item[off]^=1
        yield name,item
    for key,base,indices in (("record-bit",m["rb"],m["slots"]),("map-bit",m["vb"],
                             [x[1] for x in m["segments"]]+[m["segments"][-1][1]+m["segments"][-1][2]-1])):
        for i in indices:
            item=bytearray(raw)
            assert active(item,base,i)
            bit(item,base,i,0)
            yield f"{key}-{i}",item
    # Equal logical length cannot authorize reusing a previously
    # assigned portion of the table.
    item=bytearray(raw)
    start,_,count=m["segments"][2]
    repeat=run_attr(item[b+at:b+at+72],0,m["segments"][1][1],start,count)
    item[b+at:b+at+72]=repeat
    yield "overlap",item


def conflicts(exe):
    from indexed import deny
    source,expected=new(512,4096)
    raw,m=linked(source)
    refused=0
    for label,changed in edits(raw,m):
        assert bytes(changed)!=raw and len(changed)==len(raw)
        with TemporaryDirectory() as td:
            j=ImageJob(exe,Path(td),"ntfs",bytes(changed))
            try:deny(j,"--include-live","--save-index")
            except Exception:
                print("unexpected result",label,flush=True)
                raise
            assert not snapshot(j.out)
            refused+=1
    assert refused==30,refused
    a,b=m["extensions"]
    holes=[m["m"],m["mirror"],a,b,m["rb"]+2,m["rb"]+5,
           m["vb"]+m["segments"][2][1]//8,m["m"]+6*m["r"]]
    with TemporaryDirectory() as td:
        j=ImageJob(exe,Path(td),"ntfs",raw)
        for at in holes:
            deny(j,"--include-live","--gap",f"{at}:1")
        # Failure of the user record is local to the two resident
        # streams. No fallback to the old unoccupied physical slot.
        r,files=j.run("--include-live","--gap",f'{m["user"]}:1')
        assert files==[expected[2]] and r["summary"]["status"]=="partial"
        chain_proof(r,2)
        old=m["m"]+64*m["r"]
        r,files=j.run("--include-live","--gap",f"{old}:1")
        assert sorted(files)==sorted(expected)
        assert (j.root/"source").read_bytes()==raw
    print("NT05d conflicts",refused,len(holes),1,len(files),flush=True)


def interrupt(exe,build=linked,tag="NT05d"):
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    source,expected=new(512,4096)
    raw,m=build(source)
    with TemporaryDirectory() as td:
        root=Path(td)
        image=root/"volume"
        image.write_bytes(raw)
        image.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(image))],target="m")
        control=None
        for stage in ("run","probe","filesystem-batch","published","receipt","index-ready","done"):
            j=Job(exe,worker,root/stage,spec,("--driver","ntfs","--include-live"))
            p=j.plan("--save-index")
            if stage=="run":j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r=j.report(p)
            if control is None:control=r
            compare(r,control)
            assert sorted(j.files(p,r))==sorted(expected)
            original=snapshot(j.output(p))
            j.call("resume",p)
            again=j.report(p)
            compare(again,control)
            key=r["summary"]["index_id"]
            assert again["summary"]["index_id"]==key and snapshot(j.output(p))==original
            q=j.plan("--from-index",key,"--match-sha256",digest(expected[1]))
            j.call("run",q)
            assert j.files(q,j.report(q))==[expected[1]]
        assert image.read_bytes()==raw
        print(tag,"exits",6,len(expected),len(expected[1]),flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    exe=Path(sys.argv[1]).resolve()
    previous=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    layouts(exe,previous)
    if os.getenv("DRE_PRIVATE_MOUNT")=="1":
        native(exe,previous)
    if previous:versions(exe,previous)
    conflicts(exe)
    if os.getenv("DRE_RESTART_TEST"):
        interrupt(exe)

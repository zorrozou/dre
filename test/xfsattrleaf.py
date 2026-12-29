"""XF03f. Compare V5 attribute leaves and external pages with independent originals."""
from collections import defaultdict
from contextlib import contextmanager
from hashlib import sha256, shake_256
from pathlib import Path
import re
import struct
import sys
from tempfile import TemporaryDirectory

from xfsattrs import ARGS, sources
from xfsdatareleased import xfs_info
from xfsdevices import create, require_lab, spec, trial, write_at
from xfsowners import ATTR, Map
from xfsrefcount import headers, read_at, reseal

ENTRIES={"values":{b"remote":shake_256(b"remote").digest(4901),b"local":b"local value",
                   b"empty":b"",b"more":shake_256(b"more").digest(8903),b"mix":bytes(range(244))},
         "other":{b"note":b"independent"}}


def layout(root,num,unit):
    image=root/"image"
    raw=xfs_info(image,"inode "+str(num),"p core.aformat a")
    assert "core.aformat = 2 (extents)" in raw
    mapping={}
    for row in re.findall(r"^\d+:\[(\d+),(\d+),(\d+),0\]",raw,re.M):
        logical,first,count=map(int,row)
        for i in range(count):
            assert logical+i not in mapping
            mapping[logical+i]=(first+i)*unit
    leaf=read_at(image,mapping[0],unit)
    assert leaf[8:10]==b"\x3b\xee" and struct.unpack_from(">H",leaf,56)[0]==5
    records={}
    pages={}
    for idx in range(80,120,8):
        off,flag=struct.unpack_from(">HB",leaf,idx+4)
        if flag==1:
            size,n=struct.unpack_from(">HB",leaf,off)
            begin=off+3
            key=bytes(leaf[begin:begin+n])
            assert leaf[begin+n:begin+n+size]==ENTRIES["values"][key]
        else:
            assert flag==0
            base,size,n=struct.unpack_from(">IIB",leaf,off)
            key=bytes(leaf[off+9:off+9+n])
            spans=[]
            for offset in range(0,size,unit-56):
                pos=mapping[base+len(spans)]
                page=read_at(image,pos,unit)
                chunk=ENTRIES["values"][key][offset:offset+unit-56]
                assert page[:4]==b"XARM" and struct.unpack_from(">II",page,4)==(offset,len(chunk))
                assert page[56:56+len(chunk)]==chunk
                spans.append((offset,len(chunk),pos+56))
            pages[key]=spans
        assert size==len(ENTRIES["values"][key]) and key not in records
        records[key]=(idx,off)
    assert set(records)==set(ENTRIES["values"]) and set(pages)=={b"more",b"remote"}
    assert 1+sum(map(len,pages.values()))==len(mapping)==len(set(mapping.values()))
    return mapping[0],leaf,records,pages


@contextmanager
def edit(image,at,page,offset,mask=1,seal=True,*,checksum=12):
    mod=bytearray(page)
    mod[offset]^=mask
    if seal:
        reseal(mod,checksum)
    try:
        write_at(image,at,mod)
        yield
    finally:
        write_at(image,at,page)
        assert read_at(image,at,len(page))==page


def check(exe,root,mode,prior):
    create(root,mode)
    path=root/"image"
    unit,sector,*_=headers(path)
    doc=spec(root,None)
    truth,ids=sources(root,entries=ENTRIES)
    num=ids["values"]
    leaf_at,leaf,records,pages=layout(root,num,unit)
    independent=(ids["other"],"xattr.user.note")
    small={independent:truth[independent]}
    big=(num,"xattr.user.more")
    middle=pages[b"more"][1]
    lost=middle[1]
    assert len(truth)==6 and sum(map(len,truth.values()))==14070

    def check_values(want,variant=doc,*,binary=exe,gap=False,pieces=False):
        flags=("--allow-partial",) if pieces else ()
        r,data=trial(binary,root,variant,*ARGS,*flags)
        keys={}
        for c in r.get("candidates") or []:
            obj=c["file"]
            k=obj["key"]
            pair=(int(k["object"]),k["stream"])
            assert pair in want and k["generation"] and obj["status"]=="live" and obj["size"]==len(want[pair])
            assert c["id"] not in keys
            keys[c["id"]]=pair
            name=pair[1].removeprefix("xattr.user.").encode()
            assert {v["path"] for v in obj["links"] if v["proven"]}=={"d/"+("values" if pair[0]==num else "other")}
            broken=gap and pair==big
            assert c["grade"]==("partial" if broken else "mapped")
            if broken:
                assert c["readable"]==len(want[big])-lost
                assert any(e["check"]=="XFS remote attribute" and e["result"]=="incomplete" for e in c["evidence"])
            if name not in pages:
                continue
            for run,(off,size,pos) in zip(obj["runs"],pages[name],strict=True):
                assert (run["offset"],run["length"])==(off,size)
                if broken and off==middle[0]:
                    assert run["state"]=="missing" and not run.get("member") and not run.get("physical")
                else:
                    assert run["state"]=="data" and run["member"]=="data" and run["physical"]==pos
        assert set(keys.values())==set(want) and len(keys)==len(want)
        seen=defaultdict(list)
        for rec,b in zip(r["receipts"],data,strict=True):
            pair=keys[rec["candidate_id"]]
            off=rec["logical"]["offset"]
            assert rec["logical"]["length"]==len(b) and b==want[pair][off:off+len(b)]
            assert rec["verified"] and sha256(b).hexdigest()==rec["sha256"]
            assert rec["file"].endswith(".part")==bool(gap and pair==big)
            seen[pair].append((off,len(b)))
        for pair,body in want.items():
            expected=[(0,len(body))]
            if gap and pair==big:
                expected=[(o,n) for o,n,p in pages[b"more"] if o!=middle[0]] if pieces else []
            assert sorted(seen[pair])==expected,(mode,pair,seen[pair],expected)
        return sum(map(len,data))

    if prior:
        assert check_values(small,binary=prior)==11
        print("XF03f prior",mode,len(small),11,flush=True)
    assert check_values(truth)==14070
    print("XF03f healthy",mode,unit,sector,len(truth),sum(map(len,truth.values())),sum(map(len,pages.values())),flush=True)
    damaged=spec(root,None)
    damaged["members"][0]["gaps"]=[dict(offset=middle[2]+23,length=1)]
    assert check_values(truth,damaged,gap=True)==14070-len(truth[big])
    assert check_values(truth,damaged,gap=True,pieces=True)==14070-lost
    _,data=trial(exe,root,damaged,*ARGS,"--allow-partial","--match-sha256",sha256(truth[big]).hexdigest())
    assert not data
    damaged["members"][0]["gaps"]=[dict(offset=leaf_at+100,length=1)]
    assert check_values(small,damaged,pieces=True)==11
    print("XF03f gaps",mode,lost,len(truth[big])-lost,len(pages[b"more"])-1,flush=True)
    if mode!="xleaf":
        return

    # Independent header, length, name, overlap and free-map changes.
    local,lpos=records[b"local"]
    more,mpos=records[b"more"]
    remote,rpos=records[b"remote"]
    assert leaf[mpos+3]==3 and leaf[rpos+3]==1
    changes=[(12,1,False),(3,1),(7,1),(9,1),(23,1),(39,1),(55,1),(57,2),
             (59,4),(61,4),(62,2),(67,4),(local,1),(local+5,1),(local+6,128),
             (local+6,6),(lpos,128),(lpos+2,255),(lpos+3,1),(mpos+3,2),
             (mpos+4,1),(mpos+8,255),(more+6,1),(remote+5,4),(rpos+3,1)]
    for fault in changes:
        with edit(path,leaf_at,leaf,*fault):
            check_values(small,pieces=True)
    for namespace in (2,4,8):
        for entry,key in ((local,"local"),(remote,"remote")):
            with edit(path,leaf_at,leaf,entry+6,namespace):
                allowed={k:v for k,v in truth.items() if k!=(num,"xattr.user."+key)}
                check_values(allowed)
    target=middle[2]-56
    page=read_at(path,target,unit)
    damage=[(56,1,False),(0,1),(7,1),(11,1),(16,1),(39,1),(47,1),(55,1)]
    for fault in damage:
        with edit(path,target,page,*fault):
            check_values(truth,gap=True,pieces=True)
    print("XF03f isolated",len(changes),6,len(damage),flush=True)

    # Keep the XARM identity intact while changing an independent
    # ownership record for only its middle block.
    tree=Map(root)
    row,=[v for v in tree.rows if v[0]<=target//unit<v[0]+v[1] and v[2]==num and v[3]&ATTR]
    block,n,owner,off=row
    delta=target//unit-block
    keep=[]
    if delta>0:
        keep.append((block,delta,owner,off))
    if n>delta+1:
        keep.append((block+delta+1,n-delta-1,owner,off+delta+1))
    for add in ([],[(block+delta,1,ids["other"],off+delta)],[(block+delta,1,num,ATTR+70)]):
        with tree.edit(keep+add,row):
            check_values(truth,gap=True,pieces=True)
    assert check_values(truth)==14070
    print("XF03f ownership",3,5,2,len(truth),flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    prior=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for name in ("xleaf1k","xleaf4k","xleaf"):
        with TemporaryDirectory() as tmp:
            check(exe,Path(tmp),name,prior)

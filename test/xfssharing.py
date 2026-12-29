"""XF03d. One shared block can occur at several offsets of a single file."""
from collections import Counter, defaultdict
from contextlib import contextmanager
from hashlib import shake_256, sha256
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from xfsdevices import create, require_lab, spec, trial, write_at
from xfsowners import Map, UNIT
from xfsrefcount import by_tree as counts, headers, inspect, read_at, reseal
from xfsreverse import by_tree, expected, layout, observed


def baseline(root):
    base=shake_256(b"base").digest(20*UNIT)
    values={"source":base+base[:2*UNIT]+base[:UNIT]}
    for name in ("twin","third"):
        body=bytearray(base)
        for i in range(20):
            if i%2==1 or (name=="third" and i%4==2):
                body[i*UNIT:(i+1)*UNIT]=shake_256(f"{name}-{i}".encode()).digest(UNIT)
        values[name]=bytes(body)
    names={}
    cursor=Counter()
    ended=set()
    with (root/"image").open("rb") as image:
        for line in (root/"shares").read_text().splitlines():
            tag,name,*fields=line.split()
            ino,off,start,n,flags=map(int,fields)
            assert tag=="DRE_SHARED" and names.setdefault(name,ino)==ino
            assert off==cursor[name] and name not in ended and n>0
            assert off%UNIT==start%UNIT==n%UNIT==0 and flags&~0x2001==0
            image.seek(start)
            assert image.read(n)==values[name][off:off+n]
            cursor[name]+=n
            if flags&1:
                ended.add(name)
    assert ended==set(values) and len(set(names.values()))==3
    assert cursor=={k:len(v) for k,v in values.items()}
    return {names[k]:v for k,v in values.items()},names["source"]


@contextmanager
def change(image,page,which,new_count):
    pos=page*UNIT
    raw=read_at(image,pos,UNIT)
    assert raw[:6]==b"R3FC\x00\x00"
    n=struct.unpack_from(">H",raw,6)[0]
    assert n>=2
    result=bytearray(raw)
    if new_count:
        struct.pack_into(">I",result,56+12*which+8,new_count)
    else:
        assert which==0
        struct.pack_into(">H",result,6,n-1)
        result[56:56+12*(n-1)]=raw[68:56+12*n]
    reseal(result)
    try:
        write_at(image,pos,result)
        yield
    finally:
        write_at(image,pos,raw)
        assert read_at(image,pos,UNIT)==raw


def delivery(binary,root,doc,truth,excluded,parts=False):
    flags=("--allow-partial",) if parts else ()
    r,bodies=trial(binary,root,doc,"--include-live",*flags)
    candidates={c["id"]:c for c in r["candidates"]}
    assert len(candidates)==len(truth)==3
    issues=r["filesystems"][0].get("issues",[])
    assert any(v["check"]=="XFS sharing agreement" for v in issues)==bool(excluded)
    wanted={no:set(range(0,len(value),UNIT)) for no,value in truth.items()}
    for no,off in excluded:
        wanted[no].remove(off)
    for c in candidates.values():
        no=int(c["file"]["key"]["object"])
        assert c["readable"]==len(wanted[no])*UNIT
        if len(truth[no])!=c["readable"]:
            assert c["grade"]=="partial"
            runs=[x for x in c["file"]["runs"] if x["state"]=="missing"]
            assert runs and all("reference count" in x["reason"] for x in runs)
            assert {(no,i) for x in runs for i in range(x["offset"],x["offset"]+x["length"],UNIT)}=={v for v in excluded if v[0]==no}
            if not parts:
                wanted[no].clear()
    seen=defaultdict(set)
    for rec,data in zip(r["receipts"] or [],bodies,strict=True):
        c=candidates[rec["candidate_id"]]
        no=int(c["file"]["key"]["object"])
        at=rec["logical"]["offset"]
        assert rec["logical"]["length"]==len(data) and at%UNIT==len(data)%UNIT==0
        assert rec["verified"] and rec["sha256"]==sha256(data).hexdigest()
        assert truth[no][at:at+len(data)]==data
        if c["grade"]=="partial":
            assert parts and rec["file"].endswith(".part")
        for off in range(at,at+len(data),UNIT):
            assert off not in seen[no]
            seen[no].add(off)
    assert all(seen[no]==want for no,want in wanted.items())
    return sum(map(len,bodies))


def check(exe,root,previous):
    create(root,"rmapalias")
    image,doc=root/"image",spec(root,None)
    unit,_,_,page,height,n=headers(image)
    _,depth,pages=layout(image)
    assert (unit,height,n,depth,pages)==(UNIT,1,1,1,1)
    truth,source=baseline(root)
    want=expected(root,unit)
    assert by_tree(image,unit,depth,pages)==want
    assert counts(image,unit,height,n)=={pos:len(v) for pos,v in want.items() if len(v)>1}
    hist=Counter((len(v),len({ino for ino,_ in v})) for v in want.values())
    assert hist=={(1,1):34,(2,2):5,(3,3):4,(5,3):1,(2,1):1}
    start=min(want)
    assert {(source,i*unit) for i in (0,20,22)}<=want[start]
    assert want[start+unit]=={(source,unit),(source,21*unit)}
    a=inspect(exe,root,doc,0,max(want)+unit)
    assert a["status"]=="completed" and observed(a,unit)==want
    total=delivery(exe,root,doc,truth,set())
    assert total==63*unit
    print("XF03d repeated",len(want),total,5,3,2,1,flush=True)

    def conflict(pos,length,excluded,label):
        q=inspect(exe,root,doc,pos+39,length-72)
        assert q["status"]=="partial" and q["occupied_bytes"]==length-72
        assert not q["free_bytes"] and not q["unknown_bytes"] and not q["conflict_bytes"]
        for s in q["segments"]:
            assert s["unconfirmed"]
            claims=[q["evidence"][i] for i in s["references"]]
            note,=[x for x in claims if "sharing mismatch" in x["source"]]
            assert note["kind"]=="unknown" and not note.get("confirmed") and label in note["source"]
        assert inspect(exe,root,doc,pos+length,unit)["status"]=="completed"
        kept=delivery(exe,root,doc,truth,excluded,True)
        assert kept==total-len(excluded)*unit
        return kept

    for count in (4,6,0):
        with change(image,page,0,count):
            if previous:
                assert delivery(previous,root,doc,truth,set())==total
            assert delivery(exe,root,doc,truth,want[start])==0
            assert conflict(start,unit,want[start],f"count tree value {count}")==58*unit
    with change(image,page,1,3):
        lost=want[start+unit]|want[start+2*unit]
        assert len(lost)==4
        assert delivery(exe,root,doc,truth,lost)==20*unit
        assert conflict(start+unit,2*unit,lost,"reverse records 2")==59*unit
    tree=Map(root)
    with tree.edit([], (start//unit,1,source,22)):
        assert delivery(exe,root,doc,truth,want[start])==0
        assert conflict(start,unit,want[start],"reverse records 4")==58*unit
    assert delivery(exe,root,doc,truth,set())==total
    print("XF03d inconsistent",3,58*unit,1,59*unit,1,58*unit,int(bool(previous)),flush=True)


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as tmp:
        check(Path(sys.argv[1]).resolve(strict=True),Path(tmp),
              Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None)

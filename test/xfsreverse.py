"""XF03b. Compare three sources of XFS physical and logical ownership."""
from collections import Counter, defaultdict
from pathlib import Path
import re
import struct
import sys
from tempfile import TemporaryDirectory

from xfsdatareleased import xfs_info
from xfsdevices import create, require_lab, spec, write_at
from xfsrefcount import (headers, inspect, live, originals, read_at, reseal)

MODES = {"rmap4k": (20,1), "refdeep": (896,2), "rmap1k": (448,3)}
MARK = "XFS AG 0 reverse map "
DATA = re.compile(MARK+r"data at physical block (\d+) logical block (\d+)")


def layout(image):
    raw = xfs_info(image, "agf 0", "p rmaproot rmaplevel rmapblocks")
    nums = dict((k,int(v)) for k,v in re.findall(r"^(\w+) = (\d+)$", raw, re.M))
    return nums["rmaproot"], nums["rmaplevel"], nums["rmapblocks"]


def expected(root, unit):
    result = defaultdict(set)
    for line in (root/"shares").read_text().splitlines():
        tag, name, *fields = line.split()
        ino, logical, start, size, _ = map(int, fields)
        assert tag=="DRE_SHARED"
        for off in range(0,size,unit):
            result[start+off].add((ino,logical+off))
    return result


def by_tree(image, unit, depth, pages):
    # Use the independent read-only decoder. Keep repeated physical
    # positions when the files or logical positions differ.
    result = defaultdict(set)
    visits = 0
    def walk(path, level):
        nonlocal visits
        visits += 1
        assert visits<=pages<=256
        if level:
            count = xfs_info(image,*path,"p numrecs")
            n = int(re.search(r"numrecs = (\d+)",count)[1])
            assert 1<=n<=128
            for i in range(n):
                walk([*path,f"addr ptrs[{i+1}]"],level-1)
            return
        rows = xfs_info(image,*path,"p recs")
        assert "[startblock,blockcount,owner,offset,extentflag,attrfork,bmbtblock]" in rows
        lines = re.findall(r"^\d+:\[(\d+),(\d+),(-?\d+),(\d+),([01]),([01]),([01])\]",rows,re.M)
        assert lines
        for fields in lines:
            start, count, ino, logical, unwritten, attr, tree = map(int,fields)
            if ino<=0 or unwritten or attr or tree:
                continue
            assert 0<count<=4096
            for delta in range(count):
                result[(start+delta)*unit].add((ino,(logical+delta)*unit))
    walk(["agf 0","addr rmaproot"],depth-1)
    assert visits==pages
    return result


def observed(a,unit):
    out=defaultdict(set)
    for item in a["evidence"]:
        m=DATA.fullmatch(item["source"])
        if not m:
            continue
        assert item["confirmed"] and item["kind"]=="used"
        ino=int(re.fullmatch(r"inode/(\d+)",item["owner"])[1])
        start,off=(int(i)*unit for i in m.groups())
        assert start<=item["offset"]
        for pos in range(item["offset"],item["offset"]+item["length"],unit):
            pair=(ino,off+pos-start)
            assert pair not in out[pos]
            out[pos].add(pair)
    return out


def faults(exe,root,mode,truth,target):
    image,doc=root/"image",spec(root,None)
    unit,sector,stride,*_=headers(image)
    block,levels,pages=layout(image)
    fields=xfs_info(image,"freesp -d")
    def free_in(id):
        return max((int(start)+int(n)-2+id*stride)*unit
                   for group,start,n in re.findall(r"^\s*(\d+)\s+(\d+)\s+(\d+)\s*$",fields,re.M)
                   if int(group)==id and int(n)>1)
    own,other=free_in(0),free_in(1)
    assert inspect(exe,root,doc,own,unit)["free_bytes"]==unit
    path=[]
    cap=(unit-56)//44
    for level in reversed(range(levels)):
        at=block*unit
        page=read_at(image,at,unit)
        assert page[:4]==b"RMB3"
        height,n=struct.unpack_from(">HH",page,4)
        assert height==level and n>0
        path.append((at,page,n))
        if level:
            block=struct.unpack_from(">I",page,56+40*cap+4*(n-1))[0]
    origin,head,_=path[0]
    end,tail,k=path[-1]
    header=read_at(image,sector,sector)
    def withheld(variant):
        info=inspect(exe,root,variant,own,unit)
        assert info["status"]=="partial" and info["unknown_bytes"]==unit
        assert any("reverse mapping tree unavailable" in e["source"] for e in info["evidence"])
        assert not any(e.get("owner") for e in info["evidence"])
    missing=spec(root,None)
    missing["members"][0]["gaps"]=[dict(offset=end+57,length=1)]
    withheld(missing)
    surviving=inspect(exe,root,missing,target,unit)
    assert not observed(surviving,unit) and surviving["occupied_bytes"]==unit
    assert surviving["status"]=="partial"
    neighbour=inspect(exe,root,missing,other,unit)
    assert neighbour["status"]=="completed" and neighbour["free_bytes"]==unit
    cases=[(end,tail,52,None),(end,tail,0,52),(end,tail,23,52),(end,tail,32,52),
           (end,tail,51,52),(end,tail,11,52),(end,tail,15,52),
           (sector,header,83,216),(sector,header,39,216)]
    for at,b,n in path[:-1]:
        cases.extend([(at,b,59,52),(at,b,67,52),(at,b,79,52),(at,b,87,52),
                      (at,b,95,52),(at,b,56+40*cap+3,52)])
    for at,raw,i,seal in cases:
        altered=bytearray(raw)
        altered[i]^=1
        if seal is not None:
            reseal(altered,seal)
        try:
            write_at(image,at,altered)
            withheld(doc)
        finally:
            write_at(image,at,raw)
    # Add a sorted and correctly indexed owner at the end of the
    # rightmost leaf without changing the authoritative free-space tree.
    assert k<(unit-56)//24
    where=own//unit
    owner=min(truth)
    beyond=len(truth[owner])//unit+29
    try:
        # A second location for an already mapped logical block is
        # inconsistent even without consulting the free-space tree.
        for logical in (0,beyond):
            for at,raw,n in path[:-1]:
                altered=bytearray(raw)
                struct.pack_into(">IQQ",altered,76+40*(n-1),where,owner,logical)
                reseal(altered)
                write_at(image,at,altered)
            altered=bytearray(tail)
            struct.pack_into(">H",altered,6,k+1)
            struct.pack_into(">IIQQ",altered,56+24*k,where,1,owner,logical)
            reseal(altered)
            write_at(image,end,altered)
            if logical==0:
                withheld(doc)
                continue
            result=inspect(exe,root,doc,own,unit)
            assert result["conflict_bytes"]==unit and not result["free_bytes"]
            assert observed(result,unit)=={own:{(owner,logical*unit)}}
    finally:
        for at,raw,_ in path:
            write_at(image,at,raw)
    assert inspect(exe,root,doc,own,unit)["free_bytes"]==unit
    print("XF03b faults",mode,len(cases),1,1,1,1,flush=True)


def check(exe, root, mode, previous):
    count, depth=MODES[mode]
    create(root,mode)
    image, doc=root/"image",spec(root,None)
    unit,sector,stride,*_=headers(image)
    block, levels, pages=layout(image)
    assert levels==depth
    owners,truth=originals(root,unit,count)
    want=expected(root,unit)
    assert set(want)==set(owners)
    assert all(len(want[p])==len(owners[p]) for p in owners)
    assert by_tree(image,unit,levels,pages)==want
    stop=max(owners)+unit
    if previous:
        before=inspect(previous,root,doc,0,stop)
        assert before["driver"]["version"]=="15"
        assert not observed(before,unit)
        assert live(previous,root,doc,truth)==count*4096*3
        print("XF03b previous",mode,0,flush=True)
    report=inspect(exe,root,doc,0,stop)
    assert report["status"]=="completed" and not report["conflict_bytes"] and not report["unknown_bytes"]
    assert observed(report,unit)==want
    assert any(e["source"]==MARK+"headers" for e in report["evidence"])
    assert any(e["source"]==MARK+"inode chunk" for e in report["evidence"])
    amount=live(exe,root,doc,truth)
    covered=Counter()
    for row in report["segments"]:
        for pos in range(row["offset"],row["offset"]+row["length"],unit):
            if pos not in want:
                continue
            n=len(want[pos])
            assert row["allocation"]==("shared" if n>1 else "used")
            sources=[report["evidence"][i] for i in row["references"]]
            assert sum(bool(DATA.fullmatch(e["source"])) for e in sources)==n
            assert (n>1)==any(e["source"]==f"XFS AG 0 refcount {n}" for e in sources)
            covered[n]+=unit
    assert covered[1]+2*covered[2]+3*covered[3]==amount
    for n in (1,2,3):
        pos=max(p for p in want if len(want[p])==n)
        part=inspect(exe,root,doc,pos+37,157)
        assert observed(part,unit)=={pos+37:{(ino,off+37) for ino,off in want[pos]}}
    print("XF03b mapped",mode,unit,sector,depth,pages,covered[1],covered[2],covered[3],amount,flush=True)
    faults(exe,root,mode,truth,min(want))


if __name__=="__main__":
    require_lab()
    for mode in MODES:
        with TemporaryDirectory() as tmp:
            check(Path(sys.argv[1]).resolve(strict=True),Path(tmp),mode,
                  Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None)

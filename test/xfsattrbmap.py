"""XF03i. Attribute extent mappings, per-fork ownership and page loss."""
from collections import defaultdict
from hashlib import sha256, shake_256
import os
from pathlib import Path
import re
import struct
import sys
from tempfile import TemporaryDirectory

from restart import Job, snapshot
from xfsattrs import ARGS, JOBS, sources
from xfsattrleaf import edit
from xfsdatareleased import xfs_info
from xfsdevices import CURRENT_XFS, create, require_lab, spec, trial
from xfsowners import ATTR, TREE, Map
from xfsrefcount import headers, read_at


def entries(n):
    truth = {"other":{b"note":b"independent"}}
    for name in ("values","sibling"):
        names = [("block-%03d"%i).encode() for i in range(n)]
        truth[name] = {key:shake_256(name.encode()+key).digest(4901+i) for i,key in enumerate(names)}
    return truth


def layout(path, unit, num, truth):
    raw = xfs_info(path,"inode "+str(num),"p core.aformat core.forkoff a","bmap -a")
    assert "core.aformat = 3 (btree)" in raw and "a.bmbt.level = 1" in raw
    rows = re.findall(r"attr offset (\d+) startblock (\d+) \(0/\d+\) count (\d+) flag 0",raw)
    assert len(rows)==raw.count("attr offset ") and len(rows)>=len(truth)
    table = {}
    for row in rows:
        logical,block,length = map(int,row)
        for i in range(length):
            assert logical+i not in table
            table[logical+i] = (block+i)*unit
    # All images in this test have 512-byte inodes and power-of-two AG size.
    slot = read_at(path,num*512,512)
    assert slot[83]==3 and slot[:2]==b"IN"
    start = 176+8*slot[82]
    level,count = struct.unpack_from(">HH",slot,start)
    assert level==1 and count==(2 if unit==1024 else 1)
    base = start+4+(512-start-4)//16*8
    pages = []
    for j in range(count):
        address, = struct.unpack_from(">Q",slot,base+8*j)
        pos = address*unit
        page = read_at(path,pos,unit)
        assert page[:6]==b"BMA3\0\0" and int.from_bytes(page[56:64],"big")==num
        pages.append((pos,page))
    assert len(set([*table.values(),*(pos for pos,_ in pages)]))==len(table)+len(pages)
    # Decode the names independently from the leaf entries. Match remote
    # bytes to precomputed originals through xfs_db's physical mapping.
    spans = {}
    seen = set()
    for logical,pos in table.items():
        page = read_at(path,pos,unit)
        if page[:4]==b"XARM":
            continue
        seen.add(logical)
        if page[8:10]==b"\x3e\xbe":
            continue
        assert page[8:10]==b"\x3b\xee"
        size, = struct.unpack_from(">H",page,56)
        for j in range(80,80+size*8,8):
            entry,flag = struct.unpack_from(">HB",page,j+4)
            assert flag==0
            first,total,n = struct.unpack_from(">IIB",page,entry)
            name = bytes(page[entry+9:entry+9+n])
            value = truth[name]
            assert len(value)==total
            pair = (num,"xattr.user."+name.decode())
            assert pair not in spans
            blocks = []
            for offset in range(0,total,unit-56):
                key = first+len(blocks)
                assert key not in seen
                seen.add(key)
                at = table[key]
                remote = read_at(path,at,unit)
                chunk = value[offset:offset+unit-56]
                assert remote[:4]==b"XARM" and struct.unpack_from(">II",remote,4)==(offset,len(chunk))
                assert remote[56:56+len(chunk)]==chunk
                blocks.append((offset,len(chunk),at+56))
            spans[pair] = blocks
    assert len(spans)==len(truth) and set(table)==seen
    return pages,spans


def verify(report,data,truth,ids,spans,lost=None,pieces=False):
    names = {v:"d/"+k for k,v in ids.items()}
    items = {}
    for c in report["candidates"]:
        obj = c["file"]
        k = obj["key"]
        pair = (int(k["object"]),k["stream"])
        assert c["id"] not in items and pair in truth and k["generation"] and obj["status"]=="live"
        items[c["id"]] = pair
        assert obj["size"]==len(truth[pair])
        assert {p["path"] for p in obj["links"] if p["proven"]}=={names[pair[0]]}
        missing = lost and pair==lost[0]
        assert c["grade"]==("partial" if missing else "mapped")
        if pair[0]==ids["other"]:
            continue
        assert any("attribute extent tree CRC" in e["reason"] for e in c["evidence"] if e["check"]=="XFS user attribute")
        for run,span in zip(obj["runs"],spans[pair],strict=True):
            assert (run["offset"],run["length"])==span[:2]
            if missing and span==lost[1]:
                assert run["state"]=="missing" and not run.get("member") and not run.get("physical")
            else:
                assert run["state"]=="data" and run["member"]=="data" and run["physical"]==span[2]
    assert len(items)==len(truth) and set(items.values())==set(truth),(len(items),len(truth))
    got = defaultdict(list)
    for rec,b in zip(report["receipts"],data,strict=True):
        pair = items[rec["candidate_id"]]
        off = rec["logical"]["offset"]
        assert rec["verified"] and rec["sha256"]==sha256(b).hexdigest()
        assert rec["logical"]["length"]==len(b) and b==truth[pair][off:off+len(b)]
        assert rec["file"].endswith(".part")==bool(lost and pair==lost[0])
        got[pair].append((off,len(b)))
    for pair,value in truth.items():
        expected = [(0,len(value))]
        if lost and pair==lost[0]:
            expected = [span[:2] for span in spans[pair] if span!=lost[1]] if pieces else []
        assert sorted(got[pair])==expected
    assert sum(map(len,data))==sum(map(len,truth.values()))-(0 if not lost else lost[1][1] if pieces else len(truth[lost[0]]))


def batches(exe,worker,root,doc,truth,ids,spans,base):
    for event in ("filesystem-batch","published"):
        j = Job(exe,worker,root/event,doc,JOBS)
        p = j.plan()
        stopped = j.stop(p,event)
        if event=="filesystem-batch":
            assert len(stopped["candidates"])==128 and stopped["filesystems"][0]["cursor"]&0xffff==36
        j.call("resume",p)
        report = j.report(p)
        verify(report,j.files(p,report),truth,ids,spans)
        assert report["candidates"]==base["candidates"]
        saved = snapshot(j.output(p))
        j.call("resume",p)
        assert snapshot(j.output(p))==saved
    print("XF03i restart",2,4,flush=True)


def upgrade(exe,prior,root,doc,truth,ids,spans,small):
    j = Job(exe,None,root/"upgrade",doc,JOBS)
    plans,indices = {},{}
    variants = ((prior,"35",small),(exe,CURRENT_XFS,truth))
    for binary,version,want in variants:
        j.exe = binary
        p = j.plan("--list-only","--save-index")
        j.call("run",p)
        r = j.report(p)
        assert r["filesystems"][0]["driver"]==dict(name="xfs",version=version)
        assert not list(j.out.iterdir()) and len(r["candidates"])==len(want)
        plans[version],indices[version] = p,r["summary"]["index_id"]
    assert len(set(indices.values()))==2 and len({v["id"] for v in plans.values()})==2
    for binary,other in ((exe,"35"),(prior,CURRENT_XFS)):
        j.exe = binary
        j.call("resume",plans[other],fail=True)
        j.call("run",j.plan("--from-index",indices[other]),fail=True)
        assert not list(j.out.iterdir())
    for binary,version,want in variants:
        j.exe = binary
        p = j.plan("--from-index",indices[version])
        j.call("run",p)
        r = j.report(p)
        assert r["summary"]["reused_index"]==indices[version]
        verify(r,j.files(p,r),want,ids,spans)
    print("XF03i upgrade", "35",CURRENT_XFS,len(small),len(truth),flush=True)


def check(exe,prior,root,mode):
    create(root,mode)
    image = root/"image"
    unit,sector,*_ = headers(image)
    assert unit==(1024 if mode=="xbma1k" else 4096) and sector==(4096 if mode=="xbma4k" else 512)
    source = entries(92 if unit==1024 else 32)
    truth,ids = sources(root,entries=source)
    pages,spans = {},{}
    for name in ("values","sibling"):
        pages[name],part = layout(image,unit,ids[name],source[name])
        spans.update(part)
    doc = spec(root,None)
    selected = ids["values"]
    small = {k:v for k,v in truth.items() if k[0]==ids["other"]}
    second = {k:v for k,v in truth.items() if k[0]!=selected}

    def run(want, variant=doc, *, binary=exe, lost=None, pieces=False):
        flags = ("--allow-partial",) if pieces else ()
        r,data = trial(binary,root,variant,*ARGS,*flags)
        verify(r,data,want,ids,spans,lost,pieces)
        return r

    if prior:
        run(small,binary=prior)
        print("XF03i prior", mode,len(small),sum(map(len,small.values())),flush=True)
    plain = run(truth)
    print("XF03i values",mode,unit,sector,sum(map(len,pages.values())),len(truth),
          sum(map(len,truth.values())),sum(map(len,spans.values())),flush=True)
    report,data = trial(exe,root,doc,"--include-live")
    assert {b"values",b"sibling",b"independent file"}<=set(data)
    assert not any(x["file"]["key"].get("stream") for x in report["candidates"])
    broken = spec(root,None)
    for pos,_ in pages["values"]:
        broken["members"][0]["gaps"] = [dict(offset=pos+72,length=1)]
        run(second,broken,pieces=True)
    target = (selected,"xattr.user.block-000")
    segment = spans[target][1]
    broken["members"][0]["gaps"] = [dict(offset=segment[2]+11,length=1)]
    run(truth,broken,lost=(target,segment))
    run(truth,broken,lost=(target,segment),pieces=True)
    print("XF03i gaps",mode,len(pages["values"]),len(second),segment[1],4901-segment[1],flush=True)
    if mode=="xbma":
        if prior:
            upgrade(exe,prior,root,doc,truth,ids,spans,small)
        tree = Map(root)
        at = pages["values"][0][0]//unit
        row, = [v for v in tree.rows if v[0]<=at<v[0]+v[1] and v[2]==selected and v[3]==ATTR|TREE]
        start,count,owner,flag = row
        assert count==1
        for add in ([],[(start,count,ids["other"],flag)],[(start,count,owner,TREE)]):
            with tree.edit(add,row):
                run(second,pieces=True)
        run(truth)
        print("XF03i ownership",3,len(second),len(truth),flush=True)
    if mode=="xbma1k":
        if worker:=os.getenv("DRE_RESTART_TEST"):
            batches(exe,worker,root,doc,truth,ids,spans,plain)
        changes = [(0,64,1,False),(0,3),(0,5),(0,7,128),(0,15),(0,23),(1,15),(1,23),
                   (0,31),(0,40),(0,63),(0,68),(0,76),(0,72,128),(1,76),(1,87)]
        for i,offset,*args in changes:
            with edit(image,*pages["values"][i],offset,*args,checksum=64):
                run(second,pieces=True)
        run(truth)
        print("XF03i isolated",len(changes),len(second),len(truth),flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for mode in ("xbma","xbma1k","xbma4k"):
        with TemporaryDirectory() as tmp:
            check(exe,prior,Path(tmp),mode)

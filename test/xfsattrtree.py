"""XF03h. Compare multi-leaf user attributes to independent values on V5 XFS."""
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
from xfsdevices import CURRENT_XFS, create, listing, require_lab, spec, trial
from xfsrefcount import headers, read_at


def expected(mode):
    values = {b"remote":shake_256(b"remote").digest(8903), b"empty":b""}
    for i in range(310 if mode=="xnodedeep1k" else 68):
        name = ("key-%04d"%i).encode()
        values[name] = shake_256(name).digest(342+i%11)
    return {"values":values, "other":{b"note":b"independent"}}


def layout(path, num, unit, original):
    # Read the attribute extents with xfs_db after unmount. Check every
    # value on disk against the same bytes read back by the kernel.
    raw = xfs_info(path, "inode "+str(num), "p core.aformat a")
    assert "core.aformat = 2 (extents)" in raw, raw[:280]
    pages, leaves, nodes, runs, remote = {}, [], [], {}, {}
    for row in re.findall(r"^\d+:\[(\d+),(\d+),(\d+),0\]",raw,re.M):
        logical,first,count = map(int,row)
        for i in range(count):
            pos = (first+i)*unit
            assert logical+i not in pages
            pages[logical+i] = (pos,read_at(path,pos,unit))
    assert len({v[0] for v in pages.values()})==len(pages)
    for index,(pos,page) in pages.items():
        if page[:4]==b"XARM":
            continue
        if page[8:10]==b"\x3e\xbe":
            nodes.append(index)
            continue
        assert page[8:10]==b"\x3b\xee"
        leaves.append(index)
        count, = struct.unpack_from(">H",page,56)
        for j in range(80,80+count*8,8):
            offset,flag = struct.unpack_from(">HB",page,j+4)
            if flag==1:
                size,n = struct.unpack_from(">HB",page,offset)
                name = bytes(page[offset+3:offset+3+n])
                start = offset+3+n
                assert page[start:start+size]==original[name]
                blocks = [(0,size,pos+start)] if size else []
            else:
                assert flag==0
                base,size,n = struct.unpack_from(">IIB",page,offset)
                name = bytes(page[offset+9:offset+9+n])
                assert name==b"remote"
                blocks = []
                for off in range(0,size,unit-56):
                    where,data = pages[base+len(blocks)]
                    chunk = original[name][off:off+unit-56]
                    assert data[:4]==b"XARM" and struct.unpack_from(">II",data,4)==(off,len(chunk))
                    assert data[56:56+len(chunk)]==chunk
                    blocks.append((off,len(chunk),where+56))
                remote[name] = blocks
            assert size==len(original[name]) and name not in runs
            runs[name] = blocks
    assert set(runs)==set(original) and set(remote)=={b"remote"}
    assert len(nodes)+len(leaves)+len(remote[b"remote"])==len(pages) and nodes[0]==0 and len(leaves)>2
    return pages,nodes,leaves,runs


def verify(report, data, want, num, spans, lost=None, pieces=False):
    targets = {}
    for c in report["candidates"]:
        obj = c["file"]
        k = obj["key"]
        pair = (int(k["object"]),k["stream"])
        assert c["id"] not in targets and pair in want and obj["status"]=="live" and k["generation"]
        assert obj["size"]==len(want[pair])
        targets[c["id"]] = pair
        assert {x["path"] for x in obj["links"] if x["proven"]}=={"d/"+("values" if pair[0]==num else "other")}
        if pair[0]!=num:
            continue
        name = pair[1].removeprefix("xattr.user.").encode()
        assert any("attribute tree levels" in e["reason"] for e in c["evidence"] if e["check"]=="XFS user attribute")
        partial = lost and name==b"remote"
        assert c["grade"]==("partial" if partial else "mapped")
        if partial:
            assert c["readable"]==len(want[pair])-lost[1]
        for run,span in zip(obj.get("runs") or [],spans[name],strict=True):
            off,n,pos = span
            assert (run["offset"],run["length"])==(off,n)
            if span==lost:
                assert run["state"]=="missing" and not run.get("member") and not run.get("physical")
            else:
                assert run["state"]=="data" and run["physical"]==pos and run["member"]=="data"
    assert set(targets.values())==set(want) and len(targets)==len(want), (len(targets),len(want))
    seen = defaultdict(list)
    for r,b in zip(report["receipts"],data,strict=True):
        pair = targets[r["candidate_id"]]
        off = r["logical"]["offset"]
        assert r["logical"]["length"]==len(b) and b==want[pair][off:off+len(b)]
        assert r["verified"] and r["sha256"]==sha256(b).hexdigest()
        assert r["file"].endswith(".part")==bool(lost and pair[1]=="xattr.user.remote")
        seen[pair].append((off,len(b)))
    for pair,value in want.items():
        expected_ranges = [(0,len(value))]
        if lost and pair[1]=="xattr.user.remote":
            expected_ranges = [s[:2] for s in spans[b"remote"] if s!=lost] if pieces else []
        assert sorted(seen[pair])==expected_ranges
    return sum(map(len,data))


def upgrade(exe, prior, root, doc, truth, small, num, runs):
    j = Job(exe, None, root/"upgrade", doc, JOBS)
    plans,indices = {},{}
    versions = ((prior,"34",small),(exe,CURRENT_XFS,truth))
    for binary,version,values in versions:
        j.exe = binary
        p = j.plan("--list-only","--save-index")
        j.call("run",p)
        r = j.report(p)
        assert r["filesystems"][0]["driver"]==dict(name="xfs",version=version)
        assert len(r["candidates"])==len(values) and not list(j.out.iterdir())
        plans[version] = p
        indices[version] = r["summary"]["index_id"]
    assert len(set(indices.values()))==2 and len({x["id"] for x in plans.values()})==2
    for binary,other in ((prior,CURRENT_XFS),(exe,"34")):
        j.exe = binary
        j.call("resume",plans[other],fail=True)
        j.call("run",j.plan("--from-index",indices[other]),fail=True)
        assert not list(j.out.iterdir())
    for binary,version,values in versions:
        j.exe = binary
        p = j.plan("--from-index",indices[version])
        j.call("run",p)
        r = j.report(p)
        assert r["summary"]["reused_index"]==indices[version]
        verify(r,j.files(p,r),values,num,runs)
    print("XF03h upgrade", "34", CURRENT_XFS, len(small), len(truth), flush=True)


def restart(exe, worker, root, doc, truth, num, runs, plain):
    for i,event in enumerate(("filesystem-batch","filesystem-batch","intent","published")):
        j = Job(exe,worker,root/("stop-"+str(i)),doc,JOBS)
        plan = j.plan()
        stopped = j.stop(plan,event,second=i==1)
        if event=="filesystem-batch":
            count = len(stopped["candidates"])
            assert count==128*(i+1) and stopped["filesystems"][0]["cursor"]&0xffff==count
        j.call("resume",plan)
        report = j.report(plan)
        assert report["candidates"]==plain["candidates"]
        verify(report,j.files(plan,report),truth,num,runs)
        saved = snapshot(j.output(plan))
        j.call("resume",plan)
        assert snapshot(j.output(plan))==saved
    print("XF03h restart",4,8,flush=True)


def check(exe, prior, root, mode):
    create(root,mode)
    path = root/"image"
    doc = spec(root,None)
    unit,sector,*_ = headers(path)
    assert unit==(1024 if mode.endswith("1k") else 4096)
    assert sector==(4096 if mode=="xnode4k" else 512)
    original = expected(mode)
    truth,ids = sources(root,entries=original)
    num = ids["values"]
    small = {(ids["other"],"xattr.user.note"):b"independent"}
    pages,nodes,leaves,runs = layout(path,num,unit,original["values"])
    depth, = struct.unpack_from(">H",pages[0][1],58)
    assert depth==(2 if mode=="xnodedeep1k" else 1)
    total = sum(map(len,truth.values()))

    def run(want, variant=doc, *, binary=exe, lost=None, pieces=False):
        flags = ("--allow-partial",) if pieces else ()
        r,data = trial(binary,root,variant,*ARGS,*flags)
        n = verify(r,data,want,num,runs,lost,pieces)
        assert n==sum(map(len,want.values()))-(0 if not lost else lost[1] if pieces else 8903)
        return r

    if prior:
        run(small,binary=prior)
        print("XF03h prior",mode,1,11,flush=True)
    plain = run(truth)
    print("XF03h values",mode,unit,sector,depth,len(nodes),len(leaves),len(truth),total,flush=True)
    r,ordinary = trial(exe,root,doc,"--include-live")
    assert not any(c["file"]["key"].get("stream") for c in r["candidates"])
    assert {b"actual file",b"independent file"}<=set(ordinary)
    listing(exe,root,doc,"--method","user-xattr",invalid=True)
    damaged = spec(root,None)
    middle = runs[b"remote"][1]
    damaged["members"][0]["gaps"] = [dict(offset=middle[2]+1,length=1)]
    run(truth,damaged,lost=middle)
    run(truth,damaged,lost=middle,pieces=True)
    for key in [*nodes,leaves[-1]]:
        damaged["members"][0]["gaps"] = [dict(offset=pages[key][0]+64,length=1)]
        run(small,damaged,pieces=True)
    print("XF03h gaps",mode,len(nodes)+1,middle[1],8903-middle[1],flush=True)
    if mode=="xnode":
        if prior:
            upgrade(exe,prior,root,doc,truth,small,num,runs)
    if depth==2:
        if worker:=os.getenv("DRE_RESTART_TEST"):
            restart(exe,worker,root,doc,truth,num,runs,plain)
        changes = [(0,12,1,False),(0,3),(0,7),(0,9),(0,11),(0,23),(0,33),
                   (0,55),(0,57,255),(0,59),(0,60),(0,66),(0,70),
                   (nodes[1],3),(nodes[-1],7),(nodes[2],59),(nodes[1],67),
                   (nodes[1],68),(leaves[0],3),(leaves[-1],7),(leaves[-1],80)]
        for key,offset,*args in changes:
            with edit(path,*pages[key],offset,*args):
                run(small,pieces=True)
        run(truth)
        print("XF03h isolated",len(changes),len(truth),flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    previous = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for mode in ("xnode","xnode1k","xnode4k","xnodedeep1k"):
        with TemporaryDirectory() as temp:
            check(exe,previous,Path(temp),mode)

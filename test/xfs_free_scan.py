"""FC07a.10. XFS free-space search with ordinary file claims."""
import os
from pathlib import Path
import re
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record
from ext4 import kernel_image
from file_free_scan import document, options, scoped, restart_file_scan, verify_file_scan
from freecarves import xfs_files, capture
from lucene import make
from restart import Job, snapshot
from xfsdevices import CURRENT_XFS, require_lab, create, write_at
from xfsrefcount import headers, read_at, reseal, inspect, originals, by_tree, MODES

TAG = "FC07a.10"
FULL = options("xfs")
FAST = scoped("xfs")


def encoded(i):
    return make(b"Lucene90CompoundData",i,bytes([i])*71)


def spaces(path):
    unit, sec, per, _, _, _ = headers(path)
    output = capture(["xfs_db","-r","-c","freesp -d",path])
    reserved = set()
    counted = 0
    for g in range(struct.unpack(">I",read_at(path,88,4))[0]):
        pos = g*unit*per
        first,_,count,free = struct.unpack_from(">IIII",read_at(path,pos+sec,sec),40)
        agfl = read_at(path,pos+3*sec,sec)
        assert agfl[:4]==b"XAFL"
        for j in range(count):
            at = 36+4*((first+j)%((sec-36)//4))
            block = struct.unpack_from(">I",agfl,at)[0]
            reserved.add((g,block))
        counted += free
    lines = output.splitlines()
    assert lines[0].split()==["agno","agbno","len"]
    total = 0
    places = {}
    for line in lines[1:]:
        if line.lstrip().startswith("from"):
            break
        g,b,n = map(int,line.split())
        if (g,b) in reserved:
            assert n==1
            reserved.remove((g,b))
            continue
        total += n*unit
        if n>=5:
            places[g] = (g*per+b+n-3)*unit
    else:
        raise AssertionError("incomplete freesp")
    assert not reserved and total==counted*unit
    return total, places, per*unit


def previous(exe,prior,root,doc,hits):
    old = Job(prior,None,root/"old",doc,FULL)
    op = old.plan()
    assert op["filesystems"]==[dict(name="xfs",version="64")]
    cli(exe,"run","--plan",old.root/(op["id"]+".json"),"--approve",op["id"],fail=True)
    assert not snapshot(old.work) and not snapshot(old.out)
    old.call("run",op)
    before = verify_file_scan(old,op,hits,[],ordinary=True,partial=True)
    j = Job(exe,None,root/"new",doc,FAST)
    p = j.plan()
    cli(prior,"run","--plan",j.root/(p["id"]+".json"),"--approve",p["id"],fail=True)
    cli(prior,"plan","--storage",j.spec,"--work",j.work,"--report-only",*FAST,fail=True)
    assert not snapshot(j.work) and not snapshot(j.out)
    return before


def limits(exe,root,doc,hits,full,fast):
    cap = 1_000_000_000
    assert fast["read_bytes"]<cap<full["read_bytes"]
    for name,opts in (("ordinary",FULL),("bounded",FAST)):
        j = Job(exe,None,root/name,doc,opts+("--max-read",cap))
        p = j.plan()
        j.call("run",p,fail=opts==FULL)
        if opts==FULL:
            r = j.report(p)
            assert r["summary"]["status"]=="budget_exhausted"
            assert not r.get("receipts") and not snapshot(j.out)
        else:
            z = verify_file_scan(j,p,hits,[],partial=True)
            assert z["read_bytes"]==fast["read_bytes"] and z["free_scan"]==fast["free_scan"]


def check(exe,worker,root,prior):
    live, loose = record(), encoded(2)
    raw, mapped, free = xfs_files({"kept":live})
    size = len(raw)
    path = root/"volume"
    raw[free+31:free+31+len(loose)] = loose
    raw.extend(bytes(1001))
    tail = encoded(3)
    raw[size+13:size+13+len(tail)] = tail
    path.write_bytes(raw)
    path.chmod(0o400)
    original = digest(raw)
    del raw
    doc = document(path)
    hits = {free+31:(loose,"free")}
    extra = {mapped["kept"]:(live,"used"), size+13:(tail,"unknown")}
    total,places,stride = spaces(path)
    assert size==stride*4 and free//stride==3 and 3 in places
    results = {}
    for mode,args,body in (("full",FULL,[]), ("fast",FAST,[]),
                           ("report",FAST,[]), ("live",FAST+("--include-live",),[live])):
        j = Job(exe,None,root/mode,doc,args)
        p = j.plan(*(["--report-only"] if mode=="report" else []))
        assert p["filesystems"] == [dict(name="xfs",version=CURRENT_XFS)]
        j.call("run",p)
        all_hits = {**hits,**extra} if mode=="full" else hits
        s = verify_file_scan(j,p,all_hits,body,ordinary=mode=="full",report=mode=="report",partial=True)
        results[mode] = s
        assert s["withheld"]==(2 if mode=="full" else 0)
    z = results["fast"]["free_scan"]
    assert z["unknown_bytes"]==1001 and z["length"]==path.stat().st_size
    assert z["free_bytes"]==total and z["initial_read_bytes"]==z["length"]
    assert z["free_runs"]==5 and z["map_read_bytes"]>0
    assert z["occupied_bytes"]==size-total
    assert all(results[k]["free_scan"]==z for k in ("report","live"))
    assert 0<=z["search_read_bytes"]-total<=4096
    guard = Job(exe,None,root/"method",doc,FAST)
    for name in ("current","journal","backup","v4","standard","physical-search"):
        cli(exe,"plan","--work",guard.work,"--storage",guard.spec,"--report-only",*FAST,"--method",name,fail=True)
    assert not snapshot(guard.work)
    if prior:
        before = previous(exe,prior,root,doc,{**hits,**extra})
        for k in ("read_bytes","status","delivered","written","candidates","withheld"):
            assert before[k]==results["full"][k]
        print("XFS prior default",before["read_bytes"])
    print("XFS scope reads",results["full"]["read_bytes"],results["fast"]["read_bytes"],total,z["search_read_bytes"])
    limits(exe,root,doc,hits,results["full"],results["fast"])
    print(TAG,"budget",1000000000,results["fast"]["delivered"],results["fast"]["written"])
    mismatch = Job(exe,None,root/"mismatch",document(path,(0,1)),FAST)
    plan = mismatch.plan()
    mismatch.call("run",plan,fail=True)
    assert not snapshot(mismatch.out)
    print(TAG,"volume",len(hits),len(extra),z["unknown_bytes"],6)
    n = restart_file_scan(exe,worker,root,path,"xfs",hits,[],z,partial=True)
    print(TAG,"restart",4,513,n,2)
    assert digest(path.read_bytes()) == original


def deleted(exe, root):
    raw = bytearray(kernel_image("xfs-join"))
    body = record()
    at = raw.index(body)
    extra = at+len(body)+4
    tail = encoded(4)
    assert not any(raw[extra:extra+len(tail)])
    raw[extra:extra+len(tail)] = tail
    path = root/"volume"
    path.write_bytes(raw)
    path.chmod(0o400)
    hits = {at:(body,"claimed"),extra:(tail,"claimed")}
    for name,args in (("ordinary",FULL),("bounded",FAST)):
        j = Job(exe,None,root/name,document(path),args+("--check-stream","lucene"))
        p = j.plan()
        for action in ("run","resume"):
            j.call(action,p)
            s = verify_file_scan(j,p,hits,[body],ordinary=args==FULL)
            c, = [c for c in j.report(p)["candidates"] if c.get("file")]
            assert c["file"]["status"]=="deleted" and c["region"]["length"]==len(body)
            assert s["stream_records"]==1 and s["withheld"]==2
    assert path.read_bytes()==raw
    print(TAG,"deleted",len(hits),s["delivered"],s["written"])


def shared(exe,root,mode):
    create(root,mode)
    path = root/"image"
    doc = document(path)
    unit,sec,per,tree,depth,pages = headers(path)
    total,places,stride = spaces(path)
    owners,truth = originals(root,unit,MODES[mode])
    shared = {p:len(v) for p,v in owners.items() if len(v)>1}
    assert by_tree(path,unit,depth,pages)==shared
    assert stride==unit*per
    a,b = places[0],places[1]
    hits = {}
    for i,pos in enumerate((a,b)):
        value = encoded(5+i)
        assert not any(read_at(path,pos,len(value)))
        write_at(path,pos,value)
        hits[pos] = (value,"free")
    j = Job(exe,None,root/"baseline",doc,FAST+("--include-live",))
    p = j.plan()
    j.call("run",p)
    s = verify_file_scan(j,p,hits,list(truth.values()))
    z = s["free_scan"]
    assert z["free_bytes"]==total and z["unknown_bytes"]==0 and s["delivered"]==5
    print(TAG,"shared",mode,unit,sec,depth,len(shared),s["delivered"])
    if mode=="ref1k":
        return
    head = read_at(path,sec,sec)
    gaps = [sec+3,2*sec+1,3*sec+2,tree*unit+57]
    if mode=="refdeep":
        reverse = struct.unpack_from(">I",head,24)[0]
        assert read_at(path,reverse*unit,4)==b"RMB3"
        gaps.append(reverse*unit+51)
    # A bad group cannot authorize a signature. Unaffected candidates
    # still need complete file ownership, including across other groups.
    for i,pos in enumerate(gaps):
        j = Job(exe,None,root/("gap-"+str(i)),document(path,(pos,1)),FAST)
        p = j.plan()
        j.call("run",p)
        s = verify_file_scan(j,p,{b:(hits[b][0],"unknown")},[],partial=True)
        z = s["free_scan"]
        assert z["unknown_bytes"]==stride and z["free_bytes"]<total
        assert s["gaps"]==[dict(offset=pos,length=1)]
        assert s["withheld"]==1 and not s["delivered"] and not snapshot(j.out)
    print(TAG,"group",mode,len(gaps),s["withheld"],s["delivered"])
    if mode!="refsmall":
        return

    # Same synthetic contradiction as the detailed refcount tests.
    assert depth==1
    saved = read_at(path,tree*unit,unit)
    page = bytearray(saved)
    last = 56+12*(struct.unpack_from(">H",page,6)[0]-1)
    struct.pack_into(">III",page,last,a//unit,1,2)
    reseal(page)
    try:
        write_at(path,tree*unit,page)
        result = inspect(exe,root,doc,a,unit)
        assert result["conflict_bytes"]==unit and {r["kind"] for r in result["evidence"]}=={"free","shared"}
        j = Job(exe,None,root/"conflict",doc,FAST)
        p = j.plan()
        for action in ("run","resume"):
            j.call(action,p)
            s = verify_file_scan(j,p,{b:(hits[b][0],"unknown")},[],partial=True)
            z = s["free_scan"]
            assert z["unknown_bytes"]==unit and z["free_bytes"]==total-unit
            assert s["withheld"]==1 and not s["delivered"] and not snapshot(j.out)
        print(TAG,"conflict",result["conflict_bytes"],z["unknown_bytes"],s["delivered"])
    finally:
        write_at(path,tree*unit,saved)
    assert inspect(exe,root,doc,a,unit)["free_bytes"]==unit


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    with TemporaryDirectory() as d:
        check(exe,worker,Path(d),prior)
    with TemporaryDirectory() as d:
        deleted(exe,Path(d))
    for mode in ("refsmall","refdeep","ref1k"):
        with TemporaryDirectory() as d:
            shared(exe,Path(d),mode)

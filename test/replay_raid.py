"""Recover a historical view from two separate LVs on one degraded MD PV."""
import os
import subprocess
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from external_replay import NAMES, entries, check, erase, originals
from extjournal import LOG, SIZE, truth
from lvm import M, PE, START, group, volume as logical, pv, stripe
from md import START as MD
from mdread import graph
from parity import encode
from replay_device import LIST, frames, pair
from replay_point import at
from restart import Job, compare, snapshot
from siblings import DEV, attach, stack
from stack_support import placement
from storage import storage_job
from xfsdevices import require_lab

ARGS = ("--driver","ext4")
CHUNK = 4096
BS = 4096


def striped(root, volume, level, layout, absent, gaps=None, unit=CHUNK, **extra):
    parts = encode(volume, level, layout, level-2, unit)
    md = graph(root,parts,DEV,absent=absent,holes=gaps,level=level,layout=layout,
               unit=unit,span=len(parts[0])+2*M,**extra)
    return attach(md,["array"])


def source(x,y):
    with TemporaryDirectory() as name:
        root = Path(name).resolve()
        stack(root,x,y,mirror=False)
        return (root/"pv").read_bytes()

def provenance(r, spec, level, layout, absent):
    lvs = r["lvm_assemblies"]
    assert [x["lv"] for x in lvs]==["source","archive"]
    assert lvs[0]["inventory_digest"]==lvs[1]["inventory_digest"] and lvs[0]["group"]==lvs[1]["group"]
    assert lvs[0]["lv_id"]!=lvs[1]["lv_id"]
    md, = r["assemblies"]
    assert md["level"]==level and md["view"]=="array"
    missing = set(absent)
    methods = set()
    for item in r["candidates"]:
        at = 0
        for x in item["content"]:
            a,n = x["offset"],x["length"]
            assert a==at and n>0
            at += n
            if x["state"]=="known_zero":
                continue
            b, = [q for q in item["file"]["runs"] if q["offset"]<=a<q["offset"]+q["length"]]
            assert b["member"]=="wal" and a+n<=b["offset"]+b["length"]
            absolute = START+SIZE+b["physical"]+a-b["offset"]
            row,slot,p,q,physical,data = placement(level,layout,CHUNK,absolute)
            assert n<=CHUNK-absolute%CHUNK
            if slot not in missing:
                assert x["state"]=="data" and x["physical"]==physical
                assert x["source_id"]=="leaf"+str(slot) and "derivation" not in x
                methods.add("direct")
                continue
            assert x["state"]=="rebuilt" and not x.get("source_id")
            d = x["derivation"]
            assert d["view"]=="array" and d["stripe"]==dict(number=row,logical=absolute,
                                                           data_columns=2,chunk=CHUNK)
            expect = "raid-pq" if set(data)<=missing else "raid-q" if p in missing else "raid-p"
            assert d["method"]==expect
            methods.add(expect)
            assert [v["slot"] for v in d["inputs"]]==list(range(level-2))
            for k,ref in enumerate(d["inputs"]):
                label = "target" if k==slot else "p" if k==p else "q" if k==q else "data"
                assert ref["role"]==label
                if k in missing:
                    assert ref["state"]=="missing" and not ref.get("source_id")
                else:
                    assert ref["source_id"]=="leaf"+str(k) and ref["physical"]==physical
                    assert ref["state"]=="data"
        assert at==item["file"]["size"]
    return methods


def refused(j, p, expect=None):
    path = j.root/(p["id"]+".json")
    test = subprocess.run([j.exe,"run","--plan",path,"--approve",p["id"]],
                          capture_output=True,timeout=90)
    assert test.returncode==1 and not snapshot(j.out), (test.returncode,test.stderr[-200:])
    if expect:
        assert expect in test.stderr,test.stderr[-256:]


def positive(exe,old,v,y,w,ids,points):
    methods = set()
    cases = [(5,0,[]),(5,0,[0]),(5,2,[1]),(6,0,[]),(6,0,[0,1]),
             (6,2,[0,1]),(6,10,[0,1])]
    count = total = 0
    for level,layout,absent in cases:
        with TemporaryDirectory() as name:
            root = Path(name).resolve()
            spec = striped(root,v,level,layout,absent)
            j = Job(exe,None,root/"current",spec,ARGS)
            p = j.plan(*at(points[3]))
            assert "+lvm-siblings/1" in p["algorithm"] and "+lvm-md-rows/1" in p["algorithm"]
            if old:
                earlier = Job(old,None,root/"earlier",spec,ARGS)
                prev = earlier.plan(*at(points[3]))
                assert "+lvm-md-rows/1" not in prev["algorithm"]
                refused(earlier,prev,b"grant does not match plan")
                earlier.exe=exe
                refused(earlier,prev)
                j.exe=old
                refused(j,p)
                j.exe=exe
            query = j.plan(*LIST)
            j.call("run",query)
            assert j.report(query)["filesystems"][0]["replay_window"]==w
            selected = (points[2],points[3])
            for n,seq in enumerate(selected,2):
                p = j.plan(*at(seq))
                j.call("run",p)
                r = j.report(p)
                files = j.files(p,r)
                check(r,files,seq,NAMES[:n],ids,y,direct=False)
                methods.update(provenance(r,spec,level,layout,absent))
                count += len(files)
                total += sum(map(len,files))
            j.call("resume",p)
            compare(j.report(p),r)
    assert methods=={"direct","raid-p","raid-q","raid-pq"} and count==35 and total==442106
    print("IT02c deliveries",len(cases),count,total,"direct P Q PQ")
    if old:
        print("IT02 baseline 7 failed executions 14 cross-version denials")


def split_volume(img,y,first=1,second=1):
    with TemporaryDirectory() as name:
        root = Path(name).resolve()
        lv = [logical("source",[stripe(0,SIZE//PE,[("pv0",first)])]),
              logical("archive",[stripe(0,LOG//PE,[("pv0",SIZE//PE+second)])])]
        path = pv(root,"pv",0,group(count=1,lvs=lv,dev=DEV),dev=DEV)
        path.chmod(0o600)
        with path.open("r+b") as f:
            f.seek(START+first*PE)
            f.write(img)
            f.seek(START+SIZE+second*PE)
            f.write(y)
        return path.read_bytes()


def controls(exe,img,y,w,ids,points,v):
    # Both address ranges move by a single 64 KiB extent. They are
    # logically disjoint but would share parity in a 128 KiB row.
    with TemporaryDirectory() as name:
        root = Path(name).resolve()
        moved = split_volume(img,y)
        spec = striped(root,moved,6,2,[0,1],unit=PE)
        j = Job(exe,None,root/"split",spec,ARGS)
        refused(j,j.plan(*at(points[3])),b"splits a parity row")
    with TemporaryDirectory() as name:
        root = Path(name).resolve()
        spec = striped(root,moved,6,2,[0,1],unit=PE//2)
        r,b = storage_job(exe,root,spec,[*ARGS,*at(points[3])])
        check(r,b,points[3],NAMES,ids,y,direct=False)
    with TemporaryDirectory() as name:
        root = Path(name).resolve()
        # Test actual byte overlap even with small aligned RAID rows.
        malformed = split_volume(img,y,first=0,second=-1)
        spec = striped(root,malformed,5,2,[1])
        j = Job(exe,None,root/"overlap",spec,ARGS)
        refused(j,j.plan(*at(points[3])))
    for kwargs in (dict(clean=False),dict(params={0:dict(events=36)})):
        with TemporaryDirectory() as name:
            root = Path(name).resolve()
            spec = striped(root,v,5,2,[],**kwargs)
            j = Job(exe,None,root/"unstable",spec,ARGS)
            refused(j,j.plan(*at(points[3])))
    print("IT02c controls shared row rejected smaller row accepted overlap dirty stale rejected")

def faults(exe,v,y,w,ids,points,places):
    # A damaged contributor under the log and one under the replaced
    # file's old home are not interchangeable. Only the former is needed.
    payload, = [n for _,_,a,n in entries(BS,y,w) if a==places["alpha"][0]//BS]
    for level,layout in ((5,2),(6,2)):
        for name,absolute in (("log",START+SIZE+payload*BS+71),
                               ("data",START+places["alpha"][0]+71),
                               ("control",START+SIZE+(w["ring_start"]-1)*BS+15)):
            _,target,p,q,physical,data = placement(level,layout,CHUNK,absolute)
            absent = [target] if level==5 else data[:]
            gaps = {p:[(physical-MD,73)]}
            with TemporaryDirectory() as temp:
                root = Path(temp).resolve()
                spec = striped(root,v,level,layout,absent,gaps)
                j = Job(exe,None,root/"fault",spec,ARGS)
                plan = j.plan(*at(points[3]),"--allow-partial")
                j.call("run",plan)
                r = j.report(plan)
                bodies = j.files(plan,r)
                if name=="data":
                    check(r,bodies,points[3],NAMES,ids,y,direct=False)
                else:
                    assert not bodies and not r.get("candidates"),(name,r["filesystems"])
                    assert r["filesystems"][0]["status"]=="partial"
        print("IT02c missing",level,"2 log failures 1 unrelated data gap 3 verified")

def main(exe,old=None):
    require_lab()
    x,prior,z,y=pair(BS)
    w=frames(y,BS)
    ids,places,points=originals(BS,x,y,w)
    img=erase(z,BS,places)
    v=source(img,y)
    positive(exe,old,v,y,w,ids,points)
    controls(exe,img,y,w,ids,points,v)
    faults(exe,v,y,w,ids,points,places)


if __name__=="__main__":
    main(*sys.argv[1:])

"""Interrupted 1.x recovery and reshape. All data is synthetic."""
from pathlib import Path
import hashlib
import os
import sys
import tempfile

from acceptance import record
from md import START, disk, examine
from mdread import graph, rejected
from mdten import compare
from parity import encode
from storage import storage_job

K = 1024


def recovering(exe):
    target = record()
    ref = bytearray(hashlib.shake_256(b"current").digest(32*K))
    ref[6*K:6*K+len(target)] = target
    checkpoint = 8*K
    wrong = ref[:checkpoint] + bytes([0x37])*(len(ref)-checkpoint)
    for kind in ("joined","overlap","alone","bitmap","stale","invalid"):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            member = dict(flags=2, recovery=checkpoint)
            holes = {0:[(7*K, K)]}
            absent = []
            if kind=="overlap":
                holes = {0:[(7*K, 2*K)]}
            if kind=="alone":
                absent = [0]
            if kind=="bitmap":
                member["flags"] |= 128
            if kind=="stale":
                member["events"] = 34
            if kind=="invalid":
                member["recovery"] = len(ref)+512
            g = graph(root,[ref,wrong],len(ref),level=1,layout=0,unit=0,absent=absent,
                      params={1:member}, holes=holes)
            r,out = storage_job(exe,root,g,["--driver","lucene","--allow-partial","--window",911])
            assert r["coverage"]["conflict"] == 0
            lost = [] if kind=="joined" else [(7*K,8*K)]
            if kind=="overlap":
                lost = [(8*K,9*K)]
            if kind=="alone":
                lost = [(8*K,len(ref))]
            compare(root,r,ref,lost)
            if not lost:
                assert out == [target]
            else:
                assert out != [target]
                for rec,data in zip(r.get("receipts") or [],out):
                    pos=rec["logical"]["offset"]
                    assert target[pos:pos+len(data)] == data
    print("MD interrupted recovery prefix, current, overlapping, sole, bitmap, stale and invalid cases passed",flush=True)


def reshape(exe,mode,level,review=None):
    # Primary reference parameterized by independent pre/post encoders.
    parity = level-4
    old_n = parity + (3 if mode=="shrink" else 2)
    new_n = parity + (3 if mode=="grow" else 2)
    width = max(old_n,new_n)
    backward = mode in ("back","shrink")
    component = 96*K
    size = component*(min(old_n,new_n)-parity)
    start = 48*K
    target = record()
    data = bytearray(hashlib.shake_256(("previous-"+mode).encode()).digest(3*component))
    data[start-K:start-K+len(target)] = target
    old = encode(data[:component*(old_n-parity)],level,0,old_n,4*K)
    new = encode(data[:component*(new_n-parity)],level,3,new_n,8*K)
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        members=[]
        for slot in range(width):
            if mode=="missing-slot" and slot==1:
                continue
            shift = (128*K+slot*8*K)*(1 if backward else -1)
            if mode in ("grow","shrink","inplace"):
                shift = 0
            if mode=="collision":
                shift = 8*K
            if mode=="metadata":
                shift = -START
            position = start//512
            if mode=="uncertain" and slot==1:
                position += 24*K//512
            if mode=="mid-stripe":
                position += 1
            if mode=="absent-position":
                position = 2**64-1
            if mode=="too-large":
                position = (size+512)//512
            flags = 4 | (64 if shift else 0) | (32 if backward and old_n==new_n else 0)
            change = (level,position,new_n-old_n,3,8*K,shift)
            if mode=="mixed" and slot==1:
                flags,change=0,None
            if mode=="mismatch" and slot==1:
                change=(level,position,0,2,8*K,shift)
            path=disk(root,"disk"+str(slot),slot,count=new_n,level=level,roles=list(range(width)),
                      layout=0,unit=4*K,flags=flags,data=component,reshape=change)
            path.chmod(0o600)
            with path.open("r+b") as f:
                if slot<old_n:
                    f.seek(START)
                    f.write(old[slot])
                if slot<new_n and mode!="metadata":
                    # Only completed stripes of the new mapping are written.
                    cut = start//(new_n-parity)
                    lo,hi = (cut,component) if backward else (0,cut)
                    f.seek(START+shift+lo)
                    f.write(new[slot][lo:hi])
            path.chmod(0o400)
            members.append(dict(id=path.name,path=str(path)))
        g=dict(members=members,views=[dict(id="volume",kind="md",inputs=[m["id"] for m in members[::-1]])],target="volume")
        if mode in ("mixed","mismatch","absent-position","too-large","collision","metadata"):
            rejected(exe,root,g)
            return
        if mode in ("forward","back","grow","shrink"):
            info = examine(Path(members[0]["path"]))
            assert "Reshape" in info, info[-700:]
        r,out=storage_job(exe,root,g,["--driver","lucene","--allow-partial","--window",613])
        assembly=r["assemblies"][0]
        assert assembly["length"]==size and r["coverage"]["rebuilt"]==0
        lost=[]
        if mode=="uncertain":
            lost=[(start,start+24*K)]
        if mode=="mid-stripe":
            lost=[(start,start+8*K)]
        x,y=("previous","new") if backward else ("new","previous")
        mid = [dict(offset=a,length=b-a,mapping="uncertain") for a,b in lost]
        end = lost[-1][1] if lost else start
        assert assembly["reshape_regions"] == [
            dict(offset=0,length=start,mapping=x),*mid,dict(offset=end,length=size-end,mapping=y)]
        if mode=="missing-slot":
            assert r["coverage"]["missing"]>0
            assert all(e["state"]=="missing" for e in r["coverage"]["evidence"])
            return
        compare(root,r,data[:size],lost)
        if lost:
            assert out!=[target]
            assert all("uncertain" in p["reason"] for p in r["coverage"]["evidence"])
        else:
            assert out==[target],(level,mode,r["summary"])
        if review is not None:
            review(root,r)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Requires isolated non-root remote lab")
    exe=Path(sys.argv[1]).resolve()
    recovering(exe)
    for level in (5,6):
        for case in ("forward","back","grow","shrink","inplace","uncertain","mid-stripe","missing-slot",
                     "mixed","mismatch","absent-position","too-large","collision","metadata"):
            reshape(exe,case,level)
        print("MD RAID%d reshapes, 5 exact, 3 partial and 6 rejected geometries passed"%level,flush=True)

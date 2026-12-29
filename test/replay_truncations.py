"""Use kernel-written internal logs to verify neighboring table slots."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from active import Origin
from extmeta import inode, u16, u32
from journalring import be
from replay_point import ORDER, at, verify, tags, retag
from restart import Job as Restart, compare
from selectfiles import Job
from xfsdevices import require_lab


def marks(src):
    found = {}
    for i,_,target,d in tags(src):
        for name in ORDER:
            pos = inode(src.original,src.ids[name])
            if pos//src.bs!=target:
                continue
            raw = src.pages[d]
            off = pos%src.bs
            if u32(raw,off+100)==u32(src.original,pos+100) and u16(raw,off+26)==1 and u32(raw,off+4)==0:
                found.setdefault(name,be(src.pages[i],8))
    steps = [found[k] for k in ORDER]
    last = be(src.pages[src.head-1],8)
    assert src.sequence<steps[0]<steps[1]<steps[2]<last
    return [steps[0]-1,*steps,last]


def check_empty(src,r,data,n,point,points):
    assert data==[b""]*n
    seen = set()
    for c in r.get("candidates") or []:
        key, = [k for k in ORDER if src.ids[k]==int(c["file"]["key"]["object"])]
        assert key not in seen
        seen.add(key)
        change = points[ORDER.index(key)+1]
        assert c["version"]==f"replay-at-{point:08x}-zero-{change:08x}"
        assert not c.get("content") and not c["file"].get("runs") and not c["file"].get("links")
    assert seen==set(ORDER[:n])
    for entry in r.get("receipts") or []:
        assert entry["verified"] and entry["logical"]["length"]==0 and entry["sha256"]==digest(b"")


def recover(src,exe,old,points):
    with TemporaryDirectory() as name:
        root=Path(name)
        j=Job(exe,root,"ext4",src.image)
        for i,point in enumerate(points):
            n=min(i,3)
            r,b=j.run(*at(point))
            verify(src,point,n,r,b)
            assert all(x["file"]["key"]["object"]!=str(src.ids["unused"]) for x in r.get("candidates") or [])
            if i==4:
                assert r["filesystems"][0]["status"]=="completed"
                assert all(any(v["check"]=="committed slot continuity" and v["result"]=="matched"
                               for v in x["evidence"]) for x in r["candidates"])
                total=sum(map(len,b))
            r,b=j.run(*at(point,"replay-empty"))
            check_empty(src,r,b,n,point,points)
        for k in ORDER:
            value = src.want[k]
            r,b = j.run(*at(points[-1]),"--match-sha256",digest(value))
            assert b==[value]
        assert (root/"source").read_bytes()==src.image
    if old:
        with TemporaryDirectory() as name:
            j=Job(old,Path(name),"ext4",src.image)
            for i,seq in enumerate(points):
                r,b=j.run(*at(seq))
                assert all(body in [src.want[k] for k in ORDER[:min(i,3)]] for body in b)
                if i==4:
                    assert not b and r["filesystems"][0]["status"]=="completed"
                    print("ET05 baseline",src.bs,"0 at last")
    print("ET05f internal",src.bs,"5 points 2 methods 3 hashes",total)


def partial(src,exe,points):
    # Remove one committed block from the now-truncated stream. Neither
    # a later inode table nor the overwritten home copy can stand in.
    bs = src.bs
    missing = src.places["stream"][4]
    img = retag(src,missing,src.places["empty-tail"][0])
    target = src.want["stream"]
    with TemporaryDirectory() as name:
        j = Job(exe,Path(name),"ext4",img)
        args = (*at(points[-1]),"--object",str(src.main))
        r,b = j.run(*args)
        assert not b
        c, = r["candidates"]
        gap, = [q for q in c["file"]["runs"] if q["state"]=="missing"]
        assert gap["offset"]==4*bs and gap["length"]==bs
        r,b = j.run(*args,"--allow-partial")
        ranges = []
        for row,data in zip(r["receipts"],b,strict=True):
            a = row["logical"]["offset"]
            end = a+len(data)
            assert row["verified"] and data==target[a:end] and (end<=4*bs or a>=5*bs)
            ranges.append((a,end))
        cursor = 0
        for a,end in sorted(ranges):
            if cursor==4*bs:
                cursor=5*bs
            assert a==cursor
            cursor=end
        assert cursor==len(target)
        r,b=j.run(*args,"--allow-partial","--match-sha256",digest(target))
        assert not b
    print("ET05f partial",bs,len(target)-bs)


def interruptions(src,exe,points):
    from replay_isolation import addresses, PREFIX, UNIT
    from storage import source_hash, striped

    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    with TemporaryDirectory() as name:
        root = Path(name)
        spec = striped(root,b"!"*PREFIX+src.image+b"?"*(4*UNIT-PREFIX),UNIT,4)
        paths = {m["id"]:Path(m["path"]) for m in spec["members"]}
        before = [source_hash(p) for p in paths.values()]
        window = ("--read",f"{PREFIX}:{len(src.image)}")
        modes = {
            "replay-journal": ("filesystem-batch","validated","writing","published","receipt","index-ready"),
            "replay-empty": ("filesystem-batch","intent","published","receipt","index-ready"),
        }
        for method,stages in modes.items():
            last = points[-1]
            for stage in ("direct",*stages,"index-loaded"):
                j=Restart(exe,worker,root/(method+"-"+stage),spec,("--driver","ext4"))
                opts=(*at(last,method),*window)
                if stage=="index-loaded":
                    listing=j.plan(*opts,"--list-only","--save-index")
                    j.call("run",listing)
                    key=j.report(listing)["summary"]["index_id"]
                    p=j.plan(*opts,"--from-index",key)
                else:
                    p=j.plan(*opts,"--save-index")
                if stage=="direct":
                    j.call("run",p)
                    ref=j.report(p)
                    if method=="replay-journal":
                        verify(src,last,3,ref,j.files(p,ref))
                        assert addresses(ref,paths)==(53282,8231)
                    else:
                        check_empty(src,ref,j.files(p,ref),3,last,points)
                    continue
                j.stop(p,stage)
                saved=j.preserve(p)
                # The previous commit has the same three output sizes.
                # None of its job files, candidate IDs or receipts belong
                # to the interrupted recovery.
                other=j.plan(*at(points[-2],method),*window)
                j.call("run",other)
                copy=j.preserve(other)
                assert saved==j.preserve(p)
                earlier={q["id"] for q in copy[0]["candidates"]}
                assert len(earlier)==3
                for _ in range(2):
                    j.call("resume",p)
                    r=j.report(p)
                    compare(r,ref)
                    assert earlier.isdisjoint(q["id"] for q in r["candidates"])
                    if method=="replay-journal":
                        verify(src,last,3,r,j.files(p,r))
                        assert addresses(r,paths)==(53282,8231)
                    else:
                        check_empty(src,r,j.files(p,r),3,last,points)
                    if stage=="index-loaded":
                        assert r["summary"]["reused_index"]==key
                    else:
                        assert r["summary"]["index_id"].startswith(p["id"]+".")
                    assert j.preserve(other)==copy
            print("ET05f restart",method,len(stages)+1,2*(len(stages)+1))
        assert before==[source_hash(p) for p in paths.values()]


def main(exe,old=None):
    require_lab()
    for bs in (1024,2048,4096):
        src=Origin(bs,"shrink-all")
        points=marks(src)
        recover(src,exe,old,points)
        partial(src,exe,points)
        if bs==4096:
            interruptions(src,exe,points)


if __name__=="__main__":
    main(*sys.argv[1:])

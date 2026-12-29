"""A shared PV, two journal states and explicit resumes in the remote lab."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from external_replay import check, originals, NAMES
from extjournal import SIZE, LOG
from lvm import START
from md import START as MD
from parity import encode
from replay_device import pair, frames, LIST
from replay_point import at
from replay_raid import source, striped, BS, CHUNK, ARGS, provenance
from restart import Job, compare, snapshot
from siblings import stack
from storage import source_hash
from xfsdevices import require_lab

LATEST = ("--method","replay-journal")


def assemble(root, x, y, level):
    if level==1:
        return stack(root,x,y)
    return striped(root,source(x,y),6,2,[0,1])


def fingerprints(spec):
    result = {}
    for m in spec["members"]:
        p = Path(m["path"])
        st = p.stat()
        result[m["id"]] = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, source_hash(p))
    return result


def replace(spec,level,x,y,prior):
    # Update the checked scratch member copies only inside the complete
    # rows owned by the journal LV. Preserve the array headers, PV label,
    # primary LV and the entire surrounding region, as well as mtime.
    offset, length = START+SIZE, LOG
    if level==1:
        now = [y]*2
        older = [prior]*2
    else:
        offset //= 2
        length //= 2
        def lanes(log):
            return [v[offset:offset+length] for v in encode(source(x,log),6,2,4,CHUNK)]
        now,older = lanes(y),lanes(prior)
    before = fingerprints(spec)
    for item in spec["members"]:
        slot = int(item["id"].removeprefix("leaf"))
        path = Path(item["path"])
        data = path.read_bytes()
        start,end = MD+offset, MD+offset+length
        assert data[start:end]==now[slot]
        old = path.stat()
        path.chmod(0o600)
        with path.open("r+b") as f:
            f.seek(start)
            f.write(older[slot])
        path.chmod(0o400)
        os.utime(path,ns=(old.st_atime_ns,old.st_mtime_ns))
        assert path.read_bytes()==data[:start]+older[slot]+data[end:]
    after = fingerprints(spec)
    assert before!=after
    assert all(before[key][:4]==after[key][:4] for key in before)
    return after


def inspect(j,p,seq,n,ids,log,level):
    r = j.report(p)
    b = j.files(p,r)
    check(r,b,seq,NAMES[:n],ids,log,direct=False)
    if level==6:
        provenance(r,None,6,2,[0,1])
    return r


def change_epoch(exe,worker,root,x,y,prior,seq,ids,level,consistent):
    spec = assemble(root,x,y,level)
    j = Job(exe,worker,root/"workflows",spec,ARGS)
    p = j.plan(*at(seq),"--save-index")
    j.call("run",p)
    first = inspect(j,p,seq,2,ids,y,level)
    key = first["summary"]["index_id"]
    loaded = j.plan(*at(seq),"--from-index",key)
    j.call("run",loaded)
    compare(inspect(j,loaded,seq,2,ids,y,level),first)
    mid = j.plan(*at(seq))
    j.stop(mid,"published")
    snapshots = [(q,j.preserve(q)) for q in (p,loaded,mid)]
    assert not snapshots[-1][1][0].get("receipts") and snapshots[-1][1][2]
    final = replace(spec,level,x,y,prior)
    for q,saved in snapshots:
        j.call("resume",q,fail=True)
        assert j.preserve(q)==saved
    stale = j.plan(*at(seq),"--from-index",key)
    assert stale["id"]!=loaded["id"]
    j.call("run",stale,fail=True)
    assert not snapshot(j.output(stale))
    view = j.plan(*LIST)
    j.call("run",view)
    state, = j.report(view)["filesystems"]
    if consistent:
        assert state["replay_window"]==frames(prior,BS)
    else:
        assert not state.get("replay_window") and state["status"]=="partial"
    new = j.plan(*LATEST)
    j.call("run",new)
    report = j.report(new)
    assert not report.get("receipts") and not report.get("candidates")
    if consistent:
        assert report["filesystems"][0]["status"]=="completed", report["filesystems"]
    else:
        assert report["filesystems"][0]["status"]=="partial"
    assert final==fingerprints(spec)
    assert all(j.preserve(q)==saved for q,saved in snapshots)
    print("IT02d replace",level,"agrees" if consistent else "disagrees","3 stale resumes 1 stale index blocked")

def interrupted(exe,worker,root,spec,ids,log,points,level):
    original = fingerprints(spec)
    # Restart the same job from failures before and after an output becomes
    # visible. Finish a different approved point during each interruption.
    modes = {
        "scan": ("probe","filesystem-batch","validated","writing","published","receipt","index-ready"),
        "reuse": ("index-loaded","published"),
    }
    for mode,stages in modes.items():
        reference = None
        for stage in ("direct",*stages):
            j = Job(exe,worker,root/(mode+"-"+stage),spec,ARGS)
            if mode=="reuse":
                seed = j.plan(*at(points[2]),"--list-only","--save-index")
                j.call("run",seed)
                key = j.report(seed)["summary"]["index_id"]
                args = ("--from-index",key)
            else:
                args = ("--save-index",)
            p = j.plan(*at(points[2]),*args)
            if stage=="direct":
                j.call("run",p)
                reference = inspect(j,p,points[2],2,ids,log,level)
                continue
            j.stop(p,stage)
            saved = j.preserve(p)
            latest = j.plan(*at(points[3]))
            assert latest["id"]!=p["id"]
            j.call("run",latest)
            inspect(j,latest,points[3],3,ids,log,level)
            later = j.preserve(latest)
            assert j.preserve(p)==saved
            for _ in range(2):
                j.call("resume",p)
                current = inspect(j,p,points[2],2,ids,log,level)
                compare(current,reference)
                if mode=="reuse":
                    assert current["summary"]["reused_index"]==key
                else:
                    assert current["summary"]["index_id"].startswith(p["id"]+".")
                assert j.preserve(latest)==later
        assert fingerprints(spec)==original
        print("IT02d resume",level,mode,len(stages),"stops",2*len(stages),"resumes")


def main(exe):
    require_lab()
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    x,prior,z,y = pair(BS)
    assert prior[1128:1144]==y[1128:1144]!=bytes(16)
    ids,places,points = originals(BS,x,y,frames(y,BS))
    for level in (1,6):
        with TemporaryDirectory() as name:
            root = Path(name).resolve()
            spec = assemble(root,z,y,level)
            interrupted(exe,worker,root,spec,ids,y,points,level)
        for volume,consistent in ((x,True),(z,False)):
            with TemporaryDirectory() as name:
                root = Path(name).resolve()
                change_epoch(exe,worker,root,volume,y,prior,points[2],ids,level,consistent)


if __name__=="__main__":
    main(sys.argv[1])

"""XF06c.2e. Compare a primary-addressed V4 inventory with the full survey."""
from pathlib import Path
import os
import sys
import tempfile

from indexed import deny
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import listing, require_lab, write_at
from xfsv4 import ALL, Classic

FAST = ("--method", "v4-primary", "--include-live")
CAP = 256 << 20  # cumulative across the original job and its resumes


def inventory(sample, exe, root):
    sample.folder_index = {parent: (len(body)-4221)//3 for parent, name, body, _ in sample.want.values() if name == "live"}
    assert len(sample.folder_index) == 10
    job = Job(exe, root, "xfs", sample.raw)
    a, none = job.run(*FAST, "--list-only", "--max-read", CAP)
    assert not none and not a.get("receipts") and not a["summary"].get("index_id")
    b, none = job.run(*ALL, "--list-only")
    assert not none and not b.get("receipts")
    fs, = a["filesystems"]
    assert "declared slots only" in fs["probe"]["reason"] and a["summary"]["status"] == "partial"
    assert all(set(sample.want) == {int(c["file"]["key"]["object"]) for c in r["candidates"]} for r in (a, b))
    quick, full = (r["summary"]["read_bytes"] for r in (a, b))
    assert 0 < quick <= 128 << 20 and full-quick >= len(sample.raw)-(1<<20), (quick,full)
    r, files = job.run(*FAST, "--save-index")
    sample.verify_result(r, files, sample.raw, set(sample.want), False)
    key = r["summary"]["index_id"]
    assert r["summary"]["read_bytes"] >= len(sample.raw)
    deny(job, *ALL, "--from-index", key)
    _, chosen = job.run(*FAST, "--from-index", key, "--directory", "set-01")
    assert chosen == [body for parent,name,body,_ in sample.want.values()
                      if name=="live" and sample.folder_index[parent]==1]
    _, dead = job.run(*FAST[:2])
    assert sorted(dead) == sample.outputs(n for n,v in sample.want.items() if v[1]!="live")
    assert (root/"source").read_bytes() == sample.raw
    print("V4 listing bytes",sample.name,quick,full,flush=True)
    print("XF06c.2e inventory",sample.name,len(files),sum(map(len,files)),flush=True)


def damage(sample, exe, root):
    image = root/"source"
    doc = dict(members=[dict(id="main", path=str(image))],views=[],target="main")
    for other in ("v4", "backup", "current", "truncated", "v4-primary"):
        listing(exe,root,doc,*FAST,"--method",other,invalid=True)
    n=0
    for group in range(sample.groups):
        for delta in (32,sample.sector+11,2*sample.sector+11):
            pos = group*sample.stride + delta
            old = sample.raw[pos:pos+1]
            try:
                write_at(image, pos, bytes([old[0]^1]))
                r=listing(exe,root,doc,*FAST, "--max-read", CAP)
                assert not r.get("candidates") and not r.get("receipts")
                n+=1
            finally:
                write_at(image, pos, old)
    assert image.read_bytes()==sample.raw and n==12
    print("XF06c.2e disagreed",n,5,flush=True)


def restart(sample, exe, worker, root):
    shift = 513
    data = b"s"*shift+sample.raw+b"!"*((4<<20)-shift)
    doc = striped(root,data,1<<20,4)
    args = ("--driver","xfs",*FAST,"--read",f"{shift}:{len(sample.raw)}")
    prior = None
    for stage in ("", "probe", "filesystem-batch"):
        job = Restart(exe,worker,root/(stage or "direct"),doc,args)
        p = job.plan()
        if stage:
            job.stop(p,stage)
            job.call("resume",p)
        else:
            job.call("run",p)
        r=job.report(p)
        assert sorted(job.files(p,r)) == sample.outputs(sample.want)
        assert {int(c["file"]["key"]["object"]) for c in r["candidates"]}==set(sample.want)
        assert r["summary"]["read_bytes"]>=len(sample.raw)
        if prior is not None:
            compare(r,prior)
        job.call("resume",p)
        compare(job.report(p),r)
        prior=r
    print("XF06c.2e restart",4,shift,2,len(sample.want),flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    for name in ("xfs-groups-v4-small","xfs-groups-v4-large","xfs-groups-v4"):
        s=Classic(name)
        with tempfile.TemporaryDirectory() as tmp:
            root=Path(tmp)
            inventory(s,exe,root)
            if name=="xfs-groups-v4":
                damage(s,exe,root)
        if name=="xfs-groups-v4" and os.getenv("DRE_RESTART_TEST"):
            with tempfile.TemporaryDirectory() as tmp:
                restart(s,exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),Path(tmp))
        del s

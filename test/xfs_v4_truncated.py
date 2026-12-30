"""XF06c.2h. Classic XFS prefix recovery with two real secondary witnesses."""
from collections import Counter
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from indexed import deny
from selectfiles import Job
from xfsbackup import field
from xfsdevices import listing, require_lab, write_at
from xfstruncated import Prefix

TAG = "XF06c.2h"
METHOD = ("--method", "v4-truncated")
ALL = (*METHOD, "--include-live")
PART = (*ALL, "--allow-partial")


def exercise(exe, before, s):
    counts = Counter()
    n = 0
    root = field(s.raw, 56, 8)
    roots = [field(s.raw, 56+i*s.stride, 8) for i in range(1,s.groups)]
    assert set(roots) == {root, (1<<64)-1} and roots[-1] == root and roots.count(root) == 2
    for which in ("prior","live","last"):
        for mode in ("main","header","lost"):
            data, ids = s.cut(which, mode)
            with TemporaryDirectory() as td:
                work = Path(td)
                job = Job(exe, work, "xfs", data)
                if which == "last":
                    # Real mkfs writes an invalid-root sentinel in several
                    # copies. Losing the final AG leaves a single witness.
                    r, b = job.run(*PART)
                    assert not b and not r.get("candidates")
                    assert "root number" in r["filesystems"][0]["probe"]["unsupported"]
                    counts["lone"] += 1
                    continue
                r, b = job.run(*PART, "--save-index")
                p = r["filesystems"][0]["probe"]
                assert "captured V4 superblocks SHA256" in p["reason"]
                counts += s.check(r,b,data,ids,mode=="lost")
                assert all(any(e["check"]=="XFS V4" for e in c["evidence"]) for c in r["candidates"])
                if before and mode == "main" and which == "prior":
                    cli(before,"resume","--plan",work/"plan","--approve",r["summary"]["job_id"],fail=True)
                    job.exe = before
                    job.plan(*PART, fail=True)
                    job.exe = exe
                    print("V4 prefix previous denied",s.name)
                idx = r["summary"]["index_id"]
                for method in ("truncated", "v4", "v4-secondary"):
                    deny(job, "--method", method, "--include-live", "--from-index", idx)
                again, got = job.run(*ALL,"--from-index",idx)
                assert again["summary"]["reused_index"] == idx
                whole = [s.want[i][2] for i in ids if not s.want[i][2] or s.want[i][3]+len(s.want[i][2])<=len(data)]
                assert sorted(got) == sorted(whole)
                deny(job, *METHOD, "--from-index",idx)
                _, dead = job.run(*METHOD)
                assert sorted(dead) == sorted(s.want[i][2] for i in ids if s.want[i][1]!="live"
                                              and (not s.want[i][2] or s.want[i][3]+len(s.want[i][2])<=len(data)))
                c, = [item for item in r["candidates"] if item["grade"]=="partial" and item["readable"]]
                original = s.want[int(c["file"]["key"]["object"])][2]
                for sha in (digest(original[:s.block+29]),digest(original)):
                    _, empty = job.run(*PART, "--from-index",idx,"--candidate",c["id"],"--match-sha256",sha)
                    assert not empty
                _, folder = job.run(*PART,"--from-index",idx,"--directory","set-01")
                expect = [s.want[i][2] for i in ids if s.want[i][0]==s.folder1 and s.want[i][1]=="live"]
                assert sorted(folder) == ([] if mode=="lost" else sorted(expect))
                assert (work/"source").read_bytes()==data
                n += 1
    assert counts["prefix"]==6 and counts["lone"]==3 and n==6
    print(TAG, "cuts", s.name, n, counts["whole"], counts["empty"], counts["prefix"], counts["lone"], counts["bytes"])


def bounds(exe, root, s):
    path = root/"image"
    path.write_bytes(s.raw)
    path.chmod(0o400)
    member = dict(id="data",path=str(path))
    doc = dict(members=[member],views=[],target="data")
    x, g, a = s.raw, s.stride, s.sector
    assert s.groups == 4 and s.log == 2
    n = 0

    def check(end, expected=(), changes=(), gaps=(), opt=ALL):
        nonlocal n
        member["read"] = dict(offset=0,length=end)
        member["gaps"] = [dict(offset=pos,length=size) for pos,size in gaps]
        for pos, patch in changes:
            write_at(path,pos,patch)
        try:
            r = listing(exe,root,doc,*opt)
            got = {int(c["file"]["key"]["object"]) for c in r.get("candidates") or []}
            assert got == set(expected), (n,len(got),len(expected),str(r["filesystems"])[:300])
            assert not r.get("receipts")
            n += 1
            return r
        finally:
            for pos, patch in changes:
                write_at(path,pos,x[pos:pos+len(patch)])

    full = len(x)-1
    check(len(x))
    check(full,s.want)
    check(full,s.want,gaps=[(0,a)])
    check(full,s.survive,gaps=[(0,g)])
    for end in (a, 3*a, g-1, 2*g, 3*g, 3*g+a, 3*g+3*a-1):
        check(end)
    early = set(s.want)-s.by_group[-1]
    # In these explicit synthetic positive controls only, encode the
    # existing root number instead of the AG2 sentinel. No volume data,
    # lengths, inode positions or log bytes are changed.
    assert x[2*g+56:2*g+64] == b"\xff"*8
    extra = [(2*g+56,x[56:64])]
    for end in (3*g, 3*g+1, 3*g+a-1, 3*g+a, 3*g+3*a-1, 3*g+3*a):
        check(end,early,changes=extra)
    check(3*g,early-s.by_group[0],changes=extra,gaps=[(0,g)])
    check(3*g+a,changes=[*extra,(3*g+32,b"0"*16)])
    check(3*g+a,changes=extra,gaps=[(3*g+511,1)])
    check(3*g+3*a,changes=extra,gaps=[(3*g+2*a+511,1)])
    for group in range(s.groups):
        for off in (32,a+11,2*a+11):
            pos = group*g+off
            check(full,changes=[(pos,bytes([x[pos]^1]))])
            check(full,gaps=[(pos,1)])
    for method in ("truncated","v4","v4-primary","v4-secondary","v4-owners"):
        check(full,opt=("--method",method,"--include-live"))
    for other in ("truncated","v4","v4-primary","v4-secondary","v4-owners","v4-free","v4-truncated","standard"):
        listing(exe,root,doc,*ALL,"--method",other,invalid=True)
    assert n == 50 and path.read_bytes()==s.raw
    print(TAG,"bounds",n,8)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    before = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for name in ("xfs-groups-v4-small","xfs-groups-v4-large","xfs-groups-v4"):
        s = Prefix(name)
        exercise(exe,before,s)
        if name == "xfs-groups-v4":
            with TemporaryDirectory() as td:
                bounds(exe,Path(td),s)
            s.edge_bytes(exe,method=METHOD,tag=TAG)
            if os.getenv("DRE_RESTART_TEST"):
                s.restart_short(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),method=METHOD,tag=TAG)
        del s

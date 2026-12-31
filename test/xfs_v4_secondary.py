"""XF06c.2g. Bounded V4 search without the primary superblock."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from indexed import deny
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import listing, require_lab, trial, write_at
from xfsv4 import ALL, Classic

SECONDARY = ("--method", "v4-secondary", "--include-live")
CAP = 256 << 20


def check(exe, prior, root, s, detached):
    n = s.stride if detached else s.sector
    expected = s.survive if detached else set(s.want)
    data = bytes(n)+s.raw[n:]
    j = Job(exe, root, "xfs", data)
    a, files = j.run(*SECONDARY, "--list-only", "--max-read", CAP)
    assert not files and not a.get("receipts") and a["summary"]["status"] == "partial"
    why = a["filesystems"][0]["probe"]["reason"]
    assert "no exhaustive search" in why and "secondary set SHA256" in why
    assert ("bounded group-count search" if detached else "group zero AGF/AGI") in why
    b, _ = j.run(*ALL, "--list-only")
    for r in (a, b):
        assert {int(c["file"]["key"]["object"]) for c in r["candidates"]} == expected
    fast, full = a["summary"]["read_bytes"], b["summary"]["read_bytes"]
    assert 0 < fast <= 128<<20 and full-fast >= len(data)-(4<<20), (fast, full)
    report, files = j.run(*SECONDARY, "--save-index")
    s.verify_result(report, files, data, expected, detached)
    key = report["summary"]["index_id"]
    assert report["summary"]["read_bytes"] >= len(data)
    if prior and not detached:
        cli(prior, "resume", "--plan", root/"plan", "--approve", report["summary"]["job_id"], fail=True)
        j.exe = prior
        j.plan(*SECONDARY, fail=True)
        j.exe = exe
        print("secondary prior denied", s.name)
    for method in ("v4", "v4-primary", "v4-owners"):
        deny(j, "--method", method, "--include-live", "--from-index", key)
    _, selected = j.run(*SECONDARY, "--from-index", key, "--directory", "set-01")
    assert selected == ([] if detached else [body for parent, name, body, _ in s.want.values()
                                             if name=="live" and s.folder_index[parent]==1])
    _, dead = j.run(*SECONDARY[:2])
    assert sorted(dead) == s.outputs(i for i in expected if s.want[i][1]!="live")
    assert (root/"source").read_bytes() == data
    print("V4 secondary listing", s.name, n, fast, full)
    print("XF06c.2g delivered", s.name, "detached" if detached else "paired", len(files), sum(map(len, files)), len(dead))


def gaps(exe, root, s):
    path = root/"image"
    path.write_bytes(s.raw)
    path.chmod(0o400)
    member = dict(id="data", path=str(path))
    doc = dict(members=[member], views=[], target="data")
    assert not listing(exe, root, doc, *SECONDARY).get("candidates")
    for gap in (s.sector, s.stride):
        member["gaps"] = [dict(offset=0, length=gap)]
        lost = gap == s.stride
        r, files = trial(exe, root, doc, *SECONDARY)
        s.verify_result(r, files, s.raw, s.survive if lost else set(s.want), lost)
        assert not listing(exe, root, doc, "--method", "v4-primary", "--include-live").get("candidates")
    member["gaps"] = [dict(offset=0, length=s.sector)]
    if s.name == "xfs-groups-v4":
        count = 0
        for group in range(s.groups):
            for relative in (32, s.sector+11, 2*s.sector+11):
                if group==0 and relative==32:
                    continue
                pos = group*s.stride+relative
                try:
                    write_at(path, pos, bytes([s.raw[pos]^1]))
                    bad = listing(exe, root, doc, *SECONDARY, "--max-read", CAP)
                    assert not bad.get("candidates") and not bad.get("receipts"), (pos, bad["filesystems"])
                finally:
                    write_at(path, pos, s.raw[pos:pos+1])
                member["gaps"].append(dict(offset=pos, length=1))
                bad = listing(exe, root, doc, *SECONDARY, "--max-read", CAP)
                assert not bad.get("candidates") and not bad.get("receipts"), pos
                member["gaps"].pop()
                count += 2
        # One visible nonzero byte in a partially readable primary cannot be hidden.
        member["gaps"] = [dict(offset=1, length=s.sector-1)]
        assert not listing(exe, root, doc, *SECONDARY).get("candidates")
        member["gaps"] = [dict(offset=0, length=s.sector)]
        for other in ("v4", "v4-free", "v4-owners", "v4-primary", "v4-secondary", "backup", "truncated", "standard"):
            listing(exe, root, doc, *SECONDARY, "--method", other, invalid=True)
        assert count == 22
        print("XF06c.2g refused", count+1, 8)
    assert path.read_bytes() == s.raw
    print("XF06c.2g gaps", s.name, len(s.want), len(s.survive))


def restart(exe, worker, root, s):
    shift = 513
    data = b"s"*shift+s.data+b"!"*((4<<20)-shift)
    doc = striped(root, data, 1<<20, 4)
    args = ("--driver", "xfs", *SECONDARY, "--read", f"{shift}:{len(s.data)}")
    reference = None
    for stage in ("", "probe", "filesystem-batch"):
        j = Restart(exe, worker, root/(stage or "direct"), doc, args)
        p = j.plan()
        if stage:
            j.stop(p, stage)
            j.call("resume", p)
        else:
            j.call("run", p)
        r = j.report(p)
        s.verify_result(r, j.files(p, r), s.data, s.survive, True)
        if reference is not None:
            compare(reference, r)
        j.call("resume", p)
        compare(r, j.report(p))
        reference = r
    print("XF06c.2g restart 4 513 2", len(s.survive))


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    before = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for name in ("xfs-groups-v4-small", "xfs-groups-v4-large", "xfs-groups-v4"):
        s = Classic(name)
        s.folder_index = {p:(len(b)-4221)//3 for p,n,b,_ in s.want.values() if n=="live"}
        assert len(s.folder_index) == 10
        for detached in (False, True):
            with TemporaryDirectory() as td:
                check(exe, before, Path(td), s, detached)
        with TemporaryDirectory() as td:
            gaps(exe, Path(td), s)
        if s.name=="xfs-groups-v4" and os.getenv("DRE_RESTART_TEST"):
            with TemporaryDirectory() as td:
                restart(exe, Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True), Path(td), s)
        del s

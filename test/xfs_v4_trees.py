"""XF06c.2f. Paired V4 free indexes, inode branches and continued log records."""
import os
from pathlib import Path
import sys
import tempfile

from indexed import deny
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsbackup import field
from xfsdevices import listing, require_lab, seal_xlog, trial, write_at
from xfsv4 import ALL, Classic

QUICK = ("--method", "v4-primary", "--include-live")


def first_continuation(x, log, sector, end):
    at = log+max(sector, 1024)
    while at+1024 <= end and field(x, at) == 0xfeedbabe:
        length = field(x, at+12)
        assert 0 < length <= 32768 and not length%512
        if x[at+520] == 0x69 and x[at+521] != 1:
            prev = log+field(x, at+36)*512
            assert log < prev and prev+32768 == at
            return at, x[at:at+512+length]
        at += 512+length
    raise AssertionError("expected a continued transaction")


def topology(s):
    # The artificial file with holes grows both allocation indexes.
    # Directory pressure on the small block image also grows the inode
    # index. Derive all offsets from the generated volume.
    g, x, b = s.stride, s.raw, s.block
    agf, agi = g+s.sector, g+2*s.sector
    assert s.log == 2 and field(x, 200)&2 and field(x, agf+8) == field(x, agi+8) == 1
    roots = []
    pages = set()
    first, second = [], []
    for kind, field_at, key, width in [(b"ABTB", agf+16, 8, 8), (b"ABTC", agf+20, 8, 8),
                                        (b"IABT", agi+20, 4, 16)]:
        where = g+field(x, field_at)*b
        assert x[where:where+4] == kind
        if kind == b"IABT" and b == 4096:
            assert field(x, where+4, 2) == 0
            break
        assert field(x, where+4, 2) == 1 and field(x, where+8, 8) == (1<<64)-1
        cap = (b-16)//(key+4)
        count = field(x, where+6, 2)
        assert 2 <= count <= cap
        base = where+16+cap*key
        links = [field(x, base+4*i) for i in range(count)]
        assert not pages.intersection(links) and len(set(links)) == count
        pages.update(links)
        roots.append((where, base, g+links[0]*b))
        for i, number in enumerate(links):
            pos = g+number*b
            assert x[pos:pos+4] == kind and field(x, pos+4, 2) == 0
            assert field(x, pos+8) == (links[i-1] if i else 0xffffffff)
            assert field(x, pos+12) == (links[i+1] if i+1 < count else 0xffffffff)
            assert x[pos+16:pos+16+key] == x[where+16+i*key:where+16+(i+1)*key]
            if width == 8:
                records = first if kind == b"ABTB" else second
                for j in range(field(x, pos+6, 2)):
                    at = pos+16+width*j
                    records.append((field(x, at), field(x, at+4)))
        if kind == b"ABTC":
            assert len(pages) == field(x, agf+60)
    assert len(first) > (b-16)//8 and len(first) == len(set(first))
    assert first == sorted(first) and sorted(first, key=lambda r: (r[1], r[0])) == second
    assert sum(n for _, n in first) == field(x, agf+52)
    assert max(n for _, n in first) == field(x, agf+56)
    print("tree census", s.name, len(first), len(roots), field(x, agf+60), flush=True)
    return roots


def controls(exe, root, s, roots, path, doc):
    b, g, x = s.block, s.stride, s.raw
    agf, agi = g+s.sector, g+2*s.sector
    keep = set(s.want)-s.by_group[1]
    member, = doc["members"]
    count = 0

    def altered(*changes, gaps=(), want=keep, export=False):
        nonlocal count
        member["gaps"] = [dict(offset=at, length=n) for at,n in gaps]
        try:
            for at, part in changes:
                assert x[at:at+len(part)] != part
                write_at(path, at, part)
            if export:
                report, files = trial(exe, root, doc, *QUICK)
                s.verify_result(report, files, x, want, False)
            else:
                report = listing(exe, root, doc, *QUICK)
            got = [int(c["file"]["key"]["object"]) for c in report.get("candidates") or []]
            assert len(got) == len(want) and set(got) == set(want), (count, len(got), sorted(set(got)^set(want))[:10])
            assert report["summary"]["status"] == "partial"
            count += 1
        finally:
            for at, part in changes:
                write_at(path, at, x[at:at+len(part)])
            member.pop("gaps")

    def flip(at):
        return at, bytes([x[at]^1])

    for where, base, leaf in roots:
        for at in (where+4, where+6, where+12, where+19, leaf, leaf+4,
                   leaf+6, leaf+8, leaf+12, leaf+19, leaf+31):
            altered(flip(at))
        altered((base, x[base+4:base+8]))
        altered((base, ((where-g)//b).to_bytes(4, "big")))
        altered(gaps=[(leaf+b-1, 1)])
    # Lose the independent counter; alias a tree child in the active
    # AGFL; or move the same leaf onto an unrelated allocation.
    altered(flip(agf+60))
    altered(flip(agf+56))
    altered(flip(agi+16))
    assert field(x, agf+48) > 0
    head = g+3*s.sector+field(x, agf+40)*4
    altered((head, x[roots[1][1]:roots[1][1]+4]))
    a, c = roots[:2]
    altered((a[1], x[c[1]:c[1]+4]))
    altered(flip(c[2]+27), export=True)
    assert count == 14*len(roots)+6
    print("XF06c.2f groups", s.name, count, len(keep), flush=True)

    # Stop the entire log path if a continuation is unavailable, even
    # when the rest of the chain and both free-space trees are intact.
    log = s.log*g+(field(x, 48, 8)%(1<<x[124]))*b
    at, record = first_continuation(x, log, s.sector, log+field(x,96)*b)
    before = count
    alternate = seal_xlog(record)
    altered(gaps=[(at+521,1)], want=set())
    altered(flip(at+32), want=set())
    for j in (4, 20, 36, 44, 520, 521):
        tmp = bytearray(record)
        tmp[j] ^= 1
        alternate(tmp)
        altered((at, tmp), want=set())
    # Missing allocation evidence for the log group itself disables
    # multi-frame use even when the transaction bytes are present.
    altered(gaps=[(g*s.log+field(x, g*s.log+s.sector+16)*b, 1)], want=set())
    print("XF06c.2f log", s.name, count-before, flush=True)
    assert path.read_bytes() == x


def run(exe, prev, s, root):
    s.folder_index = {p: (len(data)-4221)//3 for p, n, data, _ in s.want.values() if n == "live"}
    assert len(s.folder_index) == 10
    roots = topology(s)
    path = root/"input"
    path.write_bytes(s.raw)
    path.chmod(0o400)
    doc = dict(members=[dict(id="data", path=str(path))], views=[], target="data")
    if prev:
        old = listing(prev, root, doc, *QUICK)
        assert not old.get("candidates") and not old.get("receipts")
        print("tree prior", s.name, 0, flush=True)
    for options in (ALL, QUICK):
        report, bodies = trial(exe, root, doc, *options)
        s.verify_result(report, bodies, s.raw, set(s.want), False)
        assert not any(v["check"] in ("XFS allocation tree", "XFS historical log")
                       for v in report["filesystems"][0].get("issues", []))
    # A full search can still reconstruct geometry after the first
    # header is lost. The exact-volume probe must make no such guess.
    doc["members"][0]["gaps"] = [dict(offset=0, length=s.sector)]
    try:
        r, files = trial(exe, root, doc, *ALL)
        s.verify_result(r, files, s.raw, set(s.want), False)
        assert not listing(exe, root, doc, *QUICK).get("candidates")
    finally:
        doc["members"][0].pop("gaps")
    controls(exe, root, s, roots, path, doc)
    job = Job(exe, root, "xfs", s.raw)
    r, bodies = job.run(*QUICK, "--save-index")
    s.verify_result(r, bodies, s.raw, set(s.want), False)
    index = r["summary"]["index_id"]
    deny(job, *ALL, "--from-index", index)
    _, files = job.run(*QUICK, "--from-index", index, "--directory", "set-00")
    assert files == [body for p,n,body,_ in s.want.values() if n=="live" and s.folder_index[p]==0]
    _, files = job.run(*QUICK[:2])
    assert sorted(files) == s.outputs(n for n,v in s.want.items() if v[1]!="live")
    ino = min(i for i in s.by_group[1] if s.want[i][1] == "prior")
    _, _, body, offset = s.want[ino]
    subset = (*QUICK[:2], "--object", str(ino), "--gap", f"{offset+711}:317")
    assert not job.run(*subset)[1]
    partial, pieces = job.run(*subset, "--allow-partial", "--join-fragments")
    assert pieces == [body[:711], body[1028:]]
    item, = partial["candidates"]
    assert item["grade"] == "partial"
    assert [v["logical"]["offset"] for v in partial["receipts"]] == [0,1028]
    assert path.read_bytes() == (root/"source").read_bytes() == s.raw
    print("XF06c.2f matched", s.name, len(bodies), sum(map(len,bodies)), len(files), flush=True)


def restart(sample, exe, worker, root):
    shift = 513
    tail = -(len(sample.raw)+shift)%(4<<20)
    data = b"s"*shift+sample.raw+b"!"*tail
    doc = striped(root,data,1<<20,4)
    args = ("--driver","xfs",*QUICK,"--read",f"{shift}:{len(sample.raw)}")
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
    print("XF06c.2f restart",4,shift,2,len(sample.want),flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    before = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3 else None
    for mode in ("mid", "large", "small"):
        s = Classic("xfs-groups-v4-tree-"+mode)
        with tempfile.TemporaryDirectory() as tmp:
            run(exe, before, s, Path(tmp))
        if mode == "mid" and os.getenv("DRE_RESTART_TEST"):
            with tempfile.TemporaryDirectory() as tmp:
                restart(s, exe, Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True), Path(tmp))
        del s

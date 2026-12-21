"""Detached prior trees. All inputs here are newly generated regular files."""
from pathlib import Path
from random import Random
from tempfile import TemporaryDirectory
import json
import os
import struct
import subprocess
import sys

from acceptance import cli, digest, run_job
from binary import trial
from ext4 import tool
from lucene import make
from rawsource import make_sparse
from restart import Job, compare

BASE = ["--driver", "ext4", "--method", "raw-tree"]


def head(block, levels, n):
    return struct.pack("<HHHHI", 0xf30a, n, (block-12)//12, levels, 0)


def leaf(block, extents):
    page = head(block, 0, len(extents))
    for start, physical, length in extents:
        page += struct.pack("<IHHI", start, length, physical >> 32, physical & 0xffffffff)
    return page.ljust(block, b"\0")


def node(block, levels, edges):
    page = head(block, levels, len(edges))
    for start, child in edges:
        page += struct.pack("<IIHH", start, child & 0xffffffff, child >> 32, 0)
    return page.ljust(block, b"\0")


def put(data, block, page, record):
    assert len(record) <= block and 0 < page < len(data)//block
    data[page*block:(page+1)*block] = record.ljust(block, b"!")


def fixture(n, depth=1):
    # Known sparse hole at block 1, explicit unwritten extent at block 3.
    # A verified footer spans two non-adjacent physical blocks.
    data = bytearray(n*32)
    parts = [b"A"*(n-27), bytes(n), b"r"*n, bytes(n), b"x"*(n-7)]
    body = make(b"BlockTreeTermsDict", 9, b"".join(parts))
    assert len(body) == n*5+9
    for index, no in [(0, 19), (2, 12), (4, 8), (5, 15)]:
        put(data, n, no, body[index*n:(index+1)*n])
    put(data, n, 22, Random(28).randbytes(n))
    put(data, n, 1, leaf(n, [(0, 19, 1), (2, 12, 1), (3, 22, 32769)]))
    put(data, n, 3, leaf(n, [(4, 8, 1), (5, 15, 1)]))
    put(data, n, 4, node(n, 1, [(0, 1), (4, 3)]))
    child = 4
    for level in range(2, depth+1):
        put(data, n, level+23, node(n, level, [(0, child)]))
        child = level+23
    assert body not in data
    return data, body


def prior(legacy, data, block, *, offset=0, size=None, extra=(), probe=None):
    # The optional compatibility executable sees only the disposable image
    # and an empty private output. No reference files or mapping are passed.
    with TemporaryDirectory() as d:
        root = Path(d)
        image, out = root/"in", root/"out"
        image.write_bytes(data)
        image.chmod(0o400)
        out.mkdir(mode=0o700)
        mode = ["--block-size", str(block)] if probe is None else ["--probe-block-sizes", probe]
        args = [legacy, "--device", image, "--out", out, "--offset", str(offset),
                "--length", str(size if size is not None else len(data)-offset), *mode, *extra]
        p = subprocess.run(args, capture_output=True, timeout=120)
        assert p.returncode == 0, (args, p.stderr[-300:])
        result = json.loads(p.stdout)
        assert result.get("complete") or (result["analysis_complete"] and result["report_complete"])
        assert image.read_bytes() == data
        [manifest] = out.glob("*.jsonl")
        end = json.loads(manifest.read_text().splitlines()[-1])
        assert end["record"] == "summary"
        files = sorted(x.read_bytes() for x in out.iterdir() if x != manifest and x.is_file())
        if probe is not None:
            assert not files
        else:
            assert end["recovered"] == len(files)
        return result, files


def recover(exe, data, n, *opts, expected=None, method=BASE):
    with TemporaryDirectory() as d:
        s, c, r = run_job(exe, Path(d), data, [*method, "--prior-block-size", n, *opts])
        if expected is not None:
            assert sorted(x["sha256"] for x in r) == sorted(map(digest,expected)), (s, len(c))
        for x in c:
            f = x["file"]
            assert f["status"] == "historical" and not f.get("links") and f["size"] == x["readable"]
            assert x["provenance"] == "unknown" and x["version"] == "unknown"
            assert any(y["check"]=="identity" and y["result"]=="unknown" for y in x["evidence"])
            assert any(y["check"]=="Lucene envelope" and y["result"]=="passed" for y in x["evidence"])
        return s, c, r


def placement(exe, legacy):
    for n in [1024, 2048, 4096, 8192, 16384, 32768, 65536]:
        data, body = fixture(n)
        s, c, r = recover(exe, data, n, "--check-stream", "lucene", expected=[body])
        assert s["status"] == "completed" and len(c) == 1
        x = c[0]
        assert [(p["offset"]//n, p["length"], p["state"], p.get("physical",0)//n) for p in x["content"]] == [
            (0,n,"data",19),(1,n,"known_zero",0),(2,n,"data",12),
            (3,n,"known_zero",0),(4,n,"data",8),(5,9,"data",15)]
        assert x["stream_check"]["records"][0]["grade"] == "verified"
        if legacy:
            assert prior(legacy, data, n)[1] == [body]
        print("ET07 prior block", n, "exact", len(body), "prior compared", bool(legacy), flush=True)


def native(exe, legacy):
    with TemporaryDirectory() as d:
        root = Path(d)
        data, body, nodes, locations = make_sparse(root)
        assert len(nodes) == 6
        n = 4096
        def test(label, disk, offset=0, length=len(data)):
            report, items, r = recover(exe, disk, n, "--read", f"{offset}:{length}", expected=[body])
            assert len(items) == 1 and report["status"]=="completed"
            x = items[0]
            pages = " ".join(z["reason"] for z in x["file"]["evidence"] if z["check"]=="prior extent pages")
            for page, level, *_ in nodes:
                pos = page*n
                assert f"{pos}/{level}/{digest(data[pos:pos+n])}" in pages
            assert [p["physical"] for p in x["content"] if p["state"]=="data"] == [offset+pos*n for pos in locations]
            assert len(x["content"]) == len(locations)*2-1
            assert sum(p["length"] for p in x["content"]) == len(body)
            if legacy:
                assert prior(legacy, disk, n, offset=offset, size=length)[1] == [body]
            print("ET07", label, len(body), "bytes", len(x["content"]), "spans", len(nodes), "pages, prior compared", bool(legacy), flush=True)

        test("native", data)
        original = root/"prior"
        old = tool("debugfs", "-R", "stat /lost", original)
        assert b"EXTENTS:" in old
        # Remove all earlier metadata through the first data block, including
        # the original superblock, directory and inode table.
        first = min(locations+[p for p,*_ in nodes])
        stripped = bytes(first*n)+data[first*n:]
        assert len(stripped) == len(data)
        test("headers erased", stripped)
        test("nonzero origin", bytes(331)+stripped+b"x"*1137, 331)
        for kind in ("ext4", "xfs"):
            path = root/("replacement-"+kind)
            path.write_bytes(data)
            if kind=="ext4":
                tool("mkfs.ext4", "-q", "-F", "-E", "nodiscard", "-O", "^has_journal", "-b", n, path)
            else:
                with path.open("r+b") as fd:
                    fd.truncate(384<<20)
                tool("mkfs.xfs", "-q", "-f", "-K", "-d", "agcount=4", path)
            with path.open("rb") as fd:
                new = fd.read(len(data))
            assert data[:4096] != new[:4096]
            for at in locations+[p for p,*_ in nodes]:
                assert new[at*n:(at+1)*n] == data[at*n:(at+1)*n], (kind,at)
            test("after "+kind, new)
        assert not trial(exe, stripped, ["lucene"])[2]
        for where in [nodes[3][0], nodes[0][0], locations[802]]:
            changed = bytearray(stripped)
            changed[where*n] ^= 1
            recover(exe, changed, n, expected=[])
            if legacy:
                assert prior(legacy, changed, n)[1] == []
            recover(exe, stripped, n, "--gap", f"{where*n+75}:1", expected=[])
        print("ET07 missing root, leaf and overwritten data withheld with controlled gaps", flush=True)


def alternatives(exe, legacy):
    import zlib
    n = 4096
    data, body = fixture(n)
    put(data, n, 7, node(n, 1, [(0, 1), (4, 3)]))
    _, c, _ = recover(exe, data, n, expected=[body])
    assert len(c) == 1
    sources = [x["reason"] for x in c[0]["file"]["evidence"] if x["check"]=="prior extent pages"]
    assert len(sources)==2 and sources[0].startswith("root 4,") and sources[1].startswith("root 7,")
    if legacy:
        assert prior(legacy, data, n)[1] == [body]
    # One new subtree consumes separate physical bytes with the same digest.
    put(data, n, 13, leaf(n, [(0,21,1), (2,12,1), (3,22,32769)]))
    put(data, n, 21, body[:n])
    put(data, n, 11, node(n, 1, [(0,13), (4,3)]))
    _, c, _ = recover(exe, data, n, expected=[body,body])
    assert len(c) == 2 and len({x["id"] for x in c}) == 2
    if legacy:
        assert prior(legacy, data, n)[1] == [body,body]
    # An ambiguous pair of ends. Both include correct checksums. Neither
    # source position nor a selected candidate ID is proof of original EOF.
    short = make(b"BlockTreeTermsDict", 2, b"small")
    prefix = short+b"T"*114+struct.pack(">II", 0xc02893e8, 0)
    long = prefix+struct.pack(">Q", zlib.crc32(prefix))
    ambiguous = bytearray(n*9)
    put(ambiguous, n, 1, leaf(n, [(0, 5, 1)]))
    put(ambiguous, n, 5, long)
    _, c, _ = recover(exe, ambiguous, n, expected=[])
    assert [x["file"]["size"] for x in c] == [len(short),len(long)]
    assert all(x["file"]["require_digest"] and x["disposition"]=="withheld" for x in c)
    if legacy:
        assert prior(legacy, ambiguous, n)[1] == [short]
    # Tightening the inspection ceiling or obscuring the later footer
    # must not turn the first endpoint into an unambiguous result.
    for limit in (["--max-record",len(short)], ["--gap",f"{n*5+len(long)-1}:1"]):
        _, one, _ = recover(exe, ambiguous, n, *limit, "--allow-partial", expected=[])
        assert one[0]["file"]["require_digest"] and one[0]["file"]["size"]==len(short)
        recover(exe, ambiguous, n, *limit, "--match-sha256", digest(short), expected=[short])
    for item, expected in zip(c,(short,long)):
        recover(exe, ambiguous, n, "--candidate", item["id"], "--allow-partial", expected=[])
        recover(exe, ambiguous, n, "--match-sha256", digest(expected), expected=[expected])
        recover(exe, ambiguous, n, "--match-sha256", digest(expected), "--directory", "unknown", expected=[])
    recover(exe, ambiguous, n, "--match-sha256", digest(b"unrelated"), expected=[])
    print("ET07 duplicate proof, two physical mappings, two valid ends verified separately by known SHA-256", flush=True)


def guards(exe):
    n = 4096
    data, body = fixture(n)
    for change in [
        (4, node(n, 1, [(0,1),(4,4)])), # self-reference
        (4, node(n, 1, [(0,1),(4,1)])), # shared child
        (4, node(n, 1, [(0,1),(3,3)])), # edge/child disagree
        (4, node(n, 1, [(0,1),(5,3)])),
        (4, node(n, 1, [(0,1),(0,3)])), # repeated key
        (4, node(n, 1, [(0,1),(4,1<<40)])),
        (4, node(n, 2, [(0,1),(4,3)])), # wrong depth
        (4, node(n, 6, [(0,1),(4,3)])),
        (3, leaf(n, [(4, 8, 1), (5, 12, 1)])), # shared data page
        (3, leaf(n, [(4, 8, 1), (5, 4, 1)])), # metadata as data
        (3, leaf(n, [(4, 8, 1), (5, 15, 1), (7, 19, 1)])), # overlap after valid EOF
        (1, leaf(n, [(0,19,1),(2,12,1),(3,22,32770)])), # crosses separator
        (1, leaf(n, [(0,19,0)])),
        (1, leaf(n, [(0,1,1)])),
        (1, leaf(n, [(0,19,1),(2,12,1),(3,22,1)])), # require actual bytes
        (15, b"broken"),
    ]:
        disk = data.copy()
        put(disk, n, *change)
        recover(exe, disk, n, expected=[])
    for depth in range(2,6):
        disk,_ = fixture(n,depth)
        _, c, _ = recover(exe, disk, n, expected=[body])
        assert len(c)==1 and len([x for x in c[0]["evidence"] if x["check"]=="prior extent pages"])==depth
    recover(exe, data, n, "--max-record", len(body), expected=[])
    recover(exe, data, n, "--max-record", len(body), "--match-sha256", digest(body), expected=[body])
    recover(exe, data, n, "--max-record", len(body)-1, expected=[])
    recover(exe, data, n, "--read", f"0:{22*n}", expected=[])
    recover(exe, data, n//2, expected=[])
    # A gap in the current physical contents of the unwritten block is
    # irrelevant to the prior logical zeros established by this mapping.
    recover(exe, data, n, "--gap", f"{22*n}:1", expected=[body])
    with TemporaryDirectory() as d:
        root = Path(d)
        source = root/"image"
        source.write_bytes(data)
        source.chmod(0o400)
        out, work = root/"out", root/"work"
        out.mkdir()
        work.mkdir()
        req = [exe, "plan", "--source", source, "--work", work, "--output", out]
        for opts in (BASE, [*BASE, "--prior-block-size", 1111], [*BASE, "--prior-block-size", n, "--list-only"],
                     [*BASE, "--prior-block-size", n, "--method", "journal"],
                     ["--driver", "xfs", "--prior-block-size", n], ["--driver", "ext4", "--prior-block-size", n]):
            cli(*req, *opts, fail=True)
        assert not list(out.iterdir()) and not list(work.iterdir())
        p = cli(*req, *BASE, "--prior-block-size", n, "--max-read", len(data)+1)
        plan = root/"plan"
        plan.write_text(json.dumps(p))
        assert "+prior-layout/" in p["algorithm"]
        for cmd in ["run","resume"]:
            cli(exe, cmd, "--plan", plan, "--approve", p["id"], fail=True)
            s = cli(exe, "query", "--work", work, "--job", p["id"])
            assert s["summary"]["status"]=="budget_exhausted" and not s.get("receipts")
        assert not list(out.iterdir()) and source.read_bytes()==data
    print("ET07 sixteen tree faults, depths 1-5, old versus new geometry, coverage, budget and method restrictions", flush=True)


def kernel(exe, legacy):
    script = Path(__file__).with_name("create-prior-tree.sh")
    creation = subprocess.run(["sudo","-n","unshare","--mount","--propagation","private","/bin/bash","-s","--"],
        input=script.read_bytes(), capture_output=True, timeout=120, check=False)
    assert creation.returncode==0,creation.stderr[-1000:]
    raw, data = creation.stdout.split(b"\n",1)
    evidence = json.loads(raw)
    assert len(data)==128<<20
    first, deleted = data[:64<<20], data[64<<20:]
    assert first!=deleted
    locs, width = evidence["locations"], 4096
    assert len(locs)==1536
    body = bytes(width).join(first[pos:pos+width] for pos in locs)[:evidence["length"]]
    assert digest(body)==evidence["sha256"] and all(first[p:p+width]==deleted[p:p+width] for p in locs)
    assert body not in data
    for label, img in (("written",first),("deleted",deleted)):
        s,c,r = recover(exe,img,width)
        older = prior(legacy,img,width)[1] if legacy else None
        print("ET07 kernel",label,len(body),"bytes",len(locs),"data extents",s["status"],len(c),
              "outputs",len(r),"reference",len(older) if legacy else "-",flush=True)
        assert all(b==body for b in older or ())
        for x in c:
            assert x["file"]["size"]==len(body)
            blocks = [p["physical"] for p in x["content"] if p["state"]=="data"]
            assert blocks == locs and len(x["content"])==3071
        assert len(c)==len(r)==1 and r[0]["sha256"]==digest(body)
        if legacy:
            assert older==[body]


def restart(exe, worker):
    n = 4096
    data, body = fixture(n)
    with TemporaryDirectory() as d:
        root = Path(d)
        source = root/"input"
        source.write_bytes(data)
        source.chmod(0o400)
        spec = dict(members=[dict(id="data", path=str(source))], target="data")
        opts = ["--prior-block-size", n]
        def execute(label, stage=None):
            j = Job(exe, worker, root/label, spec, BASE)
            p = j.plan(*opts, "--save-index")
            if stage:
                j.stop(p,stage)
                j.call("resume",p)
            else:
                j.call("run",p)
            result = j.report(p)
            assert j.files(p,result)==[body]
            j.call("resume",p)
            compare(j.report(p),result)
            return j, result
        j, ref = execute("direct")
        for stage in ("filesystem-batch","validated","published","index-ready"):
            compare(execute(stage,stage)[1],ref)
        key = ref["summary"]["index_id"]
        cid = ref["candidates"][0]["id"]
        for original, want in [(body,[body]),(b"unrelated",[])]:
            p = j.plan(*opts, "--from-index", key, "--candidate", cid, "--match-sha256", digest(original))
            j.call("run",p)
            assert j.files(p,j.report(p))==want
        for args in (["--prior-block-size",n*2],[*opts,"--max-record",len(body)-1]):
            p = j.plan(*args, "--from-index", key)
            for command in ("run","resume"):
                j.call(command,p,fail=True)
                assert not j.report(p).get("receipts") and not j.output(p).exists()
        assert source.read_bytes()==data
    print("ET07 four prior-tree interruptions, replay, selected index, block and record limit isolation",flush=True)


if __name__ == "__main__":
    assert __debug__ and os.environ.get("DRE_REMOTE_LAB") == "1" and os.geteuid() != 0
    exe = Path(sys.argv[1]).resolve()
    legacy = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    placement(exe, legacy)
    alternatives(exe, legacy)
    guards(exe)
    native(exe, legacy)
    if os.environ.get("DRE_PRIVATE_MOUNT")=="1":
        kernel(exe, legacy)
    if worker := os.environ.get("DRE_RESTART_TEST"):
        restart(exe, Path(worker).resolve())

"""ET07e. Detached mappings with a GZIP checksum split across runs."""
import gzip
import os
from pathlib import Path
from random import Random
import struct
import sys
from tempfile import TemporaryDirectory
import zlib

from acceptance import cli, digest, run_job
from rawtree import BASE, leaf, node, put
from xfsdevices import require_lab


TREE = ["--driver", "ext4", "--method", "raw-gzip-tree"]
LEAVES = [*TREE[:-1], "raw-gzip-leaves"]
SIZES = (1024, 2048, 4096, 8192, 16384, 32768, 65536)


def crossing(n):
    # Fix the boundary independently of the zlib encoder. A stored DEFLATE
    # block is sufficient to put three CRC bytes on one page and the rest
    # of the trailer on a different page, including at 64 KiB.
    header = b"\x1f\x8b\x08\x08"+struct.pack("<IBB", 0, 0, 255)+b"../not-an-authority\x00"
    piece = min(n, 32768)
    chunks = 3*n//piece
    size = 3*n+5-len(header)-5*chunks-8
    raw = Random(n).randbytes(size)
    body = bytearray(header)
    for i in range(chunks):
        segment = raw[i*piece:(i+1)*piece]
        assert 0 < len(segment) < 65536
        body += struct.pack("<BHH", int(i+1 == chunks), len(segment), 65535-len(segment))+segment
    body += struct.pack("<II", zlib.crc32(raw), len(raw))
    assert len(body) == 3*n+5 and gzip.decompress(body) == raw
    return bytes(body), raw


def disk(n):
    member, raw = crossing(n)
    data = bytearray(32*n)
    for i, block in enumerate((19, 12, 8, 15)):
        put(data, n, block, member[i*n:(i+1)*n])
    put(data, n, 1, leaf(n, [(0, 19, 1), (1, 12, 1)]))
    put(data, n, 3, leaf(n, [(2, 8, 1), (3, 15, 1)]))
    put(data, n, 4, node(n, 1, [(0, 1), (2, 3)]))
    assert member not in data
    return data, member, raw


def check(exe, data, args, wanted):
    with TemporaryDirectory() as path:
        s, candidates, receipts = run_job(exe, Path(path), data, args)
        assert sorted(r["sha256"] for r in receipts) == sorted(map(digest, wanted)), (args, s, len(candidates))
        if not wanted:
            assert not s["written"]
        for r in receipts:
            b = (Path(path)/"out"/("job-"+s["job_id"])/r["file"]).read_bytes()
            assert b in wanted and "not-an-authority" not in r["file"]
        return candidates


def inspect(exe, data, n, method, member, count=1, *extra):
    items = check(exe, data, [*method, "--prior-block-size", n, "--check-stream", "gzip", *extra], [member]*count)
    assert len(items) == count
    for c in items:
        assert c["file"]["status"] == "historical" and not c["file"].get("links")
        assert c["version"] == c["provenance"] == "unknown" and c["readable"] == len(member)
        assert any(x["check"] == "GZIP member" and x["result"] == "passed" for x in c["evidence"])
        assert any(x["check"] == "identity" and x["result"] == "unknown" for x in c["evidence"])
        assert not any(x["check"] == "Lucene envelope" for x in c["evidence"])
        assert all(x["state"] == "data" for x in c["content"])
        first, = c["stream_check"]["records"]
        assert first["result"] == "passed" and first["grade"] == "verified"
    return items


def layouts(exe, previous, n):
    data, member, raw = disk(n)
    for version in ([previous, exe] if previous else [exe]):
        check(version, data, ["--driver", "gzip"], [])
        check(version, data, [*BASE, "--prior-block-size", n], [])
    item, = inspect(exe, data, n, TREE, member)
    assert [r["physical"]//n for r in item["content"]] == [19, 12, 8, 15]
    assert [r["length"] for r in item["content"]] == [n, n, n, 5]
    inspect(exe, data, n, TREE, member, 1, "--max-expanded", len(raw), "--max-record", len(member))
    put(data, n, 4, bytes(n))
    put(data, n, 2, leaf(n, [(2, 9, 1), (3, 15, 1)]))
    put(data, n, 9, bytes(n))
    check(exe, data, [*TREE, "--prior-block-size", n], [])
    leafitem, = inspect(exe, data, n, LEAVES, member)
    assert item["content"] == leafitem["content"]
    assert any(x["check"] == "prior leaf chains" for x in leafitem["evidence"])
    put(data, n, 5, leaf(n, [(2, 8, 1), (3, 15, 1)]))
    put(data, n, 6, leaf(n, [(2, 8, 1), (3, 16, 1)]))
    put(data, n, 16, member[3*n:])
    copies = inspect(exe, data, n, LEAVES, member, 2)
    assert sorted(x["content"][-1]["physical"]//n for x in copies) == [15, 16]
    assert len({x["id"] for x in copies}) == 2
    assert all(any(e["check"] == "prior leaf chains" and e["result"] == "multiple"
                   for e in x["evidence"]) for x in copies)
    print("ET07e layout", n, len(member), len(raw), 4, len(copies), flush=True)



def faults(exe, n):
    data, member, raw = disk(n)
    attempted = 0

    def missing(buf, *args):
        nonlocal attempted
        assert not check(exe, buf, [*TREE, "--prior-block-size", n, *args], [])
        attempted += 1

    for where in (19*n, 19*n+2, 19*n+3, 12*n+18, 9*n-1, 15*n, 15*n+4):
        wrong = data.copy()
        wrong[where] ^= 0x80
        missing(wrong)
        missing(data, "--gap", f"{where}:1")
    for no in (1, 3, 4):
        wrong = data.copy()
        put(wrong, n, no, bytes(n))
        missing(wrong)
    for no, page in (
        (4, node(n, 1, [(0, 1), (2, 4)])),
        (4, node(n, 1, [(0, 1), (1, 3)])),
        (3, leaf(n, [(2, 8, 1), (3, 12, 1)])),
        (3, leaf(n, [(2, 8, 1), (3, 4, 1)])),
        (3, leaf(n, [(2, 8, 1), (3, 15, 32769)])),
        (1, leaf(n, [(0, 19, 1), (1, 12, 32769)])),
    ):
        wrong = data.copy()
        put(wrong, n, no, page)
        missing(wrong)
    missing(data, "--max-record", len(member)-1)
    missing(data, "--max-expanded", len(raw)-1)
    missing(data, "--read", f"0:{19*n}")
    check(exe, data, [*TREE, "--prior-block-size", n, "--directory", "not-an-authority"], [])
    check(exe, data, [*TREE, "--prior-block-size", n, "--match-sha256", digest(raw)], [])
    inspect(exe, data, n, TREE, member, 1, "--match-sha256", digest(member))
    inspect(exe, data, n, TREE, member, 1, "--gap", f"{15*n+6}:1")
    print("ET07e controls", n, attempted, 2, 2, flush=True)


def boundaries(exe):
    n = 4096
    body = gzip.compress(b"hello "*45000, mtime=0)
    empty = gzip.compress(b"", mtime=0)
    data = bytearray(n*16)
    put(data, n, 1, leaf(n, [(0, 7, 1)]))
    for first, second in ((body, empty), (empty, body), (body, b"extra"), (empty, b"")):
        put(data, n, 7, first+second)
        for method in (TREE, LEAVES):
            inspect(exe, data, n, method, first)
    put(data, n, 7, b"X"+body)
    for method in (TREE, LEAVES):
        assert not check(exe, data, [*method, "--prior-block-size", n], [])
    # A valid empty member can end with eight zero trailer bytes.
    # Arrange those exactly inside an interior hole or unwritten page.
    extra = b"z"*(n-14)
    prefix = empty[:3]+b"\x04"+empty[4:10]+struct.pack("<H", len(extra))+extra+empty[10:-8]
    assert len(prefix) == n and gzip.decompress(prefix+bytes(8)) == b""
    put(data, n, 7, prefix)
    put(data, n, 8, bytes(n))
    for entries in ([(0, 7, 1), (2, 9, 1)], [(0, 7, 1), (1, 8, 32769)]):
        put(data, n, 1, leaf(n, entries))
        for method in (TREE, LEAVES):
            assert not check(exe, data, [*method, "--prior-block-size", n], [])
    put(data, n, 1, leaf(n, [(0, 7, 2)]))
    for method in (TREE, LEAVES):
        inspect(exe, data, n, method, prefix+bytes(8))
    print("ET07e boundaries", 10, 6, flush=True)


def plans(exe, previous):
    n = 1024
    data, member, _ = disk(n)
    with TemporaryDirectory() as d:
        base = Path(d)
        src, work, out = [base/key for key in ("disk", "work", "out")]
        src.write_bytes(data)
        src.chmod(0o400)
        work.mkdir()
        out.mkdir()
        args = ["plan", "--source", src, "--work", work, "--output", out]
        opt = [*TREE, "--prior-block-size", n]
        bad = [TREE, [*TREE, "--prior-block-size", 512], [*opt, "--list-only"],
               [*opt, "--method", "normal"], [*opt, "--method", "raw-tree"],
               [*LEAVES, "--prior-block-size", n, "--orphan-gap-policy", "zero-hypothesis"]]
        for flags in bad:
            cli(exe, *args, *flags, fail=True)
        if previous:
            for m in (TREE, LEAVES):
                cli(previous, *args, *m, "--prior-block-size", n, fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())
        assert src.read_bytes() == data
        print("ET07e plans", len(bad), flush=True)



def overlapping(exe):
    n = 1024
    image, member, raw = disk(n)
    with TemporaryDirectory() as temp:
        for i, case in enumerate(("covered", "later", "earlier", "separate", "checksum")):
            data = image.copy()
            put(data, n, 9, data[12*n:13*n])
            put(data, n, 18, data[19*n:20*n])
            put(data, n, 20, data[8*n:9*n])
            endings = {
                "covered": [(0, 19, 1), (1, 12, 1)],
                "later": [(0, 19, 1), (1, 9, 1)],
                "earlier": [(0, 18, 1), (1, 12, 1), (2, 8, 1)],
                "separate": [(0, 18, 1), (1, 9, 1)],
                "checksum": [(0, 19, 1), (1, 12, 1), (2, 20, 1), (3, 15, 1)],
            }
            if case == "checksum":
                data[20*n+8] ^= 1
            put(data, n, 2 if i != 2 else 7, leaf(n, endings[case]))
            root = Path(temp)/case
            root.mkdir()
            summary, results, items = run_job(exe, root, data, [*TREE, "--prior-block-size", n])
            assert len(results) == len(items) == 1 and items[0]["sha256"] == digest(member)
            assert summary["status"] == ("completed" if i == 0 else "partial"), (case, summary)
            r = cli(exe, "query", "--work", root/"work", "--job", summary["job_id"])
            issues = r["filesystems"][0].get("issues", [])
            expect = [] if i == 0 else ["rejected" if case == "checksum" else "truncated"]
            assert [v["result"] for v in issues] == expect
    # A Lucene codec name is data, not a format selector.
    from lucene import make
    from rawtree import recover
    put(image, n, 4, bytes(n))
    entry = make(b"gzip", 1, raw[:70])
    put(image, n, 19, entry)
    recover(exe, image, n, expected=[entry])
    check(exe, image, [*TREE, "--prior-block-size", n], [])
    print("ET07e prefixes", 1, 3, 1, 1, flush=True)


def restart(exe, worker, previous):
    from restart import Job, compare
    n = 4096
    source, member, raw = disk(n)
    with TemporaryDirectory() as t:
        root = Path(t)
        for method, mode in ((TREE, "tree"), (LEAVES, "leaves")):
            data = source.copy()
            if method == LEAVES:
                put(data, n, 4, bytes(n))
            path = root/mode
            path.write_bytes(data)
            path.chmod(0o400)
            spec = dict(members=[dict(id="data", path=str(path))], target="data")
            opt = ["--prior-block-size", n]

            def execute(label, stage=None):
                j = Job(exe, worker, root/(mode+"-"+label), spec, method)
                plan = j.plan(*opt, "--save-index")
                if stage:
                    j.stop(plan, stage)
                    j.call("resume", plan)
                else:
                    j.call("run", plan)
                result = j.report(plan)
                assert result["summary"]["status"] == "completed"
                assert j.files(plan, result) == [member]
                j.call("resume", plan)
                compare(j.report(plan), result)
                return j, result, plan

            j, ref, initial = execute("direct")
            for point in ("filesystem-batch", "index-ready", "validated", "published"):
                compare(execute(point, point)[1], ref)
            key = ref["summary"]["index_id"]
            cid = ref["candidates"][0]["id"]
            for wanted, expected in ((member, [member]), (raw, [])):
                p = j.plan(*opt, "--from-index", key, "--candidate", cid, "--match-sha256", digest(wanted))
                j.call("run", p)
                assert j.files(p, j.report(p)) == expected
            for flags in (["--prior-block-size", 2*n], [*opt, "--max-record", len(member)-1],
                          [*opt, "--max-expanded", len(raw)-1]):
                p = j.plan(*flags, "--from-index", key)
                for command in ("run", "resume"):
                    j.call(command, p, fail=True)
                    assert not j.report(p).get("receipts") and not j.output(p).exists()
            if previous:
                from ext4 import CURRENT_EXT4
                assert initial["filesystems"][0]["version"] == CURRENT_EXT4
                j.exe = previous
                j.call("resume", initial, fail=True)
                j.exe = exe
                assert j.files(initial, j.report(initial)) == [member]
            assert path.read_bytes() == data
            print("ET07e restart", mode, 4, 2, 6, flush=True)



def ceilings(exe):
    from restart import Job
    n = 4096
    data, member, raw = disk(n)
    with TemporaryDirectory() as t:
        root = Path(t)
        for method, mode in ((TREE, "tree"), (LEAVES, "leaves")):
            if method == LEAVES:
                put(data, n, 4, bytes(n))
            src = root/mode
            src.write_bytes(data)
            src.chmod(0o400)
            spec = dict(members=[dict(id="data", path=str(src))], target="data")
            limits = len(raw)-1, len(raw)
            success, failed = 0, 0
            for limit in limits:
                j = Job(exe, None, root/(mode+str(limit)), spec, method+["--prior-block-size", n])
                plan = j.plan("--save-index", "--max-expanded", limit)
                assert "+prior-expansion/1" in plan["algorithm"]
                j.call("run", plan)
                ref = j.report(plan)
                want = [] if limit < len(raw) else [member]
                assert j.files(plan, ref) == want
                key = ref["summary"]["index_id"]
                for new in limits:
                    for extra in ([], ["--report-only"]):
                        p = j.plan("--from-index", key, "--max-expanded", new, *extra)
                        mismatch = limit != new
                        for cmd in ("run", "resume"):
                            j.call(cmd, p, fail=mismatch)
                            r = j.report(p)
                            if mismatch:
                                assert not r.get("candidates") and not r.get("receipts") and not j.output(p).exists()
                                failed += 1
                            else:
                                assert len(r.get("candidates") or []) == len(want)
                                if extra:
                                    assert not r.get("receipts")
                                else:
                                    assert j.files(p, r) == want
                                success += 1
                assert j.files(plan, j.report(plan)) == want
            assert src.read_bytes() == data
            print("ET07e ceiling", mode, success, failed, flush=True)
        # A Lucene-only discovery does not use the expansion threshold.
        from rawtree import fixture
        src = root/"lucene"
        disk_bytes, content = fixture(n)
        src.write_bytes(disk_bytes)
        src.chmod(0o400)
        spec = dict(members=[dict(id="data", path=str(src))], target="data")
        j = Job(exe, None, root/"normal", spec, BASE+["--prior-block-size", n])
        p = j.plan("--save-index", "--max-expanded", 32)
        assert "+prior-expansion/" not in p["algorithm"]
        j.call("run", p)
        seed = j.report(p)
        check = j.plan("--from-index", seed["summary"]["index_id"], "--max-expanded", 31)
        j.call("run", check)
        assert j.files(check, j.report(check)) == [content]
        print("ET07e uncompressed", 1, flush=True)


if __name__ == "__main__":
    require_lab()
    binary = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3 else None
    ceilings(binary)
    for step in SIZES:
        layouts(binary, prior, step)
    for step in (1024, 4096, 65536):
        faults(binary, step)
    boundaries(binary)
    plans(binary, prior)
    overlapping(binary)
    if worker := os.environ.get("DRE_RESTART_TEST"):
        restart(binary, Path(worker).resolve(), prior)

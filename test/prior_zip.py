"""ET07h. Verify full single-disk ZIPs through detached ext4 mappings."""
from io import BytesIO
from pathlib import Path
from random import Random
from tempfile import TemporaryDirectory
import os
import struct
import sys
import zipfile
import zlib

from acceptance import cli, digest, run_job
from prior_gzip import SIZES, check
from rawtree import BASE, leaf, node, put
from xfsdevices import require_lab


TREE = ["--driver", "ext4", "--method", "raw-zip-tree"]
LEAVES = [*TREE[:-1], "raw-zip-leaves"]
POSITIONS = (19, 12, 8, 15)
COMMENT = b"inventory review"


class Streaming(BytesIO):
    def seek(self, *unused):
        raise OSError("sequential")


def make_zip(items, streaming=False, comment=b""):
    buf = Streaming() if streaming else BytesIO()
    with zipfile.ZipFile(buf, "w") as z:
        z.comment = comment
        for name, entry, how in items:
            h = zipfile.ZipInfo(name, (2023, 2, 15, 1, 4, 10))
            h.comment = b"row"
            z.writestr(h, entry, compress_type=how)
    return buf.getvalue()


def wide(raw):
    i = raw.rindex(b"PK\x05\x06")
    counts, size, pos = struct.unpack_from("<HII", raw, i+10)
    a = struct.pack("<4sQHHIIQQQQ", b"PK\x06\x06", 44, 45, 45, 0, 0, counts, counts, size, pos)
    b = struct.pack("<4sIQI", b"PK\x06\x07", 0, i, 1)
    return raw[:i]+a+b+raw[i:i+8]+b"\xff"*12+raw[i+20:]


def archive(n, streaming=False, use64=False, nested=False):
    def create(size):
        rows = [
            ("catalog/item.xml", b"<row>safe</row>\n"*1100, zipfile.ZIP_DEFLATED),
            ("asset.bin", Random(40+n).randbytes(size), zipfile.ZIP_STORED),
        ]
        if nested:
            inner = make_zip([("payload.dat", b"inner item"*40, zipfile.ZIP_STORED)])
            rows.insert(0, ("member.zip", inner, zipfile.ZIP_STORED))
        content = make_zip(rows, streaming, COMMENT)
        return (wide(content) if use64 else content), rows
    # Force the marker itself to cross the last two physical runs.
    size = 3*n-2-create(1)[0].rindex(b"PK\x05\x06")+1
    body, rows = create(size)
    assert body.rindex(b"PK\x05\x06") == 3*n-2 and len(body) < 4*n
    with zipfile.ZipFile(BytesIO(body)) as z:
        assert z.testzip() is None and z.comment == COMMENT
        assert {i.filename:z.read(i) for i in z.infolist()} == {p:b for p,b,_ in rows}
    return body, b"".join(d for _, d, _ in rows)


def image(n, body):
    assert 3*n < len(body) <= 4*n
    data = bytearray(32*n)
    for i, block in enumerate(POSITIONS):
        put(data, n, block, body[i*n:(i+1)*n])
    put(data, n, 1, leaf(n, [(0, 19, 1), (1, 12, 1)]))
    put(data, n, 3, leaf(n, [(2, 8, 1), (3, 15, 1)]))
    put(data, n, 4, node(n, 1, [(0, 1), (2, 3)]))
    assert body not in data
    return data


def disk(n):
    body, raw = archive(n)
    return image(n, body), body, raw


def inspect(exe, data, n, method, body, count=1, *extra):
    rows = check(exe, data, [*method, "--prior-block-size", n, *extra], [body]*count)
    assert len(rows) == count
    for c in rows:
        assert c["file"]["status"] == "historical" and not c["file"].get("links")
        assert c["version"] == c["provenance"] == "unknown" and c["readable"] == len(body)
        assert any(x["check"] == "ZIP archive" and x["result"] == "passed" for x in c["evidence"])
        assert any(x["check"] == "identity" and x["result"] == "unknown" for x in c["evidence"])
        assert all(x["state"] == "data" for x in c["content"])
        assert [r["length"] for r in c["content"]] == [n, n, n, len(body)-3*n]
    return rows


def layouts(exe, previous, n):
    data, body, raw = disk(n)
    for version in ([previous, exe] if previous else [exe]):
        check(version, data, ["--driver", "zip"], [])
        check(version, data, [*BASE, "--prior-block-size", n], [])
    item, = inspect(exe, data, n, TREE, body, 1, "--max-expanded", len(raw))
    assert [r["physical"]//n for r in item["content"]] == list(POSITIONS)
    put(data, n, 4, bytes(n))
    put(data, n, 2, leaf(n, [(2, 9, 1), (3, 15, 1)]))
    check(exe, data, [*TREE, "--prior-block-size", n], [])
    only, = inspect(exe, data, n, LEAVES, body)
    assert only["content"] == item["content"]
    put(data, n, 5, leaf(n, [(2, 8, 1), (3, 15, 1)]))
    put(data, n, 6, leaf(n, [(2, 8, 1), (3, 16, 1)]))
    put(data, n, 16, body[3*n:])
    copies = inspect(exe, data, n, LEAVES, body, 2)
    assert sorted(x["content"][-1]["physical"]//n for x in copies) == [15, 16]
    assert len({x["id"] for x in copies}) == 2
    assert all(any(e["check"] == "prior leaf chains" and e["result"] == "multiple"
                   for e in x["evidence"]) for x in copies)
    print("ET07h layout", n, len(body), len(raw), len(copies), flush=True)


def controls(exe, n):
    data, body, raw = disk(n)
    tries = 0

    def reject(buf, *args):
        nonlocal tries
        assert not check(exe, buf, [*TREE, "--prior-block-size", n, *args], [])
        tries += 1

    def at(pos):
        return POSITIONS[pos//n]*n+pos%n

    c = body.index(b"PK\x01\x02")
    end = 3*n-2
    for p in (0, 31, 63, n+17, 2*n+3, c, c+16, c+42, c+47, end+1, end+9, end+16):
        wrong = data.copy()
        wrong[at(p)] ^= 0x20
        reject(wrong)
        reject(data, "--gap", f"{at(p)}:1")
    # Directory comments and archive comments are not protected by a
    # member's CRC. The entire candidate must still be readable.
    for p in (end-1, len(body)-1):
        reject(data, "--gap", f"{at(p)}:1")
    for page in (1, 3, 4):
        reject(data,"--gap",f"{page*n}:1")
    for where, value in (
        (4, node(n, 1, [(0, 1), (2, 4)])),
        (4, node(n, 1, [(0, 1), (1, 3)])),
        (3, leaf(n, [(2, 8, 1), (3, 12, 1)])),
        (3, leaf(n, [(2, 8, 1), (3, 4, 1)])),
        (3, leaf(n, [(2, 8, 1), (3, 15, 32769)])),
        (1, leaf(n, [(0, 19, 1), (1, 12, 32769)])),
        (1, leaf(n, [(0, 19, 1)])),
    ):
        wrong = data.copy()
        put(wrong,n,where,value)
        reject(wrong)
    reject(data,"--max-record",len(body)-1)
    reject(data,"--max-expanded",len(raw)-1)
    reject(data,"--read",f"0:{19*n}")
    check(exe, data, [*TREE, "--prior-block-size", n, "--directory", "catalog"], [])
    check(exe, data, [*TREE, "--prior-block-size", n, "--match-sha256", digest(raw)], [])
    inspect(exe, data, n, TREE, body, 1, "--match-sha256", digest(body))
    print("ET07h controls", n, tries, 2, 1, flush=True)


def alternate(exe):
    n = 4096
    for streamed in (False, True):
        for use64 in (False, True):
            body, raw = archive(n, streamed, use64, True)
            data = image(n, body)
            one, = inspect(exe,data,n,TREE,body)
            name = "zip64" if use64 else "zip"
            assert any(e["check"]=="ZIP archive" and f" {name} " in e["reason"] for e in one["evidence"])
            put(data,n,4,bytes(n))
            inspect(exe,data,n,LEAVES,body)
            # Nested bytes remain intact when the outer payload is lost.
            wrong = data.copy()
            wrong[12*n+4] ^= 1
            assert not check(exe,wrong,[*LEAVES,"--prior-block-size",n],[])
            with zipfile.ZipFile(BytesIO(body)) as outer:
                inner = outer.read("member.zip")
            assert inner in wrong
            if streamed:
                broken = data.copy()
                broken[19*n+body.index(b"PK\x07\x08")+6] ^= 1
                assert not check(exe,broken,[*LEAVES,"--prior-block-size",n],[])
            if use64:
                broken = data.copy()
                broken[8*n+body.rindex(b"PK\x06\x07")%n+8] ^= 1
                assert not check(exe,broken,[*LEAVES,"--prior-block-size",n],[])
    print("ET07h variants", 8, 4, 2, 2, flush=True)


def endings(n):
    # In streamed STORE mode the local header gives no size or CRC. A
    # longer member can contain the first descriptor and directory as
    # ordinary data. Construct two independently readable archives.
    name = "piece.dat"
    raw = b"a measurable item"*8
    short = make_zip([(name, raw, 0)], True)
    header = 30+len(name)
    longer = short[header:]+b"other-data"*200
    long = make_zip([(name, longer, 0)], True)
    assert long.startswith(short) and len(short) < n and 2*n < len(long) < 3*n
    for archive, want in ((short,raw),(long,longer)):
        with zipfile.ZipFile(BytesIO(archive)) as z:
            assert z.read(name)==want
    data = bytearray(20*n)
    put(data,n,1,leaf(n, [(0,6,3)]))
    for i in range(3):
        put(data,n,6+i,long[i*n:(i+1)*n])
    return data,short,long,raw


def ambiguous(exe):
    n = 1024
    data, short, long, raw = endings(n)
    for method in (TREE, LEAVES):
        base = [*method, "--prior-block-size", n, "--allow-partial"]
        for extra in ([], ["--max-record",len(short)], ["--gap",f"{7*n}:1"], ["--max-expanded",len(raw)]):
            cs = check(exe,data,[*base,*extra],[])
            visible = [short] if extra else [short,long]
            assert sorted(c["file"]["size"] for c in cs) == list(map(len, visible))
            assert all(c["file"]["require_digest"] and c["disposition"]=="withheld" for c in cs)
            for c in cs:
                check(exe,data,[*base,*extra,"--candidate",c["id"]],[])
            for value in (short, long, b"not this"):
                check(exe,data,[*base,*extra,"--match-sha256",digest(value)],[value] if value in visible else [])
        print("ET07h boundaries", method[-1], 4, 5, 5, 7, flush=True)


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
        print("ET07h plans", len(bad), flush=True)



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
            print("ET07h restart", mode, 4, 2, 6, flush=True)





if __name__ == "__main__":
    require_lab()
    binary = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3 else None
    ambiguous(binary)
    alternate(binary)
    for step in SIZES:
        layouts(binary, prior, step)
    for step in (1024,4096,65536):
        controls(binary,step)
    plans(binary,prior)
    if worker := os.environ.get("DRE_RESTART_TEST"):
        restart(binary,Path(worker).resolve(),prior)

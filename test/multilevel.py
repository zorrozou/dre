"""ET03h. Independently score dense and sparse legacy indirect files."""
from hashlib import shake_256
from pathlib import Path
from tempfile import TemporaryDirectory
import sys

from acceptance import digest
from baseline import run_one, store_image
from copylimit import PART
from extmeta import inode, put32, u32
from extstructure import upgrade
from heldmodes import MODES, OLD, originals
from journalring import be
from orphans import snapshot
from preview import Pair
from releasedmodes import JOURNAL, adjust_inode, issue, retained, update
from xfsphases import require_lab

TYPES = ("double1k", "double2k", "double4k", "sparse2k", "deep1k")


def original(kind, b):
    # Different derivation from the fixture. The last two sparse writes
    # occupy the first position and the fourth entry in the next leaf.
    if kind.startswith("double"):
        total = (17+b//2)*b-37
        return shake_256(b"double").digest(total), 0
    start = {"sparse2k": 524, "deep1k": 65804}[kind]
    body = bytearray((start+b//4+4)*b-37)
    for offset, value in ((0, 1), (11*b, 2), (start*b, 3), (len(body)-b+37, 4)):
        width = min(b, len(body)-offset)
        body[offset:offset+width] = bytes([value])*width
    return bytes(body), len(body)-(4*b-37)


def older(paths, kind, later, truth):
    if not paths:
        return
    evidence, runner, old = paths
    assert digest(old.read_bytes()) == OLD
    with TemporaryDirectory(dir=evidence) as tmp:
        img = store_image(Path(tmp), "input", later, truth, sparse=True)
        for mode in MODES:
            result = run_one(img, "old-"+mode, [runner, old, "--"+mode, "$OUT", "$INPUT"], truth,
                             lambda s: not s.endswith((".csv", ".json", ".jsonl", ".log")), create=True)
            assert result["exit"] == 0 and not result["confirmed"]
            print("ET03h old", kind, mode, result["exit"], len(result["confirmed"]), flush=True)

def inspect(exe, kind, previous=None, paths=()):
    raw, ids = snapshot(kind+"-pair")
    assert len(raw) == 128 << 20
    before, later = raw[:64 << 20], raw[64 << 20:]
    del raw
    b = 1024 << u32(before, 1024+24)
    truth = originals(kind, b)
    truth["large"], holes = original(kind, b)
    older(paths, kind, later, truth)
    key = str(ids["large"])
    expected = sorted((str(ids[k]), 0, v) for k, v in truth.items())
    rest = [v for v in expected if v[0] != key]
    with TemporaryDirectory() as tmp:
        j = Pair(exe, Path(tmp), before)
        _, _, held = issue(j, ("--driver", "ext4", "--method", "orphan"))
        assert sorted(held) == [v for v in expected if v[0] != str(ids["closed"])]
    with TemporaryDirectory() as tmp:
        j = Pair(exe, Path(tmp), later)
        for opts in (JOURNAL, ("--driver", "ext4")):
            p, r, got = issue(j, opts)
            assert r["summary"]["status"] == "completed" and sorted(got) == expected, (
                kind, opts, [(n, o, len(v)) for n, o, v in got], r["summary"])
            assert j.run(p, "resume")["receipts"] == r["receipts"]
            item, = [x for x in r["candidates"] if x["file"]["key"]["object"] == key]
            proof, = [z for z in item["evidence"] if z["check"] == "indirect ownership"]
            depth = 3 if kind == "deep1k" else 2
            pages = 3 if kind == "sparse2k" else 4
            assert proof["result"] == "matched" and f"{pages} indirect pages to depth {depth}" in proof["reason"]
            assert sum(v["length"] for v in item["content"] if v["state"] == "known_zero") == holes
        assert j.src.read_bytes() == later
    old_bytes = 12*b if not holes else (12+b//4+(b//4)**2*(kind == "deep1k"))*b
    if previous:
        with TemporaryDirectory() as tmp:
            j = Pair(previous, Path(tmp), later)
            p, r, got = issue(j, (*JOURNAL, PART))
            assert r["summary"]["status"] == "partial" and sorted(x for x in got if x[0] != key) == rest
            partial(got, key, rest, truth, old_bytes)
            print("ET03h previous", kind, old_bytes, len(truth["large"])-old_bytes, flush=True)
    print("ET03h case", kind, b, 4, sum(map(len, truth.values())), len(truth["large"]),
          holes, len(truth["large"])-old_bytes, flush=True)
    if previous and kind == "double1k":
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            image = root / "ordinary"
            image.write_bytes(before)
            image.chmod(0o400)
            spec = dict(members=[dict(id="data", path=str(image))], target="data")
            upgrade(exe, previous, root, "ext4", spec,
                    [*truth.values(), shake_256(b"stable").digest(5237)], old_version="19")
            assert image.read_bytes() == before
    controls(exe, kind, before, later, b, ids, key, truth, rest, old_bytes)


def variations(before, later, b, ids):
    # Test journal is new, not yet wrapped and fits the first indirect page.
    log = inode(later, 8)
    assert not u32(later, log+32) & 0x80000
    pages = [u32(later, log+40+i*4) for i in range(12)]
    head = be(later, pages[0]*b+88)
    assert 12 < head < 12+b//4
    more = u32(later, log+88)*b
    pages.extend(u32(later, more+4*i) for i in range(head-11))
    assert len(set(pages)) == len(pages)
    records = retained(later, b, pages)
    slot = inode(before, ids["large"])
    target, off = divmod(slot, b)
    top = u32(before, slot+96) or u32(before, slot+92)
    seq, = [s for s, no in records if no == top]
    record = records[seq, target]
    branch = u32(before, top*b) if u32(before, slot+96) else top
    left, right = (u32(before, branch*b+i) for i in (0, 4))
    assert top and branch and left and right
    for no in {top, branch, left, right}:
        page = records[seq, no][2]
        assert later[page:page+b] == before[no*b:(no+1)*b]
    for field in (4, 28, 40, 96 if top != branch else 92, 100):
        buf = bytearray(later)
        buf[record[2]+off+field] ^= 1
        adjust_inode(buf, ids, b, record, off)
        yield "inode-"+str(field), buf
    first = u32(before, slot+40)
    for label, no, idx, pointer in (
            ("loop", top, 0, top),
            ("missing", branch, 0, 0),
            ("repeat", branch, 1, left),
            ("reused", left, 0, first),
            ("alias", left, 0, right),
            ("reserved", left, 0, pages[0]),
            ("past-disk", left, 0, len(later)//b),
            ("past-eof", right, b//4-1, first),
            ("extra-leaf", branch, 2, right)):
        buf = bytearray(later)
        rec = records[seq, no]
        pos = rec[2]+4*idx
        assert u32(buf, pos) != pointer
        put32(buf, pos, pointer)
        update(buf, b, rec)
        yield label, buf


def partial(got, key, rest, truth, limit):
    assert sorted(x for x in got if x[0] != key) == rest
    offset = 0
    for n, pos, data in sorted(got):
        if n == key:
            assert offset == pos and truth["large"][pos:pos+len(data)] == data
            offset += len(data)
    assert offset == limit, (offset, limit)


def controls(exe, kind, before, later, b, ids, key, truth, rest, old_bytes):
    total = 0
    for label, raw in variations(before, later, b, ids):
        print("variant", kind, label, flush=True)
        with TemporaryDirectory() as tmp:
            j = Pair(exe, Path(tmp), raw)
            _, r, got = issue(j, (*JOURNAL, PART))
            assert r["summary"]["status"] == "partial", (kind, label, r["summary"])
            assert not any(z["check"] == "indirect ownership" for x in r["candidates"] for z in x["evidence"])
            partial(got, key, rest, truth, old_bytes)
            assert j.src.read_bytes() == raw
        total += 1
    assert total == 14
    print("ET03h controls", kind, total, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    args = [Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0, 1, 3, 4)
    previous = args.pop(0) if len(args) in (1, 4) else None
    for kind in TYPES:
        inspect(exe, kind, previous, args)

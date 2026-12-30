"""ET03r. One external extent leaf, edits after unlink and release."""
from hashlib import shake_256
import os
from pathlib import Path
from tempfile import TemporaryDirectory
import sys

from acceptance import digest
from ext4 import CURRENT_EXT4, tool
from extmeta import crc, fix_inode, inode, inode_seed, put16, put32, u16, u32
from heldmodes import originals
from opened_data import DEFAULT, KINDS, PROOF, reseal_bitmap, versions
from opened_fragments import earlier, revoked
from orphans import snapshot
from preview import Pair
from releasedmodes import JOURNAL, adjust_inode, be, issue, physical_pages, update
from restart import Job, snapshot as outputs
from xfsphases import require_lab

CHECK = "post-unlink extent leaf"


def layout(raw, stages, b, no):
    _, first, change, final, release, pages = stages
    page = u32(raw, first[2]+56)
    assert page and not u32(raw, first[2]+60)
    for _, _, at in (first, change, final):
        assert u16(raw, at+46) == 1 and u16(raw, at+42) == 1
        assert raw[at+40:at+100] == raw[first[2]+40:first[2]+100]
    at = release[2]
    assert u16(raw, at+46) == u16(raw, at+42) == u32(raw, at+28) == 0
    assert raw[at+52:at+100] == raw[first[2]+52:first[2]+100]
    records = sorted((s, r) for (s, n), r in pages.items() if n == page)
    assert records[0][0] < first[0] and records[-1][0] <= final[0]
    at = records[-1][1][2]
    capacity = (b-12)//12
    tail = at+12+12*capacity
    assert u16(raw, at) == 0xf30a and u16(raw, at+4) == capacity and not u16(raw, at+6)
    assert u32(raw, tail) == crc(raw[at:tail], inode_seed(raw, no))
    spans = []
    size = u32(raw, final[2]+4)
    for p in range(at+12, at+12+12*u16(raw, at+2), 12):
        logical = u32(raw, p)*b
        physical = (u32(raw, p+8)+(u16(raw, p+6)<<32))*b
        n = min(u16(raw, p+4)*b, size-logical)
        assert logical == sum(v[2] for v in spans) and n > 0 and physical
        assert not physical <= page*b < physical+n
        spans.append((logical, physical, n))
    assert size == sum(v[2] for v in spans) and len(spans) >= 5
    journal = physical_pages(raw)
    base = journal[0]*b
    width = 8 if be(raw, base+40)&2 else 4
    revokes = []
    for target in journal[1:be(raw, base+88)]:
        p = target*b
        if be(raw, p) != 0xc03b3998 or be(raw, p+4) != 5:
            continue
        for q in range(p+16, p+be(raw, p+12), width):
            if int.from_bytes(raw[q:q+width], "big") == page:
                revokes.append((be(raw, p+8), p, q, width))
    assert len(revokes) == 1 and revokes[0][0] == release[0]
    return page, spans, records, revokes[0]


def sample(what, k):
    kind = f"leaf-{what}{k}k"
    raw, ids = snapshot(kind+"-pair")
    assert len(raw) == 128<<20
    held, later = raw[:64<<20], raw[64<<20:]
    del raw
    b = k*1024
    assert 1024 << u32(later, 1048) == b
    step = {"data":0, "grow":111, "append":b+111, "shrink":-b-111, "reduce":-b-111}[what]
    body = shake_256(b"large" if what == "shrink" else b"write\x02").digest(161201+2*step)
    truth = originals(kind, b)
    truth["large"] = body
    stages = versions(later, ids, b)
    page, spans, records, revoke = layout(later, stages, b, ids["large"])
    assert len(spans) in (10, 11, 12)
    for source in (held, later):
        assert b"".join(source[p:p+n] for _, p, n in spans) == body
    return kind, ids, b, held, later, truth, stages, page, spans, records, revoke


def exercise(exe, prior, paths, what, k):
    kind, ids, b, held, later, truth, stages, page, spans, records, revoke = sample(what, k)
    plain = compare_open(exe, prior, paths, what, kind, ids, b, held, later,
                         truth, stages, spans, CHECK, "leaf")
    conflict = len(plain) < len(truth)
    print("leaf layout", kind, len(spans), len(records), int(bool(conflict)), flush=True)
    print("ET03r exact", kind, len(truth["large"]), len(truth), sum(map(len, truth.values())), flush=True)
    if what == "append":
        controls(exe, kind, later, ids, b, stages, page, spans, records, revoke, truth)
        if k == 2:
            interruptions(exe, prior, later, plain)


def compare_open(exe, prior, paths, what, kind, ids, b, held, later,
                 truth, stages, spans, check, tag):
    key, closed = str(ids["large"]), str(ids["closed"])
    expected = sorted((str(ids[name]), 0, body) for name, body in truth.items())
    body = truth["large"]
    conflict = revoked(later, b, stages, ids["closed"])
    plain = [v for v in expected if not conflict or v[0] != closed]
    others = [v for v in plain if v[0] != key]
    baseline = earlier(paths, kind, later, truth, tag=tag)
    with TemporaryDirectory() as tmp:
        j = Pair(exe, Path(tmp), held)
        _, _, got = issue(j, (*DEFAULT, "--method", "orphan"))
        assert sorted(got) == [v for v in expected if v[0] != closed]
        assert j.src.read_bytes() == held
    if prior:
        with TemporaryDirectory() as tmp:
            j = Pair(prior, Path(tmp), later)
            for opts in (DEFAULT, JOURNAL):
                _, r, got = issue(j, opts)
                assert sorted(got) == others and r["summary"]["status"] == "partial"
            assert j.src.read_bytes() == later
        print("old",tag, kind, len(others), sum(len(v[2]) for v in others), flush=True)
    with TemporaryDirectory() as tmp:
        j = Pair(exe, Path(tmp), later)
        for opts in (DEFAULT, (*JOURNAL, "--save-index")):
            p, r, got = issue(j, opts)
            assert sorted(got) == plain and r["summary"]["status"] == "completed"
            c, = [c for c in r["candidates"] if c["file"]["key"]["object"] == key]
            obj = c["file"]
            assert obj["key"]["snapshot"] == f"jbd2-{stages[3][0]:08x}" and not obj.get("links")
            assert c["readable"] == len(body) and c["grade"] == "mapped"
            notes = {v["check"]: v for v in c["evidence"]}
            assert notes[PROOF]["result"] == "matched" and "2 version changes" in notes[PROOF]["reason"]
            assert notes[check]["result"] == "matched" and notes[check]["reason"].startswith(f"{len(spans)} ")
            assert notes["historical ownership"]["result"] == "unknown"
            assert notes["historical index"]["result"] == "resolved"
            assert ("intermediate extent versions" in notes) == (what == "reduce")
            assert obj["runs"] == [dict(offset=a, length=n, physical=p, state="data", member="data") for a, p, n in spans]
            assert j.run(p, "resume")["receipts"] == r["receipts"]
        reuse = (*JOURNAL, "--from-index", r["summary"]["index_id"], "--object", key)
        _, _, got = issue(j, reuse)
        assert got == [(key, 0, body)]
        _, _, refused = issue(j, (*reuse, "--directory", "previous", "--match-sha256", digest(body)))
        assert not refused
        if conflict:
            _, _, got = issue(j, (*JOURNAL, "--from-index", r["summary"]["index_id"],
                                  "--match-sha256", digest(truth["closed"])))
            assert got == [(closed, 0, truth["closed"])]
        assert j.src.read_bytes() == later
    if baseline is not None:
        assert baseline <= set(truth)
        print(tag,"compared", kind, len(baseline), int(bool(conflict) and "closed" in baseline), flush=True)
    return plain


def controls(exe, kind, raw, ids, b, stages, page, spans, records, revoke, truth):
    within, first, change, final, release, _ = stages
    no = ids["large"]
    key = str(no)
    assert len(records) == 3 and [s for s, _ in records[1:]] == [change[0], final[0]]
    body = truth["large"]
    rejected = 0
    partial = ("--allow-partial", "--join-fragments")

    def run(buf, *args):
        with TemporaryDirectory() as tmp:
            j = Pair(exe, Path(tmp), buf)
            _, r, got = issue(j, (*JOURNAL, *args))
            assert j.src.read_bytes() == buf
            for name in ("short", "empty"):
                assert (str(ids[name]), 0, truth[name]) in got
            assert all(obj in {str(ids[n]) for n in truth} for obj, _, _ in got)
            return sorted((off, v) for obj, off, v in got if obj == key), r

    def refuse(buf):
        nonlocal rejected
        got, r = run(buf, *partial)
        assert not got, (kind, rejected)
        assert not any(note["check"] == CHECK for c in r["candidates"] or ()
                       if c["file"]["key"]["object"] == key for note in c["evidence"])
        rejected += 1

    for row, pos in ((first, 56), (change, 52), (change, 42), (change, 60),
                     (change, 28), (final, 46), (final, 62), (release, 56)):
        buf = bytearray(raw)
        buf[row[2]+pos] ^= 1
        adjust_inode(buf, ids, b, row[1], within)
        if row == release:
            buf[inode(raw, no)+pos] ^= 1
            fix_inode(buf, no)
        refuse(buf)
    tail = 12+12*((b-12)//12)
    for _, rec in records:
        at = rec[2]
        for field in ("crc", "length", "logical", "page", "overlap", "swap", "reserved", "fanout"):
            buf = bytearray(raw)
            if field == "crc":
                buf[at+tail] ^= 1
            elif field == "length":
                put16(buf, at+16, 2)
            elif field == "logical":
                put32(buf, at+24, 4)
            elif field == "page":
                put32(buf, at+20, page)
            elif field == "overlap":
                put32(buf, at+20, u32(buf, at+32))
            elif field == "swap":
                left, right = u32(buf, at+20), u32(buf, at+32)
                put32(buf, at+20, right)
                put32(buf, at+32, left)
            elif field == "reserved":
                put16(buf, at+16, 0x8003)
            else:
                put16(buf, at+4, u16(buf, at+4)-1)
            if field != "crc":
                put32(buf, at+tail, crc(buf[at:at+tail], inode_seed(buf, no)))
            update(buf, b, rec)
            refuse(buf)
    for target in (page, spans[0][1]//b, spans[-1][1]//b):
        buf = bytearray(raw)
        reseal_bitmap(buf, b, stages, release[0], target, 0, False)
        refuse(buf)
    _, revoke_base, addr, width = revoke
    buf = bytearray(raw)
    buf[addr:addr+width] = (len(raw)//b-1).to_bytes(width, "big")
    tail = revoke_base+b-4
    buf[tail:tail+4] = bytes(4)
    buf[tail:tail+4] = crc(buf[revoke_base:tail+4], crc(buf[1128:1144])).to_bytes(4, "big")
    refuse(buf)
    assert rejected == 36
    print("ET03r refused", kind, rejected, flush=True)

    # The present-day index block is free. Only committed copies can
    # establish the mapping, even if the current location has been reused.
    buf = bytearray(raw)
    buf[page*b:(page+1)*b] = b"Q"*b
    assert run(buf)[0] == [(0, body)]
    assert run(raw, "--gap", f"{page*b}:1")[0] == [(0, body)]
    for logical, physical, n in (spans[1], spans[-2]):
        assert n >= 2*b
        expected = [(0, body[:logical]), (logical+b, body[logical+b:])]
        assert run(raw, *partial, "--gap", f"{physical}:{b}")[0] == expected
        with TemporaryDirectory() as tmp:
            disk = Path(tmp)/"busy"
            disk.write_bytes(raw)
            tool("debugfs", "-w", "-R", f"setb {physical//b}", disk)
            changed = bytearray(disk.read_bytes())
            changed[physical:physical+b] = b"X"*b
            assert run(changed, *partial)[0] == expected
    with TemporaryDirectory() as tmp:
        j = Pair(exe, Path(tmp), raw)
        _, r, got = issue(j, (*JOURNAL, "--gap", f"{records[-1][1][2]+16}:1", *partial))
        # The gap may break the contiguous transaction chain for
        # several objects. No output may cross it.
        assert not any(o == key for o, _, _ in got)
        assert r["summary"]["status"] == "partial"
        assert all((o, off, data) in [(str(ids[name]), 0, data0) for name, data0 in truth.items()]
                   for o, off, data in got)
        print("leaf tx gap", kind, len(got), flush=True)
    print("ET03r gaps", kind, 2, 2, 2, 1, flush=True)


def interruptions(exe, prior, raw, plain, *, version="37", tag="ET03r", label="leaf"):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        path = root/"frozen"
        path.write_bytes(raw)
        path.chmod(0o400)
        spec = dict(members=[dict(id="data", path=str(path))], target="data")
        if prior:
            j = Job(exe, None, root/"upgrade", spec, JOURNAL)
            pairs = []
            for binary, expected_version in ((prior, version), (exe, CURRENT_EXT4)):
                j.exe = binary
                p = j.plan("--list-only", "--save-index")
                idx = j.call("run", p)["index_id"]
                assert j.report(p)["filesystems"][0]["driver"] == dict(name="ext4", version=expected_version)
                pairs.append((p, idx))
            assert pairs[0][1] != pairs[1][1] and pairs[0][0]["id"] != pairs[1][0]["id"]
            for binary, (p, idx) in zip((exe, prior), pairs, strict=True):
                j.exe = binary
                j.call("resume", p, fail=True)
                j.call("run", j.plan("--from-index", idx), fail=True)
                assert not list(j.out.iterdir())
            print("open", label, "upgrade", version, CURRENT_EXT4, 4, flush=True)
        if worker := os.getenv("DRE_RESTART_TEST"):
            for point in ("filesystem-batch", "index-loaded", "published", "receipt"):
                j = Job(exe, worker, root/point, spec, JOURNAL)
                src = j.plan("--list-only", "--save-index")
                idx = j.call("run", src)["index_id"]
                saved = j.preserve(src)
                assert not saved[2]
                p = j.plan() if point == "filesystem-batch" else j.plan("--from-index", idx)
                j.stop(p, point)
                first = None
                for _ in range(2):
                    j.call("resume", p)
                    r = j.report(p)
                    assert sorted(j.files(p, r)) == sorted(v for _, _, v in plain)
                    assert j.preserve(src) == saved
                    current = outputs(j.output(p))
                    assert first is None or first == current
                    first = current
            print(tag, "exits", 4, 8, flush=True)
        assert path.read_bytes() == raw


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    args = [Path(p).resolve(strict=True) for p in sys.argv[2:]]
    assert len(args) in (0, 1, 3, 4)
    old = args.pop(0) if len(args) in (1, 4) else None
    for op in KINDS:
        for size in (1, 2, 4):
            exercise(exe, old, args, op, size)

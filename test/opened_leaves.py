"""ET03s. Post-unlink edits across multiple journalled extent leaves."""
from hashlib import shake_256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from extmeta import crc, fix_inode, inode, inode_seed, put16, put32, u16, u32
from heldmodes import originals
from opened_data import KINDS, reseal_bitmap, versions
from opened_leaf import compare_open, interruptions
from orphans import snapshot
from preview import Pair
from releasedmodes import JOURNAL, adjust_inode, be, issue, physical_pages, update
from xfsphases import require_lab

CHECK = "post-unlink extent tree"


def base_case(what, k):
    kind = f"leaves-{what}{k}k"
    raw, ids = snapshot(kind+"-pair")
    assert len(raw) == 128<<20
    held, later = raw[:64<<20], raw[64<<20:]
    b = k*1024
    length = min(476, 2*((b-12)//12)+36)*b-77
    step = {"data":0, "grow":111, "append":b+111, "shrink":-b-111, "reduce":-b-111}[what]
    truth = originals(kind, b)
    truth["large"] = shake_256(b"large" if what == "shrink" else b"write\x02").digest(length+2*step)
    stages = versions(later, ids, b)
    return kind, ids, b, held, later, truth, stages


def tree_pages(raw, inode_no, block, stages):
    _, first, change, final, release, journal = stages
    at = first[2]
    depth = u16(raw, at+46)
    assert depth in (1, 2)
    for _, _, pos in (change, final):
        assert raw[pos+40:pos+100] == raw[at+40:at+100]
    assert raw[release[2]+52:release[2]+100] == raw[at+52:at+100]
    pages = {}
    tail = 12+12*((block-12)//12)
    seed = inode_seed(raw, inode_no)
    spans = []
    body = u32(raw, final[2]+4)

    def visit(pos, level, start):
        n = u16(raw, pos+2)
        assert n and u16(raw, pos) == 0xf30a and u16(raw, pos+6) == level and u32(raw, pos+8) == 0
        for p in range(pos+12, pos+12+n*12, 12):
            logical = u32(raw, p)
            assert p != pos+12 or logical == start
            if level:
                child = u32(raw, p+4)
                assert not u16(raw, p+8) and child not in pages
                rows = sorted((s, r) for (s, nr), r in journal.items() if nr == child and s <= final[0])
                assert rows and rows[0][0] < first[0]
                for _, r in rows:
                    base = r[2]
                    assert u32(raw, base+tail) == crc(raw[base:base+tail], seed)
                pages[child] = (level-1, p, rows)
                visit(rows[-1][1][2], level-1, logical)
                continue
            size = min(u16(raw, p+4)*block, body-logical*block)
            offset = u32(raw, p+8)*block
            assert offset and size > 0 and sum(v[2] for v in spans) == logical*block
            spans.append((logical*block, offset, size))
    visit(at+40, depth, 0)
    assert sum(v[2] for v in spans) == body
    slots = physical_pages(raw)
    base = slots[0]*block
    width = 8 if be(raw, base+40)&2 else 4
    revoked = {}
    for target in slots[1:be(raw, base+88)]:
        p = target*block
        if be(raw, p) != 0xc03b3998 or be(raw, p+4) != 5:
            continue
        for q in range(p+16, p+be(raw, p+12), width):
            page = int.from_bytes(raw[q:q+width], "big")
            if page in pages:
                assert page not in revoked and be(raw, p+8) == release[0]
                revoked[page] = (p, q, width)
    assert pages.keys() == revoked.keys()
    return depth, pages, spans, revoked


def exercise(exe, prior, paths, what, k):
    kind, ids, b, held, later, truth, stages = base_case(what, k)
    depth, tree, spans, revokes = tree_pages(later, ids["large"], b, stages)
    body = truth["large"]
    for raw in (held, later):
        assert b"".join(raw[p:p+n] for _, p, n in spans) == body
    assert 2 <= len(tree) <= 16 and len(spans) > (b-12)//12
    assert all(not any(p <= page*b < p+n for p0, p, n in spans) for page in tree)
    plain = compare_open(exe, prior, paths, what, kind, ids, b, held, later,
                         truth, stages, spans, CHECK, "leaves")
    assert len(plain) == 4
    print("tree geometry", kind, depth, len(tree), len(spans), flush=True)
    print("ET03s exact", kind, len(body), len(plain), sum(map(len, truth.values())), flush=True)
    if what == "append":
        controls(exe, kind, later, ids, b, stages, tree, spans, revokes, truth)
        if k == 2:
            interruptions(exe, prior, later, plain, version="39", tag="ET03s", label="leaves")


def controls(exe, kind, raw, ids, b, stages, tree, spans, revokes, truth):
    within, first, change, final, release, _ = stages
    no = ids["large"]
    key = str(no)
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
    branches = [p for p in tree if tree[p][0]]
    leaves = [p for p in tree if not tree[p][0]]
    assert len(leaves) >= 2
    # The two outer leaves must not claim each other's content or the
    # address of an index block. Recompute both checksums so that inner
    # structure, allocation and split keys are still exercised.
    for page in (leaves[0], leaves[-1]):
        _, _, rows = tree[page]
        other = leaves[-1] if page == leaves[0] else leaves[0]
        cross = tree[other][2][-1][1][2]
        records = [rows[0]] if len(rows)==1 else [rows[0], rows[-1]]
        for _, rec in records:
            at = rec[2]
            for field in ("crc", "length", "split", "metadata", "alias", "reserved", "fanout", "empty"):
                buf = bytearray(raw)
                if field == "crc":
                    buf[at+tail] ^= 1
                elif field == "length":
                    put16(buf, at+16, 0)
                elif field == "split":
                    put32(buf, at+12, u32(buf, at+12)+1)
                elif field == "metadata":
                    put32(buf, at+20, other)
                elif field == "alias":
                    put32(buf, at+20, u32(buf, cross+20))
                elif field == "reserved":
                    put16(buf, at+16, u16(buf, at+16)+32768)
                elif field == "empty":
                    put16(buf, at+2, 0)
                else:
                    put16(buf, at+4, u16(buf, at+4)-1)
                if field != "crc":
                    put32(buf, at+tail, crc(buf[at:at+tail], inode_seed(buf, no)))
                update(buf, b, rec)
                refuse(buf)

    # Place a self-reference, a repeated child, an altered pivot and
    # nonzero unused fields on a branch or at the inode root.
    if branches:
        branch = branches[0]
        _, rec = tree[branch][2][0]
        at = rec[2]
        for offset, value in ((16, branch), (28, leaves[0]), (24, 1), (22, 1)):
            buf = bytearray(raw)
            if offset == 22:
                put16(buf, at+offset, value)
            else:
                put32(buf, at+offset, value)
            put32(buf, at+tail, crc(buf[at:at+tail], inode_seed(buf, no)))
            update(buf, b, rec)
            refuse(buf)
    else:
        for offset, value in ((56, leaves[-1]), (68, leaves[0]), (64, 1), (74, 1)):
            buf = bytearray(raw)
            if offset == 74:
                put16(buf, final[2]+offset, value)
            else:
                put32(buf, final[2]+offset, value)
            adjust_inode(buf, ids, b, final[1], within)
            refuse(buf)

    # Account for every index page at release, including pages in a
    # different block group. Replace one revoke at a time.
    for page, (pos, addr, width) in revokes.items():
        buf = bytearray(raw)
        buf[addr:addr+width] = (len(raw)//b-1).to_bytes(width, "big")
        end = pos+b-4
        buf[end:end+4] = bytes(4)
        buf[end:end+4] = crc(buf[pos:end+4], crc(buf[1128:1144])).to_bytes(4, "big")
        refuse(buf)
        buf = bytearray(raw)
        reseal_bitmap(buf, b, stages, release[0], page, 0, False)
        refuse(buf)
    for _, physical, _ in (spans[0], spans[-1]):
        buf = bytearray(raw)
        reseal_bitmap(buf, b, stages, release[0], physical//b, 0, False)
        refuse(buf)
    assert rejected >= 38+2*len(tree)
    print("tree failures", kind, rejected, len(tree), flush=True)
    print("ET03s refused", kind, "all nodes", flush=True)

    # All index blocks may have changed or disappeared on the current
    # disk. None may substitute for missing historical proof.
    buf = bytearray(raw)
    gaps = []
    for page in tree:
        buf[page*b:(page+1)*b] = b"Q"*b
        gaps.extend(("--gap", f"{page*b}:1"))
    assert run(buf)[0] == [(0, body)]
    assert run(raw, *gaps)[0] == [(0, body)]
    for logical, physical, n in (spans[1], spans[-3]):
        assert n >= 100 and logical > 0
        at = logical+17
        expected = [(0, body[:at]), (at+73, body[at+73:])]
        assert run(raw, *partial, "--gap", f"{physical+17}:73")[0] == expected
    for page in (leaves[0], leaves[-1]):
        at = tree[page][2][-1][1][2]
        with TemporaryDirectory() as tmp:
            j = Pair(exe, Path(tmp), raw)
            _, r, got = issue(j, (*JOURNAL, "--gap", f"{at+13}:1", *partial))
            assert not any(o == key for o, _, _ in got)
            assert r["summary"]["status"] == "partial" and j.src.read_bytes() == raw
            assert all((o, off, data) in [(str(ids[name]), 0, x) for name, x in truth.items()]
                       for o, off, data in got)
    print("ET03s gaps", kind, 2, 2, 2, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    args = [Path(p).resolve(strict=True) for p in sys.argv[2:]]
    assert len(args) in (0, 1, 3, 4)
    old = args.pop(0) if len(args) in (1, 4) else None
    for op in KINDS:
        for size in (1, 2, 4):
            exercise(exe, old, args, op, size)

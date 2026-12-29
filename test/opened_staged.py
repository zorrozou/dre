"""ET03q. Two separately confirmed writes to an open unlinked file."""
from hashlib import shake_256
from pathlib import Path
from tempfile import TemporaryDirectory
import sys

from acceptance import digest
from extmeta import fix_inode, inode, u16, u32
from heldmodes import originals
from opened_data import reseal_bitmap, versions
from opened_filled import FILLED, blocks, verify_outputs
from opened_reservations import rows
from orphans import snapshot
from preview import Pair
from releasedmodes import JOURNAL, adjust_inode, issue
from xfsphases import require_lab


KINDS = ("head", "back", "short", "sparse", "join", "finish")
TAG = "ET03q"
SIZE = 161201


def sample(what, k):
    kind = f"staged-{what}{k}k"
    b = k*1024
    raw, ids = snapshot(kind+"-pair")
    assert len(raw) == 128 << 20
    held, after = raw[:64 << 20], raw[64 << 20:]
    del raw
    truth = originals(kind, b)
    data = bytearray(SIZE)
    start, stop = (2*b, 4*b) if what == "sparse" else (0, 9*b)
    data[start:stop] = shake_256(b"large").digest(SIZE)[start:stop]
    lo, hi = (7*b, 30*b) if what == "sparse" else (9*b, SIZE)
    first, last = (lo, lo+3*b), (hi-2*b, hi)
    writes = {
        "back": (last, first),
        "short": ((lo+53, lo+126), (hi-150, hi-77)),
        "join": (first, (lo+3*b, lo+6*b)),
        "finish": (first, (lo+3*b, hi)),
    }.get(what, (first, last))

    stages = versions(after, ids, b)
    off, initial, change, final, release, pages = stages
    target = inode(after, ids["large"])//b
    # Select the first observation of each changed inode, independently
    # of the engine's choice of a candidate or a journal sequence.
    counter = u32(after, initial[2]+36)
    records = [initial]
    for i in range(1, 5):
        records.append(min((s, rec, rec[2]+off) for (s, block), rec in pages.items()
                           if block == target and initial[0] < s < release[0]
                           and u32(after, rec[2]+off+36) == counter+i))
    assert records[1] == change and records[-1][0] <= final[0]
    assert all(a[0] < z[0] for a, z in zip(records, records[1:]))
    layouts = [rows(after, item[2], b) for item in records]
    old, one, again, two, end = layouts
    assert one == again and two == end == rows(after, final[2], b)
    assert [(p, p+n, res) for p, _, n, res in old] == [(start, stop, False), (lo, hi, True)]
    mapping = blocks(old, b)
    assert all(blocks(layout, b) == mapping for layout in layouts)
    for _, _, at in records:
        assert u16(after, at+26) == 0 and u32(after, at+4) == SIZE
        assert u32(after, at+28) == len(mapping)*(b//512)
    unwritten = set(range(lo, hi, b))
    conversions = []
    for i, (left, right) in enumerate(writes, 1):
        data[left:right] = shake_256(b"write"+bytes([2*i])).digest(SIZE)[left:right]
        begin, limit = left//b*b, min(SIZE, (right+b-1)//b*b)
        filled = set(range(begin, limit, b))
        assert filled and filled <= unwritten
        unwritten -= filled
        assert set(blocks([row for row in layouts[2*i] if row[3]], b)) == unwritten
        conversions.append((begin, limit-begin, records[2*i-1][0]))
    truth["large"] = bytes(data)
    for src in (held, after):
        check = bytearray(SIZE)
        for pos, addr, n, reserved in end:
            if not reserved:
                check[pos:pos+n] = src[addr:addr+n]
        assert check == data
    zero = SIZE-(stop-start)-sum(n for _, n, _ in conversions)
    assert zero == SIZE-sum(n for _, _, n, res in end if not res)
    fixture = kind, b, held, after, ids, stages, truth, old, end, zero
    return fixture, conversions, records, writes


def faults(exe, fixture, conversions, records, writes):
    kind, b, _, after, ids, stages, truth, old, end, zero = fixture
    off, initial, _, final, release, _ = stages
    partial = ("--allow-partial", "--join-fragments")
    key, original = str(ids["large"]), truth["large"]
    match = ("--match-sha256", digest(original))
    mapping = blocks(old, b)

    def run(raw, *opts):
        with TemporaryDirectory() as td:
            j = Pair(exe, Path(td), raw)
            _, report, got = issue(j, (*JOURNAL, "--object", key, *opts))
            assert j.src.read_bytes() == raw
            assert all(obj == key for obj, _, _ in got)
            return [(pos, value) for _, pos, value in got], report

    assert run(after, *match)[0] == [(0, original)]
    for left, right in writes:
        assert right-left >= 73 and left+73 < SIZE
        addr = mapping[left//b*b]+left%b
        changed = bytearray(after)
        changed[addr] ^= 1
        assert not run(changed, *match)[0]
        gap = ("--gap", f"{addr}:73")
        assert not run(after, *gap)[0]
        parts, report = run(after, *gap, *partial)
        assert parts == [(0, original[:left]), (left+73, original[left+73:])]
        assert report["summary"]["status"] == "partial" and not run(after, *gap, *match)[0]

    denied = 0

    def refuse(raw):
        nonlocal denied
        parts, report = run(raw, *partial)
        assert not parts, (kind, denied)
        assert not any(e["check"] == FILLED for x in report["candidates"] for e in x["evidence"])
        denied += 1

    def change(item, field, bit=1):
        raw = bytearray(after)
        raw[item[2]+field] ^= bit
        adjust_inode(raw, ids, b, item[1], off)
        if item == release:
            raw[inode(after, ids["large"])+field] ^= bit
            fix_inode(raw, ids["large"])
        refuse(raw)

    # Independently replace each changed map with an adjacent original
    # observation. Each isolated change must still require confirmation.
    for dst, src in ((1, 0), (2, 3), (2, 0), (3, 2), (4, 2)):
        a, z = records[dst][2], records[src][2]
        raw = bytearray(after)
        raw[a+40:a+100] = after[z+40:z+100]
        adjust_inode(raw, ids, b, records[dst][1], off)
        refuse(raw)
    for at in (2, 4):
        # The same revision seen twice is not corroboration by an edit.
        raw = bytearray(after)
        p, q = records[at][2], records[at-1][2]
        raw[p:p+160] = after[q:q+160]
        adjust_inode(raw, ids, b, records[at][1], off)
        refuse(raw)
    for field in (52+12, 56+12, 60+12):
        change(initial, field)
    change(final, 4)
    change(release, 57, 128)
    tested = set()
    for i, (start, length, _) in enumerate(conversions):
        for item in records[1+i*2:3+i*2]:
            layout = rows(after, item[2], b)
            slot, = [j for j, (pos, _, n, res) in enumerate(layout)
                     if not res and pos <= start and start+length <= pos+n]
            for field, bit in ((52, 1), (56, 1), (57, 128), (60, 1)):
                change(item, field+12*slot, bit)
            change(item, 28)
        tested.update((start, (start+length-1)//b*b))
    remaining = 0
    for i, (start, addr, n, res) in enumerate(end):
        if not res:
            continue
        remaining += 1
        count = (n+b-1)//b
        raw = bytearray(after)
        raw[addr:addr+count*b] = b"\xa9"*(count*b)
        assert run(raw, *match)[0] == [(0, original)]
        assert run(raw, "--gap", f"{addr}:{count*b}", *match)[0] == [(0, original)]
        change(final, 57+12*i, 128)
        change(final, 60+12*i)
        tested.update((start, start+(count-1)*b))
    for logical in sorted(tested):
        raw = bytearray(after)
        reseal_bitmap(raw, b, stages, release[0], mapping[logical]//b, 0, False)
        refuse(raw)
    assert denied == 32+2*remaining+len(tested)
    print(TAG, "conflicts", kind, denied, len(tested), remaining, len(writes), flush=True)


def unsupported(exe, what, k):
    # These genuine kernel histories lack the required second edit or
    # have grown an external extent tree. Require refusal even if partial
    # recovery was authorized. Account independently for the block which
    # the kernel may have reused for the external page in this fixture.
    kind = f"staged-{what}{k}k"
    b = k*1024
    raw, ids = snapshot(kind+"-pair")
    after = raw[64 << 20:]
    del raw
    stages = versions(after, ids, b)
    _, first, change, last, release, pages = stages
    assert u16(after, first[2]+46) == 0
    delta = u32(after, last[2]+36)-u32(after, first[2]+36)
    target, off = divmod(inode(after, ids["large"]), b)
    if what == "tree":
        assert u16(after, last[2]+46) == 1 and delta == 4
    else:
        assert delta == 3
        seen = {}
        for (sequence, no), entry in pages.items():
            if no == target and change[0] <= sequence < release[0]:
                at = entry[2]+off
                seen[u32(after, at+36)] = rows(after, at, b)
        assert len(seen) == 3
        a, mid, z = [seen[key] for key in sorted(seen)]
        assert a != z and mid == (z if what == "early" else a)
        assert blocks(a, b) == blocks(z, b)
    controls = originals(kind, b)
    del controls["large"]
    reused = None
    if what == "tree":
        # Compare the tree index with the last nonempty map of the
        # unrelated closed file. The allocator may choose a free block
        # there. A later revocation must suppress that file as well.
        ptr = u32(after, last[2]+56)+(u16(after, last[2]+60) << 32)
        assert u16(after, last[2]+42) == 1 and 0 < ptr < len(after)//b
        no, inner = divmod(inode(after, ids["closed"]), b)
        _, addr = max((s, rec[2]+inner) for (s, block), rec in pages.items()
                      if block == no and u32(after, rec[2]+inner+4) > 0)
        previous = rows(after, addr, b)
        if ptr*b in blocks(previous, b).values():
            reused = ptr
            del controls["closed"]
    want = sorted((str(ids[name]), 0, body) for name, body in controls.items())
    with TemporaryDirectory() as td:
        j = Pair(exe, Path(td), after)
        _, report, got = issue(j, (*JOURNAL, "--allow-partial", "--join-fragments"))
        assert sorted(got) == want, (kind, [(o, i, len(v)) for o, i, v in got])
        assert not any(e["check"] == FILLED for x in report["candidates"] for e in x["evidence"])
        seen = {x["file"]["key"]["object"]: x for x in report["candidates"]}
        assert seen[str(ids["large"])]["grade"] == "unverified"
        if reused is not None:
            other = seen[str(ids["closed"])]
            assert other["grade"] == "unverified"
            assert any(e["check"] == "journal data revocation" and e["result"] == "conflict"
                       and e["reason"].startswith(f"block {reused} revoked ") for e in other["evidence"])
        assert j.src.read_bytes() == after
    print(TAG, "unproved", kind, delta, len(got), int(reused is not None), flush=True)


def check(exe, what, k, prior, paths):
    fixture, conversions, records, writes = sample(what, k)
    verify_outputs(exe, what, prior, paths, fixture, conversions, TAG, 29)
    kind, b, _, after, ids, stages, truth, old, end, zero = fixture
    faults(exe, fixture, conversions, records, writes)
    print(TAG, "checked", kind, len(conversions), sum(n for _, n, _ in conversions),
          len(truth), len(truth["large"]), zero, sum(map(len, truth.values())),
          sum(n for _, _, n, res in end if res), sum(res for _, _, _, res in end),
          sum(r-l for l, r in writes), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    args = [Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0, 1, 3, 4)
    prior = args.pop(0) if len(args) in (1, 4) else None
    for what in ("tree", "early", "late"):
        for k in (1, 2, 4):
            unsupported(exe, what, k)
    for what in KINDS:
        for k in (1, 2, 4):
            check(exe, what, k, prior, args)

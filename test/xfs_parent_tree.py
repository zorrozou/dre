"""XF07n. Verify XFS names against independent, nonresident parent trees."""
import os
from pathlib import Path
import re
import sys

from fsranges import fingerprint
from restart import Job, snapshot
from xfs_parent import (ARGS, JOBS, SOURCES, SHARED, change, expected, field, gaps,
                        read_at, selected, upgrade, verify)
from xfsdatareleased import xfs_info
from xfsdevices import create, require_lab, retained_case, spec, trial
from xfsowners import ATTR, Map

MISSING = set(SOURCES) - {"root", "right/keep"}


def layout(path, num, unit, required):
    records, pages, leaves, nodes, remote = {}, {}, set(), set(), set()
    raw = xfs_info(path, "inode " + str(num), "p core.aformat a")
    assert "core.aformat = 2 (extents)" in raw, raw[:260]
    for row in re.findall(r"^\d+:\[(\d+),(\d+),(\d+),0\]", raw, re.M):
        logical, first, count = map(int, row)
        for i in range(count):
            pos = (first + i) * unit
            page = read_at(path, pos, unit)
            assert logical + i not in pages
            pages[logical+i] = pos, page
            if page[:4] == b"XARM":
                remote.add(pos)
                continue
            assert field(page, 48, 8) == num and field(page, 16, 8) * 512 == pos
            if field(page, 8, 2) == 0x3ebe:
                nodes.add(pos)
                continue
            assert field(page, 8, 2) == 0x3bee
            leaves.add(pos)
            for slot in range(80, 80 + 8 * field(page, 56, 2), 8):
                offset, flags = field(page, slot+4, 2), page[slot+6]
                if not flags & 8:
                    continue
                assert flags == 9 and field(page, offset, 2) == 12
                at = offset + 3 + page[offset+2]
                pair = (field(page, at, 8), bytes(page[offset+3:at]).decode())
                assert pair not in records
                records[pair] = pos, page, slot, offset, at
    assert len(pages) == len(nodes) + len(leaves) + len(remote)
    assert set(records) == required and 0 in pages
    return records, pages, leaves, nodes, remote


def compare_scope(exe, root, doc, truth, before):
    j = Job(exe, None, root, doc, JOBS)
    expected_state = MISSING if before else set()
    p = j.plan("--save-index", "--list-only")
    key = j.call("run", p)["index_id"]
    row = j.preserve(p)
    assert not row[2] and not list(j.out.iterdir())
    count = total = 0
    for prefix in ((), ("--from-index", key)):
        q = j.plan(*prefix, "--directory", "left")
        j.call("run", q)
        data = j.files(q, j.report(q))
        want = [d for d, paths in truth.values() if any(n.startswith("left/") for n in paths-expected_state)]
        assert sorted(data) == sorted(want)
        count, total = len(data), sum(map(len, data))
    assert j.preserve(p) == row
    return count, total


def test_faults(exe, root, doc, refs, truth, pages, recs, remote):
    image = root/"image"
    tests = 0

    def check(variant, missing):
        nonlocal tests
        report, data = trial(exe, root, variant, *ARGS)
        verify(report, data, truth, missing)
        tests += 1

    for name, blocked in (("left", {k for k in SOURCES if k.startswith("left/")}),
                          ("left/sub", {k for k in SOURCES if k.startswith("left/sub/")}),
                          ("left/invoice", SHARED), ("left/sub/readme", {"left/sub/readme"})):
        position, raw = pages[name][0]
        check(gaps(doc, position+12), blocked)
        with change(image, position, raw, 55, 1, 12):
            check(doc, blocked)
        if len(pages[name]) > 1 and field(raw, 8, 2) == 0x3ebe:
            with change(image, position, raw, 64, 1, 12):
                check(doc, blocked)
        location, leaf, slot, start, at = recs[name]
        check(gaps(doc, location+at), blocked)
        for field_pos, mask in ((slot, 1), (slot+6, 8), (start+1, 1), (start+3, 1), (at+7, 1)):
            with change(image, location, leaf, field_pos, mask, 12):
                check(doc, blocked)
        with change(image, location, leaf, at+11, 1, 12):
            check(doc, {name} if name in SHARED else blocked)
    assert tests == 38
    for off in remote.values():
        check(gaps(doc, off+60), set())
    assert tests == 40
    print("XF07n pages", tests-2, 2, 6, 91958, flush=True)


def ownership(exe, root, doc, refs, truth, recs):
    pos, leaf, _, _, offset = recs["right/invoice"]
    tree = Map(root)
    num = refs["right/invoice"]
    block = pos//4096
    row, = [r for r in tree.rows if r[0] <= block < r[0]+r[1] and r[2] == num and r[3] & ATTR]
    first, count, _, start = row
    delta = block - first
    keep = []
    if delta:
        keep.append((first, delta, num, start))
    if delta+1 < count:
        keep.append((block+1, count-delta-1, num, start+delta+1))
    for add in ([], [(block, 1, refs["right/keep"], start+delta)], [(block, 1, num, ATTR+400)]):
        with tree.edit(keep+add, row):
            report, data = trial(exe, root, doc, *ARGS)
            verify(report, data, truth, SHARED)
    with change(root/"image", pos, leaf, offset+11, 1, 12):
        for reuse in (False, True):
            selected(exe, root/("one-" + str(reuse)), doc, truth, {"right/invoice"}, reuse)
    print("XF07n ownership", 3, 1, 2, flush=True)


def run(exe, old, root, mode):
    create(root, mode)
    refs, truth = expected(root)
    image = root/"image"
    sb = read_at(image, 0, 512)
    unit, sector = field(sb, 4), field(sb, 102, 2)
    doc = spec(root, None)
    before = fingerprint(doc)
    records, pages, remote = {}, {}, {}
    for name in ("left", "left/sub", "left/invoice", "left/sub/readme"):
        wanted = SHARED if name in SHARED else {name}
        check = {(refs[n.rpartition("/")[0] or "."], n.rpartition("/")[2]): n for n in wanted}
        pairs, pages[name], leaves, nodes, payloads = layout(image, refs[name], unit, set(check))
        for pair, entry in pairs.items():
            records[check[pair]] = entry
        if name in ("left/sub", "left/invoice"):
            assert len(leaves) > 2 and nodes
        else:
            assert len(leaves) == 1 and not nodes
        if name in ("left/invoice", "left/sub/readme"):
            assert len(payloads) >= 2
            remote[name] = min(payloads)
    assert len(records) == 6
    if old:
        report, data = trial(old, root, doc, *ARGS)
        verify(report, data, truth, MISSING)
        assert compare_scope(old, root/"old", doc, truth, True) == (0, 0)
        print("parent tree old", mode, 2, len(data), sum(map(len, data)), flush=True)
    report, data = trial(exe, root, doc, *ARGS)
    verify(report, data, truth)
    count, total = compare_scope(exe, root/"now", doc, truth, False)
    assert (count, total) == (4, 74950)
    if mode == "xparenttree":
        if old:
            upgrade(exe, old, root, doc, "45", "parent-tree")
        if worker := os.getenv("DRE_RESTART_TEST"):
            for stage in ("filesystem-batch", "published"):
                j = Job(exe, worker, root/stage, doc, JOBS)
                p = j.plan()
                j.stop(p, stage)
                j.call("resume", p)
                first = j.report(p)
                verify(first, j.files(p, first), truth)
                saved = snapshot(j.output(p))
                j.call("resume", p)
                assert j.report(p)["candidates"] == report["candidates"] and saved == snapshot(j.output(p))
            print("XF07n exits", 2, 4, flush=True)
    assert before == fingerprint(doc)
    print("XF07n live", mode, unit, sector, len(records), 8, len(data), sum(map(len, data)), count, total, flush=True)
    test_faults(exe, root, doc, refs, truth, pages, records, remote)
    if mode == "xparenttree":
        ownership(exe, root, doc, refs, truth, records)
    assert fingerprint(doc)["main"][:4] == before["main"][:4]


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    old = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    for mode in ("xparenttree", "xparenttree1k", "xparenttree4k"):
        with retained_case(mode) as root:
            run(exe, old, root, mode)

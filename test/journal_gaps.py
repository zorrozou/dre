"""ET04e. Retain only contiguous anchored transactions past a known gap."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import os
import sys

from acceptance import digest
from ext4 import CURRENT_EXT4
from extmeta import crc
from journalring import be, put
from opened_data import DEFAULT
from opened_leaf import CHECK, sample
from preview import Pair
from releasedmodes import JOURNAL, issue, physical_pages
from restart import Job, snapshot
from xfsphases import require_lab


def options(*offsets):
    return tuple(v for n in offsets for v in ("--gap", f"{n}:1"))


def verify(r, got, expected, anchor, gaps, first):
    assert sorted(got) == expected, [(n, off, len(b)) for n, off, b in got]
    fs, = r["filesystems"]
    assert fs["status"] == r["summary"]["status"] == "partial", (fs, r["summary"]["status"])
    reasons = {i["reason"] for i in fs["issues"]
               if i["check"] == "ext4 journal coverage" and i["result"] == "incomplete"}
    reason, = reasons
    if anchor:
        assert f"before head block {anchor}," in reason and "oldest sequence " in reason
        assert f"missing blocks {gaps}, first at journal block {first}" in reason
    else:
        assert "no verified transaction chain" in reason
    for c in r["candidates"]:
        assert any(e["check"] == "journal" and e["reason"] == reason for e in c["evidence"])
    assert all(a["verified"] and a["sha256"] == digest(b)
               for a, (_, _, b) in zip(r.get("receipts") or (), got, strict=True))


def cases(exe, prior, k):
    _, ids, b, _, raw, truth, _, _, _, records, revoke = sample("append", k)
    blocks = physical_pages(raw)
    head = be(raw, blocks[0]*b+88)
    assert 24 < head < len(blocks)//2 and be(raw, blocks[0]*b+20) == 1
    first = blocks.index(records[0][1][2]//b)
    last = blocks.index(records[-1][1][2]//b)
    clear = blocks.index(revoke[1]//b)
    assert 1 < first < last < clear < head-1
    wanted = sorted((str(ids[n]), 0, data) for n, data in truth.items())
    other = [v for v in wanted if v[0] != str(ids["large"])]
    far = len(blocks)//2
    edge = len(blocks)-1
    # The start of the oldest transaction abuts the end of the ring.
    # A gap inside a possible leading descriptor prevents trusting it.
    boundary = len(blocks) - b//16
    def flags(slots):
        return options(*(blocks[i]*b+21 for i in slots))
    tests = [((far,), wanted, head), ((head,), wanted, head),
             ((head, far), wanted, head), ((boundary-1,), wanted, head),
             ((boundary,), other, head), ((edge,), other, head),
             ((1,), other, head), ((first,), other, head), ((first, far), other, head),
             ((last,), [], head), ((0,), [], 0), ((clear,), [], 0),
             ((head-1,), [], 0), ((head-1, far), [], 0)]
    if prior:
        with TemporaryDirectory() as tmp:
            j = Pair(prior, Path(tmp), raw)
            for lost, _, _ in tests:
                _, r, got = issue(j, (*JOURNAL, *flags(lost)))
                assert not got and r["summary"]["status"] == "partial"
            assert j.src.read_bytes() == raw
        print("previous gaps", b, len(tests), 0, flush=True)
    with TemporaryDirectory() as tmp:
        j = Pair(exe, Path(tmp), raw)
        for lost, values, end in tests:
            for method in (JOURNAL, DEFAULT):
                _, r, got = issue(j, (*method, *flags(lost)))
                verify(r, got, values, end, len(lost), min(lost))
                if values == wanted:
                    c, = [c for c in r["candidates"] if c["file"]["key"]["object"] == str(ids["large"])]
                    assert any(a["check"] == CHECK and a["result"] == "matched" for a in c["evidence"])
        assert j.src.read_bytes() == raw
    print("ET04e gaps", b, len(tests)*2, len(wanted), len(other),
          sum(map(len, truth.values())), sum(len(v[2]) for v in other), flush=True)
    if k == 1:
        variants(exe, raw, b, blocks, head, first, wanted, other)
        reuse(exe, prior, raw, b, blocks, head, first, wanted, other)


def variants(exe, raw, b, blocks, head, first, wanted, other):
    from struct import pack_into
    pages = [raw[n*b:(n+1)*b] for n in blocks]
    sequence = be(pages[0], 24)
    newest = be(pages[head-1], 8)
    assert be(pages[head-1], 4) == 2 and newest+2 == sequence
    far = len(pages)//2

    def rebuilt(contents, next_page, seq=sequence):
        sb = bytearray(pages[0])
        put(sb, 88, next_page)
        put(sb, 24, seq)
        put(sb, 252, 0)
        put(sb, 252, crc(sb[:1024]))
        buf = bytearray(raw)
        for target, part in zip(blocks, [sb, *contents[1:]], strict=True):
            buf[target*b:(target+1)*b] = part
        return bytes(buf)

    def check(data, lost, expected, anchor):
        flags = options(*(blocks[slot]*b+47 for slot in lost))
        with TemporaryDirectory() as tmp:
            j = Pair(exe, Path(tmp), data)
            _, r, got = issue(j, (*JOURNAL, *flags))
            verify(r, got, expected, anchor, len(lost), min(lost))
            assert j.src.read_bytes() == data

    # Add two zero-payload commits and authenticate both. A lone
    # commit beyond a gap cannot anchor the rest of the journal.
    rows = list(pages)
    for i in range(2):
        blank = bytearray(b)
        pack_into(">III", blank, 0, 0xc03b3998, 2, newest+i+1)
        put(blank, 16, crc(blank, crc(pages[0][48:64])))
        rows[head+i] = blank
    extra = rebuilt(rows, head+2, sequence+2)
    check(extra, [far], wanted, head+2)
    check(extra, [far, head+1], [], 0)
    check(extra, [head-1], [], 0)
    check(extra, [head], [], 0)
    check(rebuilt(pages, head+1), [far], [], 0)
    check(rebuilt(pages, head, sequence+1), [far], [], 0)
    check(rebuilt(pages, 0), [far], [], 0)
    duplicate = list(pages)
    duplicate[head+4] = pages[head-1]
    check(rebuilt(duplicate, head), [far], [], 0)

    split = head-3
    shifted = [pages[0], *pages[split:], *pages[1:split]]
    new_head = head-split+1
    moved = rebuilt(shifted, new_head)
    check(moved, [far], wanted, new_head)
    check(moved, [new_head-1], [], 0)
    moved_first = len(pages)-split+first
    assert shifted[moved_first] == pages[first]
    check(moved, [moved_first], other, new_head)
    print("ET04e ring", 11, 2, new_head, flush=True)


def reuse(exe, prior, raw, b, blocks, head, first, wanted, other):
    far = len(blocks)//2
    def source(path, slot):
        member = dict(id="data", path=str(path), gaps=[dict(offset=blocks[slot]*b+21, length=1)])
        return dict(members=[member], target="data")

    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        disk = root/"image"
        disk.write_bytes(raw)
        disk.chmod(0o400)
        if prior:
            j = Job(exe, None, root/"upgrade", source(disk, far), JOURNAL)
            pairs = []
            for binary, version in ((prior, "38"), (exe, CURRENT_EXT4)):
                j.exe = binary
                p = j.plan("--list-only", "--save-index")
                key = j.call("run", p)["index_id"]
                assert j.report(p)["filesystems"][0]["driver"] == dict(name="ext4", version=version)
                pairs.append((p, key))
            assert pairs[0][1] != pairs[1][1] and pairs[0][0]["id"] != pairs[1][0]["id"]
            for binary, (p, key) in zip((exe, prior), pairs, strict=True):
                j.exe = binary
                j.call("resume", p, fail=True)
                j.call("run", j.plan("--from-index", key), fail=True)
                assert not list(j.out.iterdir())
            print("gap upgrade", 38, CURRENT_EXT4, 4, flush=True)

        worker = os.getenv("DRE_RESTART_TEST")
        for slot, expected in ((far, wanted), (first, other)):
            j = Job(exe, worker, root/str(slot), source(disk, slot), JOURNAL)
            p = j.plan("--list-only", "--save-index")
            key = j.call("run", p)["index_id"]
            saved = j.preserve(p)
            assert not saved[2] and not list(j.out.iterdir())
            q = j.plan("--from-index", key)
            j.call("run", q)
            before = None
            for _ in range(2):
                summary = j.call("resume", q)
                assert summary["reused_index"] == key and summary["status"] == "partial"
                r = j.report(q)
                assert sorted(j.files(q, r)) == sorted(v for _, _, v in expected)
                assert r["filesystems"][0]["status"] == "partial"
                new = snapshot(j.output(q))
                assert before is None or before == new
                before = new
            miss = next(n for n, _, _ in wanted if n not in {v[0] for v in other})
            body, = [v for n, _, v in wanted if n == miss]
            z = j.plan("--from-index", key, "--object", miss, "--match-sha256", digest(body))
            j.call("run", z)
            assert j.files(z, j.report(z)) == ([body] if slot == far else [])
            assert j.preserve(p) == saved
            j.spec.write_text(json.dumps(source(disk, first if slot == far else far)))
            changed = j.plan("--from-index", key)
            j.call("run", changed, fail=True)
            assert not snapshot(j.output(changed)) and j.preserve(p) == saved
        print("ET04e indexed", 2, 4, len(wanted), len(other), flush=True)

        if worker:
            for point in ("filesystem-batch", "index-loaded", "published", "receipt"):
                j = Job(exe, worker, root/point, source(disk, far), JOURNAL)
                p = j.plan("--list-only", "--save-index")
                key = j.call("run", p)["index_id"]
                saved = j.preserve(p)
                q = j.plan() if point == "filesystem-batch" else j.plan("--from-index", key)
                j.stop(q, point)
                before = None
                for _ in range(2):
                    j.call("resume", q)
                    r = j.report(q)
                    assert r["summary"]["status"] == r["filesystems"][0]["status"] == "partial"
                    assert sorted(j.files(q, r)) == sorted(v for _, _, v in wanted)
                    new = snapshot(j.output(q))
                    assert before is None or before == new
                    before = new
                    assert j.preserve(p) == saved
            print("ET04e exits", 4, 8, flush=True)
        assert disk.read_bytes() == raw


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    for size in (1, 2, 4):
        cases(exe, prior, size)

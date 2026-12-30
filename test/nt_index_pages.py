"""NT03e. Recover hints from the active pages of a wide NTFS directory."""
from collections import Counter
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from ext4 import kernel_image
from ntboot import MODE, erased, versions
from nt_index import LIVE, NAMES, detached, field, indexed, obscure, payload, read_root, rewrite, validate
from ntlist import job, raw_attrs
from nttable import active, bit, physical
from preview import Pair
from trace_reads import CALL, audit, complete_copy, records, trace
from xfsphases import require_lab

PAGES = ("--method", "directory-index")
PAGE = 4096


def attribute(source, ino, kind):
    _, _, attrs = raw_attrs(source, ino)
    result, = [(off, a) for off, a in attrs if field(a, 0, 4) == kind]
    return result


def page(raw, pos):
    b = bytearray(raw[pos:pos+PAGE])
    assert b[:4] == b"INDX" and len(b) == PAGE
    seq, count = field(b, 4), field(b, 6)
    assert count == 9
    for j in range(1, count):
        at = 512*j
        assert b[at-2:at] == b[seq:seq+2]
        b[at-2:at] = b[seq+j*2:seq+j*2+2]
    return b


class Directory:
    def __init__(self, raw, ids, cluster, group="wide", positions=None):
        self.group = group
        self.prefix = "" if group == "root" else group+"/"
        self.ids = ids
        self.cluster = cluster
        self.pos, self.record, _, _, rows, last = read_root(raw, ids, self.group)
        assert not rows and field(self.record, last+12) == 3
        self.link = last+16
        tree = ids[self.group]
        self.off, alloc = attribute(raw, tree, 0xa0)
        mask, bm = attribute(raw, tree, 0xb0)
        assert not bm[8]
        self.bits = mask+field(bm, 20)
        if positions is None:
            assert group == "wide"
            self.begin, count = physical(alloc)
            self.begin *= cluster
            self.end = self.begin+count*cluster
            assert self.end-self.begin == 10*PAGE
            positions = list(range(self.begin, self.end, PAGE))
        assert len(set(positions)) == len(positions) == 10 and field(alloc, 48, 8) == 10*PAGE
        self.positions = positions
        self.entries = {}
        self.nodes = {}
        branches = []
        for i in range(10):
            assert active(self.record, self.bits, i)
            pos = positions[i]
            b = page(raw, pos)
            vcn = field(b, 16, 8)
            assert vcn*cluster == i*PAGE
            branch = field(b, 36, 4)
            first, end = 24+field(b, 24, 4), 24+field(b, 28, 4)
            at = first
            while at < end:
                size = field(b, at+8)
                assert size >= 16 and at+size <= end
                flags = field(b, at+12)
                assert flags & 1 == branch
                if flags & 2:
                    assert at+size == end
                    break
                name = b[at+82:at+82+2*b[at+80]].decode("utf-16le")
                assert name not in self.entries
                self.entries[name] = (vcn, at, field(b, at, 6))
                if branch:
                    branches.append(name)
                at += size
            self.nodes[vcn] = (pos, b, first, at)
        assert len(self.entries) == (158 if group == "root" else 145) and len(branches) == 8
        self.key = branches[0]
        self.which = int(self.key.split("-")[1])
        self.expected = {**NAMES, self.which: {self.key}}
        self.root = field(self.record, self.link, 8)
        assert self.entries[self.key][0] == self.root
        for i, names in self.expected.items():
            for name in names:
                assert self.entries[name][2] == ids[f"{self.group}-{i}"]

    def damage(self, source):
        raw = bytearray(obscure(source, self.ids, self.group, NAMES))
        pos, b, attrs = raw_attrs(raw, self.ids[f"{self.group}-{self.which}"])
        off, = [off+field(a, 20) for off, a in attrs if field(a, 0, 4) == 0x30]
        end = off+66+2*b[off+64]
        assert b[off+66:end].decode("utf-16le") == self.key
        b[off+64] = 0
        b[off+66:end] = bytes(end-off-66)
        rewrite(raw, pos, b)
        return bytes(raw)

    def check(self, report, enabled=True):
        candidates = {int(x["file"]["key"]["object"]): x for x in report["candidates"]}
        assert len(candidates) == len(report["candidates"])
        total = 0
        for i, names in self.expected.items():
            k = self.ids[f"{self.group}-{i}"]
            x = candidates[k]
            f = x["file"]
            assert f["status"] == "live" and f["size"] == len(payload(self.group, i))
            assert x["provenance"] == "unknown"
            links = f.get("links", [])
            if not enabled:
                assert not links, links
                continue
            assert len(links) == len(names)
            assert {l["path"] for l in links} == {self.prefix+n for n in names}
            for link in links:
                vcn, at, ino = self.entries[link["path"].removeprefix(self.prefix)]
                assert ino == k and link["parent"].split("-")[0] == str(self.ids[self.group])
                assert link["reason"].startswith(f"$I30 INDX at VCN {vcn}, page offset {at},")
                assert not link["proven"] and link["visibility"] == "unknown"
                total += 1
        return total


def observations(exe, raw, d, options, enabled):
    intervals = []
    for group in ("small", d.group):
        target = payload(group, 0)
        pos = raw.index(target)
        intervals.append((pos, pos+len(target)))
    intervals.sort()
    last = 0
    windows = []
    for a, b in intervals:
        assert a > last
        windows.append((last, a))
        last = b
    windows.append((last, len(raw)))
    with TemporaryDirectory() as td:
        p = Pair(exe, Path(td), raw)
        plan = p.plan(*LIVE, *options, "--list-only")
        request = p.root/"inspect.json"
        request.write_text(json.dumps(plan))
        run = trace(exe, p.root, request, plan["id"], [p.src])
        assert run.returncode == 0, run.stderr[:120]
        r = cli(exe, "query", *p.ref(plan))
        assert json.loads(run.stdout) == r["summary"] and not r.get("receipts")
        d.check(r, enabled)
        lines = list(records(p.root))
        total, calls = audit(lines, windows, r["summary"]["read_bytes"], 0)
        actual = Counter()
        pages = []
        for line in lines:
            n, offset, got = map(int, CALL.fullmatch(line).groups())
            actual[(offset, got)] += 1
            if any(offset < pos+PAGE and offset+n > pos for pos in d.positions):
                assert offset in d.positions and n == got == PAGE
                pages.append(offset)
        assert sorted(pages) == (sorted(d.positions) if enabled else [])
        assert p.src.read_bytes() == raw
        return total, calls, actual


def compare_reads(exe, raw, d, prior):
    def observe(command, options, enabled):
        return complete_copy(lambda: observations(command, raw, d, options, enabled))
    current = observe(exe, (), False)
    if prior:
        assert current == observe(prior, (), False)
    more = observe(exe, PAGES, True)
    assert not current[2]-more[2]
    delta = more[2]-current[2]
    expected = Counter((pos, PAGE) for pos in d.positions)
    assert len(expected) == 10 and delta == expected
    assert sum(delta.values()) == 10 and more[0]-current[0] == 10*PAGE
    print("NT03e reads", d.cluster, *current[:2], *more[:2], sum(delta.values()), int(bool(prior)), flush=True)


def boundaries(exe, raw, d):
    ids = d.ids
    key = str(ids["wide-1"])
    target = payload("wide", 1)
    vcn, entry, _ = d.entries["résumé"]
    pos, b, first, end = d.nodes[vcn]
    bp, branch, anchor, last = d.nodes[d.root]
    assert pos != bp and field(b, entry, 6) == int(key)
    count = 0

    def check(image, *flags, issue=True):
        nonlocal count
        r, values = job(exe, image, *PAGES, "--object", key, *flags)
        assert values == [target] and r["receipts"][0]["verified"]
        item, = r["candidates"]
        assert item["provenance"] == "unknown" and not item["file"].get("links"), item["file"].get("links")
        details = r["filesystems"][0].get("issues", [])
        assert any(x["check"] == "NTFS directory pages" and x["result"] == "incomplete"
                   for x in details) == issue, (count, details)
        count += 1

    def modified(offset, record, at, mask):
        changed = bytearray(raw)
        copy = bytearray(record)
        copy[at] ^= mask
        rewrite(changed, offset, copy)
        return bytes(changed)

    for at in (0, 4, 6, 16, 24, 28, 32, 36, 510, 4094):
        bad = bytearray(raw)
        bad[pos+at] ^= 1
        check(bytes(bad))
    for at in (entry+8, entry+10, entry+12, entry+14, entry+16, entry+22,
               entry+80, entry+81, end, end+8, end+10, end+12, end+14):
        check(modified(pos, b, at, 128 if at == entry+81 else 1))
    # Lose an earlier child, the branch's child flag, the final child
    # link, or the branch reference from the resident root.
    check(raw, "--gap", f"{d.begin+PAGE+510}:1")
    check(raw, "--gap", f"{bp+4000}:32")
    check(modified(bp, branch, anchor+12, 1))
    check(modified(bp, branch, last+16, 0x80))
    check(modified(d.pos, d.record, d.link, 0x80))
    for child in (d.root, field(branch, last+16, 8)):
        bad = bytearray(raw)
        node = bytearray(branch)
        where = anchor+field(branch, anchor+8)-8
        assert field(node, where, 8) != child
        node[where:where+8] = child.to_bytes(8, "little")
        rewrite(bad, bp, node)
        check(bytes(bad))
    # Inactivate the target page, mark an extra page live, or
    # disagree about the size of the index allocation.
    for at in (d.bits, d.bits+5, d.off+40):
        check(modified(d.pos, d.record, at, 1))
    check(modified(d.pos, d.record, d.off+57, 0x20))
    # Only this association loses a matching sequence or parent.
    check(modified(pos, b, entry+6, 0x20), issue=False)
    record_pos, record, _ = raw_attrs(raw, int(key))
    at, attr = attribute(raw, int(key), 0x30)
    check(modified(record_pos, record, at+field(attr, 20), 1), issue=False)

    # The entire mapping must be exclusive and allocated before the
    # first page read. Trace both faults independently on all volumes.
    _, bitmap = attribute(raw, 6, 0x80)
    start = physical(bitmap)[0]*d.cluster
    cluster = d.end//d.cluster-1
    assert active(raw, start, cluster)
    free = bytearray(raw)
    bit(free, start, cluster, 0)
    other = bytearray(raw)
    where, child, _ = raw_attrs(raw, ids["wide-0"])
    at, stream = attribute(raw, ids["wide-0"], 0x80)
    head = field(stream, 32)
    n, m = stream[head] & 15, stream[head] >> 4
    start = at+head+1+n
    assert physical(stream)[0]*d.cluster == raw.index(payload("wide", 0))
    child[start:start+m] = (d.begin//d.cluster).to_bytes(m, "little", signed=True)
    rewrite(other, where, child)
    for data in (bytes(free), bytes(other)):
        check(data)
        complete_copy(lambda: observations(exe, data, d, PAGES, False))
    assert not job(exe, bytes(other), *PAGES, "--object", str(ids["wide-0"]))[1]

    # Missing or unprovable data is still missing even with two valid
    # names. Check both fragment offsets against the independent body.
    number = str(ids["wide-0"])
    body = payload("wide", 0)
    gap = ("--gap", f"{raw.index(body)+503}:73")
    flags = (*PAGES, "--object", number, *gap)
    assert not job(exe, raw, *flags)[1]
    r, parts = job(exe, raw, *flags, "--allow-partial", "--join-fragments")
    item, = r["candidates"]
    assert item["grade"] == "partial" and len(item["file"]["links"]) == 2
    assert not any(l["proven"] for l in item["file"]["links"])
    assert [v["logical"]["offset"] for v in r["receipts"]] == [0, 576]
    assert parts == [body[:503], body[576:]]
    assert not job(exe, raw, *flags, "--allow-partial", "--directory", "wide")[1]
    print("NT03e controls", d.cluster, count, len(parts), sum(map(len, parts)), 2, flush=True)


def exercise(exe, cluster, prior):
    ids = {}
    source = kernel_image("ntfs-names-"+str(cluster), ids)
    d = Directory(source, ids, cluster)
    raw = d.damage(source)
    original = [payload(group, i) for group, n in (("small", 3), ("wide", 144)) for i in range(n)]
    clean, full = job(exe, source, *PAGES)
    assert len(clean["candidates"]) == len(full) == 147 and sorted(full) == sorted(original)
    assert sum(l["proven"] for x in clean["candidates"] for l in x["file"]["links"]) == 149
    base, bodies = job(exe, raw)
    assert sorted(bodies) == sorted(full) and not d.check(base, False)
    assert base["receipts"] == clean["receipts"]
    if prior:
        old, values = job(prior, raw)
        assert sorted(values) == sorted(full) and not d.check(old, False)
        assert old["receipts"] == base["receipts"]
        print("NT03e prior", cluster, len(values), 0, flush=True)
    for image, options in [(raw, PAGES), (raw, (*PAGES, "--method", "standard")),
                           (erased(raw), (*MODE, *PAGES))]:
        report, output = job(exe, image, *options)
        assert sorted(output) == sorted(full)
        assert report["receipts"] == base["receipts"]
        assert d.check(report) == 5
    selected = [payload("wide", i) for i in range(144) if i not in d.expected]
    confirmed, files = job(exe, raw, *PAGES, "--directory", "wide")
    assert len(confirmed["candidates"]) == 147 and confirmed["summary"]["withheld"] == 7
    assert len(files) == 140 and sorted(files) == sorted(selected)
    compare_reads(exe, raw, d, prior)
    worker = os.getenv("DRE_RESTART_TEST") if cluster == 4096 else None
    indexed(exe, raw, ids, worker, "wide", PAGES, d.check, 5, "NT03e")
    detached(exe, raw, ids, cluster, "wide", PAGES, "NT03e")
    both = obscure(raw, ids, "small", NAMES)
    broken = bytearray(both)
    broken[d.begin+510] ^= 1
    intact, same = job(exe, bytes(broken), *PAGES)
    positions = read_root(raw, ids, "small")[4]
    assert sorted(same) == sorted(full)
    assert not d.check(intact, False) and validate(intact, ids, positions) == 4
    boundaries(exe, raw, d)
    if prior and worker:
        versions(exe, prior, raw, full, worker, previous_version="12")
    print("NT03e matched", cluster, len(output), sum(map(len, output)), len(files), 5, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3 else None
    for cluster in (512, 1024, 2048, 4096):
        exercise(exe, cluster, prior)

"""NT03f. Independently verify root records before accepting uncertain names."""
from collections import Counter
import os
from pathlib import Path
import sys

from ext4 import kernel_image
from ntboot import MODE, erased, versions
from nt_index import (NAMES, detached, field, indexed, obscure, payload,
                      read_root, rewrite, validate)
from nt_index_pages import Directory, PAGE, PAGES as SUBDIR, attribute, observations
from ntlist import job, raw_attrs
from nttable import active, bit, physical
from trace_reads import complete_copy
from xfsphases import require_lab


PAGES = ("--method", "root-index")


def positions(raw, cluster):
    # The first root page predates the data files. Enumerate the
    # independent mapping pairs rather than assuming a single extent.
    _, alloc = attribute(raw, 5, 0xa0)
    at = field(alloc, 32)
    start = 0
    out = []
    while alloc[at]:
        n, m = alloc[at] & 15, alloc[at] >> 4
        assert 1 <= n <= 8 and 1 <= m <= 8
        length = field(alloc, at+1, n)*cluster
        first = at+1+n
        at = first+m
        start += int.from_bytes(alloc[first:at], "little", signed=True)
        begin = start*cluster
        assert 0 < length <= 10*PAGE and length % PAGE == 0
        assert 0 < begin < begin+length <= len(raw)
        out.extend(range(begin, begin+length, PAGE))
    assert len(out) == 10 and len(set(out)) == len(out)
    return out


def compare_reads(exe, raw, d, prior):
    def observe(program, flags, ok):
        return complete_copy(lambda: observations(program, raw, d, flags, ok))
    base = observe(exe, (), False)
    if prior:
        assert base == observe(prior, (), False)
        assert base == observe(prior, SUBDIR, False)
    assert base == observe(exe, SUBDIR, False)
    now = observe(exe, PAGES, True)
    assert not base[2]-now[2]
    extra = now[2]-base[2]
    expected = Counter((p, PAGE) for p in d.positions)
    # At the two smaller cluster sizes, the first volume bitmap
    # page is outside the reads already covered by the default path.
    if d.cluster < 2048:
        _, bitmap = attribute(raw, 6, 0x80)
        address, length = physical(bitmap)
        assert length*d.cluster >= PAGE
        expected[(address*d.cluster, PAGE)] += 1
    assert extra == expected, (extra-expected, expected-extra)
    assert now[0]-base[0] == len(expected)*PAGE and now[1]-base[1] == len(expected)
    print("NT03f reads", d.cluster, now[0]-base[0], now[1]-base[1], flush=True)


def boundaries(exe, raw, d, original):
    expected = sorted(original)
    ids = d.ids
    names = ("$MFT", "$MFTMirr", "$LogFile", "$Volume", "$AttrDef", ".",
             "$Bitmap", "$Boot", "$BadClus", "$Secure", "$UpCase", "$Extend")
    # No damage to system labels may introduce a candidate, change
    # original user data, or authorize an unproven name.
    checked = 0

    def reject(image, *flags):
        nonlocal checked
        r, values = job(exe, image, *PAGES, *flags)
        assert sorted(values) == expected, (checked, len(values))
        assert len(r["candidates"]) == len(expected) and not d.check(r, False)
        assert all(x["verified"] for x in r["receipts"])
        assert any(x["check"] == "NTFS directory pages" and x["result"] == "incomplete"
                   for x in r["filesystems"][0].get("issues", [])), checked
        checked += 1

    def change(pos, b, at, data):
        changed = bytearray(raw)
        copy = bytearray(b)
        assert copy[at:at+len(data)] != data
        copy[at:at+len(data)] = data
        rewrite(changed, pos, copy)
        return bytes(changed)

    for i, name in enumerate(names):
        vcn, at, index = d.entries[name]
        assert i == index
        pos, b, _, _ = d.nodes[vcn]
        # Separately lose correspondence in a page and its FILE record.
        reject(change(pos, b, at+6, bytes([b[at+6]^32])))
        off, record, attrs = raw_attrs(raw, i)
        label, = [p+field(a, 20) for p, a in attrs if field(a, 0, 4) == 0x30]
        end = label+66+record[label+64]*2
        assert record[label+66:end].decode("utf-16le") == name
        reject(change(off, record, label+66, b"X"))

    vcn, at, _ = d.entries["."]
    pos, b, _, _ = d.nodes[vcn]
    for j in (0, 16, 22, 81, 82):
        reject(change(pos, b, at+j, bytes([b[at+j]^1])))
    vcn, at, _ = d.entries["copy"]
    pos, b, _, _ = d.nodes[vcn]
    reject(change(pos, b, at+82, "$mft".encode("utf-16le")))
    reject(change(pos, b, at, (16).to_bytes(6, "little")))
    reject(raw, "--gap", f"{d.positions[-1]+511}:1")
    reject(raw, "--gap", f"{d.nodes[d.root][0]+4050}:6")
    reject(change(d.pos, d.record, d.bits, bytes([d.record[d.bits]^1])))
    assert checked == 34
    # Label loss in this tree must leave an unrelated resident index usable.
    other = bytearray(obscure(raw, ids, "small", NAMES))
    other[d.positions[-1]+510] ^= 1
    r, values = job(exe, bytes(other), *PAGES)
    assert not d.check(r, False) and sorted(values) == expected
    assert validate(r, ids, read_root(raw, ids, "small")[4]) == 4

    # Unallocated page at the very end or another data mapping at the
    # beginning must stop preflight before reading even the first page.
    _, bits = attribute(raw, 6, 0x80)
    start = physical(bits)[0]*d.cluster
    last = (d.positions[-1]+PAGE)//d.cluster-1
    assert active(raw, start, last)
    free = bytearray(raw)
    bit(free, start, last, 0)
    overlap = bytearray(raw)
    offset, rec, _ = raw_attrs(raw, ids["root-0"])
    at, stream = attribute(raw, ids["root-0"], 0x80)
    head = field(stream, 32)
    n, m = stream[head] & 15, stream[head] >> 4
    begin = at+head+1+n
    assert physical(stream)[0]*d.cluster == raw.index(payload("root", 0))
    rec[begin:begin+m] = (d.positions[0]//d.cluster).to_bytes(m, "little", signed=True)
    rewrite(overlap, offset, rec)
    for data in (bytes(free), bytes(overlap)):
        complete_copy(lambda: observations(exe, data, d, PAGES, False))
    assert not job(exe, bytes(overlap), *PAGES, "--object", str(ids["root-0"]))[1]
    reject(bytes(free))

    # Two aliases cannot restore a data gap or its missing bytes.
    body = payload("root", 0)
    filt = (*PAGES, "--object", str(ids["root-0"]), "--gap", f"{raw.index(body)+503}:73")
    assert not job(exe, raw, *filt)[1]
    r, parts = job(exe, raw, *filt, "--allow-partial", "--join-fragments")
    hit, = r["candidates"]
    assert hit["grade"] == "partial" and len(hit["file"]["links"]) == 2
    assert not any(x["proven"] for x in hit["file"]["links"])
    assert parts == [body[:503], body[576:]]
    assert [x["logical"]["offset"] for x in r["receipts"]] == [0, 576]
    print("NT03f controls", d.cluster, checked, len(expected), 2, len(parts), sum(map(len, parts)), flush=True)


def independent(exe, cluster):
    ids = {}
    source = kernel_image("ntfs-names-"+str(cluster), ids)
    d = Directory(source, ids, cluster)
    raw = d.damage(source)
    # Each method may inspect only its requested directory class.
    base = complete_copy(lambda: observations(exe, raw, d, (), False))
    root = complete_copy(lambda: observations(exe, raw, d, PAGES, False))
    both = complete_copy(lambda: observations(exe, raw, d, (*PAGES, *SUBDIR), True))
    _, alloc = attribute(raw, 5, 0xa0)
    start, n = physical(alloc)
    assert n*d.cluster == PAGE
    at = start*d.cluster
    assert base[2][(at, PAGE)] == 0
    assert root[2][(at, PAGE)] == both[2][(at, PAGE)] == 1
    assert not base[2]-root[2] and not base[2]-both[2]
    system = Counter({(at, PAGE):1})
    if d.cluster < 2048:
        _, bm = attribute(raw, 6, 0x80)
        offset, count = physical(bm)
        assert count*d.cluster >= 2*PAGE
        system[offset*d.cluster, PAGE] += 1
    assert root[2]-base[2] == system, (root[2]-base[2], system)
    combined = system+Counter((p, PAGE) for p in d.positions)
    if d.cluster < 2048:
        pg = (d.positions[0]//d.cluster)//(PAGE*8)
        assert pg > 0
        combined[offset*d.cluster+pg*PAGE, PAGE] += 1
    assert both[2]-base[2] == combined, (both[2]-base[2], combined)
    bad = bytearray(raw)
    bad[at+510] ^= 1
    r, bodies = job(exe, bytes(bad), *SUBDIR, *PAGES)
    assert len(bodies) == 147 and d.check(r) == 5
    assert sorted(bodies) == sorted(payload(g, i) for g,n in (("small",3),("wide",144)) for i in range(n))
    assert any(x["check"] == "NTFS directory pages" for x in r["filesystems"][0]["issues"])
    print("NT03f separate", cluster, root[1]-base[1], both[1]-base[1], len(bodies), flush=True)


def exercise(exe, cluster, prior):
    ids = {}
    source = kernel_image("ntfs-names-root-"+str(cluster), ids)
    assert ids["root"] == 5
    d = Directory(source, ids, cluster, "root", positions(source, cluster))
    raw = d.damage(source)
    originals = [payload(group, i) for group, n in (("small", 3), ("root", 144)) for i in range(n)]
    clean, full = job(exe, source, *PAGES)
    assert len(clean["candidates"]) == len(full) == 147 and sorted(full) == sorted(originals)
    assert sum(l["proven"] for x in clean["candidates"] for l in x["file"]["links"]) == 149
    base, values = job(exe, raw)
    assert sorted(values) == sorted(full) and not d.check(base, False)
    assert base["receipts"] == clean["receipts"]
    if prior:
        old, values = job(prior, raw, *SUBDIR)
        assert sorted(values) == sorted(full) and not d.check(old, False)
        assert old["receipts"] == base["receipts"]
        print("Root prior", cluster, len(values), 0, flush=True)
    for image, options in [(raw, PAGES), (raw, (*PAGES, *SUBDIR)),
                           (raw, (*PAGES, "--method", "standard")),
                           (erased(raw), (*MODE, *PAGES))]:
        report, values = job(exe, image, *options)
        assert sorted(values) == sorted(full) and report["receipts"] == base["receipts"]
        assert d.check(report) == 5
        assert all(int(x["file"]["key"]["object"]) >= 24 for x in report["candidates"])
        assert not any(x["check"] == "NTFS directory pages"
                       for x in report["filesystems"][0].get("issues", []))
    compare_reads(exe, raw, d, prior)
    worker = os.getenv("DRE_RESTART_TEST") if cluster == 4096 else None
    indexed(exe, raw, ids, worker, "root", PAGES, d.check, 5, "NT03f")
    detached(exe, raw, ids, cluster, "root", PAGES, "NT03f")
    if cluster in (512, 4096):
        boundaries(exe, raw, d, full)
    if prior and worker:
        versions(exe, prior, raw, full, worker, previous_version="16")
    print("NT03f matched", cluster, len(full), sum(map(len, full)), 5, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3 else None
    for cluster in (512, 1024, 2048, 4096):
        independent(exe, cluster)
        exercise(exe, cluster, prior)

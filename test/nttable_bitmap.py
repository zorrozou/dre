"""NT05f. Independently constructed MFT bitmap extent records."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import tool
from indexed import deny
from ntboot import new, num
from ntexternal import external
from ntfs import layout
from ntlist import raw_attrs
from nttable import (active, assemble, bit, chain_proof, entry, fix, independent, interrupt,
                     layouts, linked, native, physical, put, run_attr, versions)
from restart import snapshot
from selectfiles import Job as ImageJob
from xfsdevices import require_lab


def location(meta, index):
    c, r = meta["c"], meta["r"]
    start, lcn, _ = next(v for v in meta["segments"] if v[0]*c <= index*r < (v[0]+v[2])*c)
    return (lcn-start)*c+index*r


def child(head, index, seq, parent, attr):
    header = bytearray(head)
    put(header, 16, seq, 2)
    put(header, 18, 0, 2)
    put(header, 32, parent+(num(head, 16, 2)<<48), 8)
    put(header, 44, index, 4)
    return assemble(header, [attr])


def root_list(data, m, head, kind, payload):
    assert len(payload) % 32 == 0
    old = kind[32]
    if old[8]:
        assert len(payload) < m["c"]
        start = m["start"]
        data[start:start+len(payload)] = payload
        first = bytearray(old)
        for at in (48, 56):
            put(first, at, len(payload), 8)
        m["listing"] = start
    else:
        first = bytearray(old[:24])+payload
        put(first, 4, len(first), 4)
        put(first, 16, len(payload), 4)
        m["listing"] = m["m"]+num(head, 20, 2)+len(kind[16])+24
    kind[32] = first
    root = assemble(head, [kind[k] for k in sorted(kind)])
    for pos in (m["m"], m["mirror"]):
        data[pos:pos+m["r"]] = root
    m["list_size"] = len(payload)


def moved(source, n=2, *, outside=False):
    raw, m = (external if outside else linked)(source, n)
    out = bytearray(raw)
    _, head, attrs = raw_attrs(raw, 0)
    kind = {num(a, 0, 4): a for _, a in attrs}
    idx = 58
    assert not active(raw, m["rb"], idx)
    pos = location(m, idx)
    assert pos > m["extensions"][-1] and pos != m["m"]+idx*m["r"]
    attr = bytearray(kind.pop(176))
    put(attr, 14, 0, 2)
    out[pos:pos+m["r"]] = child(head, idx, 81, 0, attr)
    bit(out, m["rb"], idx, 1)
    listing = raw[m["start"]:m["start"]+m["size"]] if outside else kind[32][24:]
    assert listing[-32:-28] == attr[:4]
    root_list(out, m, head, kind, listing[:-32]+entry(attr, idx, 81))
    m.update(idx=idx, pos=pos)
    assert len(out) == len(source)
    return bytes(out), m


def moved_external(source, n=2):
    return moved(source, n, outside=True)


def higher_stream(out, source, m):
    # Move only the named stream to a slot whose allocation flag resides
    # in the second bitmap cluster. Keep the directory record unchanged.
    _, head, attrs = raw_attrs(source, 64)
    main = [a for _, a in attrs if not a[9]]
    named, = [bytearray(a) for _, a in attrs if a[9]]
    assert num(named, 0, 4) == 128 and not named[8] and named[9] == 5
    off = num(named, 10, 2)
    assert named[off:off+10].decode("utf-16-le") == "notes"
    put(named, 14, 0, 2)
    idx = 4139
    pos = location(m, idx)
    out[pos:pos+m["r"]] = child(head, idx, 95, 64, named)
    bit(out, m["second"], idx-4096, 1)
    last = entry(named, idx, 95)+bytes(8)
    put(last, 4, len(last), 2)
    last[6] = 5
    last[26:36] = named[off:off+10]
    entries = b"".join(entry(a, 64, num(head, 16, 2)) for a in main)+last
    listed = bytearray(24)+entries
    put(listed, 0, 32, 4)
    put(listed, 4, len(listed), 4)
    put(listed, 14, num(head, 40, 2), 2)
    put(listed, 16, len(entries), 4)
    put(listed, 20, 24, 2)
    out[m["user"]:m["user"]+m["r"]] = assemble(head, [main[0], listed, *main[1:]])
    m.update(high=idx, named=pos)


def large(source, *, outside=False, both=False):
    # Keep the low-numbered records intact. Increase the last MFT run to
    # pass the first bitmap cluster. Put one continuation in that new part.
    raw, m = (external if outside else linked)(source, 2)
    out = bytearray(raw)
    c, r, vb, rb = m["c"], m["r"], m["vb"], m["rb"]
    assert (c, r) == (512, 1024)
    _, head, attrs = raw_attrs(raw, 0)
    kind = {num(a, 0, 4): bytearray(a) for _, a in attrs}
    start, old, count = m["segments"][-1]
    total = 4160
    size = total*r
    units = size//c-start
    target = (34<<20)//c
    for i in range(units):
        assert not active(out, vb, target+i)
        bit(out, vb, target+i, 1)
    for i in range(count):
        assert active(out, vb, old+i)
        bit(out, vb, old+i, 0)
    out[target*c:(target+count)*c] = raw[old*c:(old+count)*c]
    out[old*c:(old+count)*c] = bytes(count*c)
    m["segments"][-1] = (start, target, units)
    m["user"] = location(m, 64)
    _, template, _ = raw_attrs(source, 58)
    assert num(template, 22, 2) == 0 and ((start+count)*c) % r == 0
    for i in range((start+count)*c//r, total):
        put(template, 44, i, 4)
        pos = location(m, i)
        out[pos:pos+r] = fix(template)
    for at in (40, 48, 56):
        put(kind[128], at, size, 8)
    ext = run_attr(kind[128], 0, target, start, units)
    idx = m["slots"][-1]
    pos = location(m, idx)
    out[pos:pos+r] = child(head, idx, num(raw, pos+16, 2), 0, ext)
    assert physical(kind[176]) == (rb//c, 1)
    second = (30<<20)//c
    assert not active(out, vb, second)
    bit(out, vb, second, 1)
    out[second*c:(second+1)*c] = bytes(c)
    for at in (48, 56):
        put(kind[176], at, total//8, 8)
    put(kind[176], 40, 2*c, 8)
    idx = 4104
    pos = location(m, idx)
    continuation = run_attr(kind[176], 0, second, 1, 1)
    out[pos:pos+r] = child(head, idx, 83, 0, continuation)
    bit(out, second*c, idx-8*c, 1)
    listing = raw[m["start"]:m["start"]+m["size"]] if outside else kind[32][24:]
    if both:
        first = kind.pop(176)
        put(first, 14, 0, 2)
        first_slot = 58
        at = location(m, first_slot)
        assert not active(out, rb, first_slot)
        out[at:at+r] = child(head, first_slot, 81, 0, first)
        bit(out, rb, first_slot, 1)
        listing = listing[:-32]+entry(first, first_slot, 81)
        m["first_slot"] = first_slot
    root_list(out, m, head, kind, listing+entry(continuation, idx, 83))
    m.update(idx=idx, pos=pos, second=second*c)
    higher_stream(out, source, m)
    assert len(out) == len(source)
    return bytes(out), m


def contiguous(source):
    # No data extent links at all. Only the bitmap is external.
    start, c, r = layout(source)
    _, head, attrs = raw_attrs(source, 0)
    kind = {num(a, 0, 4): a for _, a in attrs}
    bitmap = bytearray(kind.pop(176))
    table, units = physical(kind[128])
    seq = num(head, 16, 2)
    idx = 58
    pos = start+idx*r
    rb = physical(bitmap)[0]*c
    assert not active(source, rb, idx) and table*c == start
    out = bytearray(source)
    bit(out, rb, idx, 1)
    put(bitmap, 14, 0, 2)
    out[pos:pos+r] = child(head, idx, 81, 0, bitmap)
    entries = b"".join(entry(kind[k], 0, seq) for k in sorted(kind))+entry(bitmap, idx, 81)
    listed = bytearray(24)
    put(listed, 0, 32, 4)
    put(listed, 14, num(head, 40, 2), 2)
    put(listed, 20, 24, 2)
    kind[32] = listed
    m = dict(m=start, c=c, r=r, rb=rb, mirror=num(source, 56)*c, idx=idx, pos=pos)
    root_list(out, m, head, kind, entries)
    assert len(out) == len(source) and units*c >= 66*r
    return bytes(out), m


def corroborate(raw, m):
    with TemporaryDirectory() as folder:
        path = Path(folder)/"volume"
        path.write_bytes(raw)
        path.chmod(0o400)
        data = tool("ntfscat", "-i", "0", "-a", "176", path)
        rb = m["rb"]
        if "second" in m:
            assert data == raw[rb:rb+512]+raw[m["second"]:m["second"]+8]
            assert active(data, 0, m["high"])
        else:
            assert data == raw[rb:rb+16]
        if "first_slot" in m:
            assert active(data, 0, m["first_slot"])
        assert active(data, 0, m["idx"]) and path.read_bytes() == raw


def proof(report, n, segments=1, links=1):
    chain_proof(report, n)
    for obj in report["candidates"]:
        item, = [e for e in obj["evidence"] if e["check"] == "MFT record bitmap"]
        assert item["result"] == "corroborated"
        assert item["reason"].startswith(f"bitmap segments {segments}, linked records {links},")
        assert obj["file"]["key"]["object"] not in ("58", "4104", "4139")


def covered(builder):
    def build(source, n=2):
        image, m = builder(source, n)
        corroborate(image, m)
        return image, m
    return build


def extra(exe, previous):
    source, wanted = new(512, 512)
    def cases():
        yield contiguous(source)
        yield moved(source)
        yield moved_external(source)
        for outside in (False, True):
            for both in (False, True):
                yield large(source, outside=outside, both=both)

    for raw, m in cases():
        independent(raw, wanted)
        corroborate(raw, m)
        split = "second" in m
        n = 2 if 'segments' in m else 0
        links = 1+int('first_slot' in m)
        with TemporaryDirectory() as td:
            job = ImageJob(exe, Path(td), "ntfs", raw)
            report, parts = job.run("--include-live", "--save-index")
            proof(report, n, 2 if split else 1, links)
            assert sorted(parts) == sorted(wanted)
            print("NT05f extra", m["idx"], n, len(parts), sum(map(len, parts)), flush=True)
            if split:
                selected = job.run("--include-live", "--from-index", report["summary"]["index_id"],
                                   "--candidate", next(c["id"] for c in report["candidates"]
                                                       if c["file"]["key"].get("stream") == "notes"))
                assert selected[1] == [wanted[1]]
                # A missing user extension and a missing bitmap continuation
                # must not have the same effect on unrelated user records.
                for at in (m["named"], m["second"]+5):
                    r, remain = job.run("--include-live", "--gap", f"{at}:1")
                    assert r["summary"]["status"] == "partial" and sorted(remain) == sorted(wanted[::2])
                    proof(r, 2, 2, links)
                r, intact = job.run("--include-live", "--gap", f'{m["second"]+8}:504')
                assert sorted(intact) == sorted(wanted)
                print("NT05f isolated", len(remain), len(intact), flush=True)
            assert (job.root/"source").read_bytes() == raw
        if previous:
            with TemporaryDirectory() as td:
                deny(ImageJob(previous, Path(td), "ntfs", raw), "--include-live")
                print("NT05f earlier", m["idx"], 0, len(wanted), flush=True)


def changed(raw, m):
    # Run each test on a fresh copy of the same fixture, keeping all
    # other bytes intact. Both fixtures use a nonresident list here.
    r = m["r"]
    pos = m["pos"]
    at = pos+num(raw, pos+20, 2)
    end = m["listing"]+m["list_size"]-32
    assert m["listing"] == m["start"] and num(raw, at, 4) == num(raw, end, 4) == 176
    for name, off in (
        ("mirror", m["mirror"]+18), ("child-sequence", pos+16), ("child-flags", pos+22),
        ("child-base", pos+32), ("child-number", pos+44), ("update-marker", pos+r-1),
        ("entry-identity", end+16), ("entry-sequence", end+22), ("entry-instance", end+24),
        ("entry-kind", end), ("entry-vcn", end+8), ("kind", at), ("instance", at+14),
        ("flags", at+12), ("unit", at+34), ("start", at+16), ("end", at+24),
        ("name", at+9), ("range", at+65),
    ):
        item = bytearray(raw)
        item[off] ^= 1
        yield name, item
    for name, slot in (("data-reuse", m["slots"][0]), ("reserved", 12), ("outside", 8192)):
        item = bytearray(raw)
        put(item, end+16, slot, 6)
        yield name, item
    split = "second" in m
    body = m["second"] if split else m["rb"]
    index = m["idx"]-4096 if split else m["idx"]
    for label, base, target in (("unused", body, index), ("free", m["vb"], body//m["c"])):
        item = bytearray(raw)
        assert active(item, base, target)
        bit(item, base, target, 0)
        yield label, item
    if split:
        _, head, attrs = raw_attrs(raw, 0)
        base = next(p for p, a in attrs if num(a, 0, 4) == 176)
        for name, field, value in (("size", 48, 512), ("allocated", 40, 512),
                                   ("initialized", 56, 519), ("first", 16, 1)):
            item = bytearray(raw)
            root = bytearray(head)
            put(root, base+field, value, 8)
            item[m["m"]:m["m"]+r] = item[m["mirror"]:m["mirror"]+r] = fix(root)
            yield name, item
    else:
        for name, field, value in (("size", 48, 8), ("allocated", 40, 512),
                                   ("initialized", 56, 8), ("empty", 48, 0)):
            item = bytearray(raw)
            put(item, at+field, value, 8)
            yield name, item


def conflict(exe, split):
    source, wanted = new(512, 512 if split else 4096)
    raw, m = large(source, outside=True) if split else moved_external(source)
    count = 0
    for name, sample in changed(raw, m):
        assert bytes(sample) != raw and len(sample) == len(raw)
        with TemporaryDirectory() as td:
            job = ImageJob(exe, Path(td), "ntfs", bytes(sample))
            try:
                deny(job, "--include-live", "--save-index")
            except Exception:
                print("Unexpected result", name, flush=True)
                raise
            assert not snapshot(job.out)
        count += 1
    assert count == 28
    body = m["second"] if split else m["rb"]
    holes = [m["m"], m["mirror"], m["pos"], m["pos"]+m["r"]-1, m["listing"]+m["list_size"]-1,
             m["vb"]+body//m["c"]//8, m["rb"]+2, body+(m["idx"]%4096)//8]
    assert len(set(holes)) == len(holes)
    with TemporaryDirectory() as td:
        job = ImageJob(exe, Path(td), "ntfs", raw)
        for off in holes:
            deny(job, "--include-live", "--gap", f"{off}:1")
        r, parts = job.run("--include-live", "--gap", f'{m["user"]}:1')
        assert parts == [wanted[2]] and r["summary"]["status"] == "partial"
        assert (job.root/"source").read_bytes() == raw
    if split:
        damaged = bytearray(raw)
        bit(damaged, body, m["high"]-4096, 0)
        with TemporaryDirectory() as td:
            job = ImageJob(exe, Path(td), "ntfs", bytes(damaged))
            r, parts = job.run("--include-live")
            assert sorted(parts) == sorted(wanted[::2]) and r["summary"]["status"] == "partial"
    print("NT05f conflicts", int(split), count, len(holes), len(parts), flush=True)


def main(exe, previous):
    for split in (True, False):
        conflict(exe, split)
    extra(exe, previous)
    for build in (moved, moved_external):
        layouts(exe, previous, covered(build), proof, "NT05f")
        if os.getenv("DRE_PRIVATE_MOUNT") == "1":
            native(exe, previous, build, proof, "NT05f")
    if previous:
        versions(exe, previous, "10", tag="NT05f")
    if os.getenv("DRE_RESTART_TEST"):
        interrupt(exe, covered(moved_external), "NT05f")


if __name__ == "__main__":
    require_lab()
    main(Path(sys.argv[1]).resolve(strict=True), Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None)

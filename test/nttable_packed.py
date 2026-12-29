"""NT05g. Rebuild one primary-table extension carrying DATA and BITMAP."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from indexed import deny
from ntboot import new, num
from ntexternal import external
from ntlist import raw_attrs
from nttable import (assemble, bit, entry, interrupt, layouts, linked,
                     native, put, run_attr, versions)
from nttable_bitmap import covered, location, proof, root_list
from restart import snapshot
from selectfiles import Job as ImageJob
from xfsdevices import require_lab


def shared(out, m, head, kind, k, attr):
    idx = m["slots"][k]
    pos = location(m, idx)
    seq = num(out, pos+16, 2)
    start, lcn, count = m["segments"][k+1]
    assert idx >= 16 and (idx+1)*m["r"] <= start*m["c"]
    data = run_attr(kind[128], 0, lcn, start, count)
    bitmap = bytearray(attr)
    put(bitmap, 14, 1, 2)
    b = bytearray(head)
    put(b, 16, seq, 2)
    put(b, 18, 0, 2)
    put(b, 32, num(head, 16, 2)<<48, 8)
    put(b, 44, idx, 4)
    out[pos:pos+m["r"]] = assemble(b, [data, bitmap])
    return entry(bitmap, idx, seq)


def packed(source, n=2, *, outside=False):
    raw, m = (external if outside else linked)(source, n)
    out = bytearray(raw)
    _, head, attrs = raw_attrs(raw, 0)
    kind = {num(a, 0, 4): a for _, a in attrs}
    listing = raw[m["start"]:m["start"]+m["size"]] if outside else kind[32][24:]
    k = 0 if outside else n-1
    ref = shared(out, m, head, kind, k, kind.pop(176))
    assert listing[-32:-28] == ref[:4]
    root_list(out, m, head, kind, listing[:-32]+ref)
    idx = m["slots"][k]
    m.update(idx=idx, pos=location(m, idx))
    assert len(out) == len(source)
    return bytes(out), m


def outside(source, n=2):
    return packed(source, n, outside=True)


def evidence(report, n, pairs=1, **kwargs):
    proof(report, n, **kwargs)
    for obj in report["candidates"]:
        item, = [e for e in obj["evidence"] if e["check"] == "MFT shared extensions"]
        assert item["result"] == "corroborated"
        assert item["reason"].startswith(f"{pairs} paired records, {n} unique extension slots,")


def changes(raw, m):
    pos, head, attrs = raw_attrs(raw, m["idx"])
    assert pos == m["pos"]
    (first, data), (second, bitmap) = attrs
    assert num(data, 0, 4) == 128 and num(bitmap, 0, 4) == 176
    first += pos
    second += pos
    for label, fields in (("only-data", [data]), ("only-bitmap", [bitmap]),
                          ("reordered", [bitmap, data]), ("extra", [data, bitmap, bitmap])):
        item = bytearray(raw)
        item[pos:pos+m["r"]] = assemble(head, fields)
        yield label, item
    listed = m["listing"]+m["list_size"]-32
    for label, off in (("pair-slot", listed+16), ("pair-sequence", listed+22),
                       ("pair-instance", listed+24), ("pair-start", listed+8),
                       ("pair-kind", listed), ("header-sequence", pos+16),
                       ("unused", pos+22), ("owner", pos+32), ("record", pos+44),
                       ("torn", pos+m["r"]-1), ("other-slot", listed-32+16),
                       ("other-sequence", listed-32+22)):
        item = bytearray(raw)
        item[off] ^= 1
        yield label, item
    for name, at in (("data", first), ("bitmap", second)):
        for field, offset in (("kind", 0), ("flags", 12), ("instance", 14),
                              ("start", 16), ("end", 24), ("unit", 34)):
            item = bytearray(raw)
            item[at+offset] ^= 1
            yield name+"-"+field, item
    for name, base, index in (("record-usage", m["rb"], m["idx"]),
                              ("map-usage", m["vb"], m["rb"]//m["c"]),
                              ("table-usage", m["vb"], m["segments"][1][1])):
        item = bytearray(raw)
        bit(item, base, index, 0)
        yield name, item
    item = bytearray(raw)
    put(item, listed+24, 0, 2)
    put(item, second+14, 0, 2)
    yield "shared-instance", item
    item = bytearray(raw)
    item[second:second+len(bitmap)] = run_attr(bitmap, 1, m["segments"][1][1], 0, 1)
    yield "overlap", item


def conflict(exe):
    source, wanted = new(512, 4096)
    raw, m = outside(source)
    count = 0
    for label, item in changes(raw, m):
        assert item != raw and len(raw) == len(item), label
        with TemporaryDirectory() as td:
            job = ImageJob(exe, Path(td), "ntfs", bytes(item))
            try:
                deny(job, "--include-live", "--save-index")
            except Exception:
                print("unexpected result", label, flush=True)
                raise
            assert not snapshot(job.out)
        count += 1
    assert count == 33, count
    holes = [m["m"], m["mirror"], m["pos"], m["pos"]+m["r"]-1, m["extensions"][1],
             m["listing"]+m["list_size"]-1, m["rb"]+2, m["vb"]+(m["rb"]//m["c"])//8]
    assert len(set(holes)) == len(holes)
    with TemporaryDirectory() as td:
        job = ImageJob(exe, Path(td), "ntfs", raw)
        for off in holes:
            deny(job, "--include-live", "--gap", f"{off}:1")
        report, parts = job.run("--include-live", "--gap", f'{m["user"]}:1')
        assert parts == [wanted[2]] and report["summary"]["status"] == "partial"
        evidence(report, 2)
        _, intact = job.run("--include-live", "--gap", f'{m["rb"]+16}:1')
        assert sorted(intact) == sorted(wanted)
        assert (job.root/"source").read_bytes() == raw
    print("NT05g conflicts", count, len(holes), len(parts), len(intact), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    previous = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    conflict(exe)
    for make, tag in ((packed, "NT05g-inline"), (outside, "NT05g-external")):
        layouts(exe, previous, covered(make), evidence, tag)
        if os.getenv("DRE_PRIVATE_MOUNT") == "1":
            native(exe, previous, make, evidence, tag)
    if previous:
        versions(exe, previous, old="13", tag="NT05g")
    if os.getenv("DRE_RESTART_TEST"):
        interrupt(exe, outside, "NT05g")

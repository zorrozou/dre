"""NT05i. Move and split the NTFS volume bitmap separately from MFT allocation."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import tool
from indexed import deny
from ntboot import new, num
from ntfs import layout
from ntlist import raw_attrs
from nttable import (active, assemble, bit, entry, independent, interrupt,
                     layouts, native, physical, put, run_attr, versions)
from nttable_bitmap import child, location
from nttable_packed import outside as packed
from restart import snapshot
from selectfiles import Job as ImageJob
from xfsdevices import require_lab


def seed(source, n):
    if n == 2:
        return packed(source)
    m, c, r = layout(source)
    _, _, attrs = raw_attrs(source, 0)
    root = {num(a, 0, 4): a for _, a in attrs}
    first, count = physical(root[128])
    return source, dict(m=m, c=c, r=r, rb=physical(root[176])[0]*c,
                        mirror=num(source, 56)*c, segments=[(0, first, count)])


def volume(source, n=2, *, external=False, reuse=None):
    raw, m = seed(source, n)
    out = bytearray(raw)
    c, r, rb = m["c"], m["r"], m["rb"]
    pos, head, attrs = raw_attrs(raw, 6)
    kind = {num(a, 0, 4): a for _, a in attrs}
    assert set(kind) == {16, 48, 128} and pos == location(m, 6)
    seq = num(head, 16, 2)
    data = kind.pop(128)
    origin, count = physical(data)
    vb = origin*c
    assert num(data, 40) == count*c and num(data, 48) > (count-1)*c
    assert all(active(out, vb, origin+i) for i in range(count))
    entries = [entry(kind[k], 6, seq) for k in sorted(kind)]
    # When split, one layout starts in the base. The other stores every extent
    # in a separate slot. The bitmap itself spans the new allocations.
    cuts = [0, count] if count == 1 else [0, 1, 3, count]
    assert sorted(set(cuts)) == cuts
    own = n == 1 and len(cuts) > 2
    targets, slots, parts = [], [], []

    def space(mib, units):
        target = next(i for i in range((mib << 20)//c, len(out)//c-units-1)
                      if all(not active(out, vb, i+k) for k in range(units))
                      and not any(out[i*c:(i+units)*c]))
        for k in range(units):
            bit(out, vb, target+k, 1)
        return target

    for i, (a, b) in enumerate(zip(cuts, cuts[1:])):
        lcn = space((39, 29, 15)[i], b-a)
        targets.append((a, lcn, b-a))
        if own and i == 0:
            attr = run_attr(data, num(data, 14, 2), lcn, a, b-a)
            kind[128] = attr
            entries.append(entry(attr, 6, seq))
        else:
            slot = 55+i
            assert not active(out, rb, slot)
            bit(out, rb, slot, 1)
            attr = run_attr(data, 0, lcn, a, b-a)
            off = location(m, slot)
            out[off:off+r] = child(head, slot, 91+i, 6, attr)
            if c >= (slot+1)*r:
                alternate = m["mirror"]+slot*r
                out[alternate:alternate+r] = out[off:off+r]
            entries.append(entry(attr, slot, 91+i))
            slots.append(slot)
            parts.append(off)

    payload = b"".join(entries)
    assert len(payload) < c
    table_id = num(head, 40, 2)
    if external:
        if reuse is None:
            start = space(33, 1)*c
        else:
            start = reuse
            assert start%c == 0 and not active(out, vb, start//c)
            bit(out, vb, start//c, 1)
        out[start:start+c] = payload+b"\xa3"*(c-len(payload))
        a = bytearray(64)
        put(a, 0, 32, 4)
        a[8] = 1
        put(a, 40, c, 8)
        for at in (48, 56):
            put(a, at, len(payload), 8)
        kind[32] = run_attr(a, table_id, start//c, 0, 1)
    else:
        a = bytearray(24)+payload
        put(a, 0, 32, 4)
        put(a, 4, len(a), 4)
        put(a, 14, table_id, 2)
        put(a, 16, len(payload), 4)
        put(a, 20, 24, 2)
        kind[32] = a
        start = pos+num(head, 20, 2)+len(kind[16])+24
    out[pos:pos+r] = assemble(head, [kind[k] for k in sorted(kind)])
    if c >= 7*r:
        mirror = m["mirror"]+6*r
        assert raw[mirror:mirror+r] == raw[pos:pos+r]
        out[mirror:mirror+r] = out[pos:pos+r]
    for k in range(count):
        bit(out, vb, origin+k, 0)
    expected = bytes(out[vb:vb+num(data, 48)])
    for a, lcn, size in targets:
        out[lcn*c:(lcn+size)*c] = out[vb+a*c:vb+(a+size)*c]
    out[vb:vb+count*c] = bytes(count*c)
    assert len(out) == len(raw)
    m.update(vol=pos, original=vb, bits=expected, vmap=targets, vslots=slots,
             vparts=parts, vlist=start, vlen=len(payload), user=location(m, 64))
    return bytes(out), m


def corroborate(raw, meta):
    with TemporaryDirectory() as td:
        path = Path(td)/"volume"
        path.write_bytes(raw)
        path.chmod(0o400)
        assert tool("ntfscat", "-i", "6", path) == meta["bits"]
        assert path.read_bytes() == raw

def byte_at(m, cluster):
    c = m["c"]
    logical = cluster//8
    a, lcn, _ = next(v for v in m["vmap"] if v[0]*c <= logical < (v[0]+v[2])*c)
    return (lcn-a)*c+logical


def controls(raw, m):
    c, r, root = m["c"], m["r"], m["vol"]
    listing = m["vlist"]+m["vlen"]-32
    off = m["vparts"][-1]
    first = m["vparts"][0]+num(raw, m["vparts"][0]+20, 2)
    field = off+num(raw, off+20, 2)
    for label, at in (("base", root+16), ("base-slot", root+44), ("base-fixup", root+r-2),
                      ("entry-id", m["vlist"]+24), ("entry-type", m["vlist"]+32),
                      ("child", listing+16), ("sequence", listing+22), ("instance", listing+24),
                      ("vcn", listing+8), ("type", listing), ("child-id", off+44),
                      ("child-sequence", off+16), ("child-base", off+32), ("child-live", off+22),
                      ("child-fixup", off+r-1), ("field-flags", field+12), ("unit", field+34),
                      ("field-id", field+14), ("field-type", field), ("start", field+16),
                      ("end", field+24), ("allocation", first+40), ("size", first+48),
                      ("initialized", first+56), ("name", m["vlist"]+6)):
        item = bytearray(raw)
        item[at] ^= 1
        yield label, item
    for slot in (6, *m["vslots"]):
        item = bytearray(raw)
        bit(item, m["rb"], slot, 0)
        yield "record-"+str(slot), item
    clusters = [lcn for _, lcn, _ in m["vmap"]]+[m["vlist"]//c, m["rb"]//c]
    for lcn in clusters:
        item = bytearray(raw)
        bit(item, byte_at(m, lcn), lcn%8, 0)
        yield "cluster-"+str(lcn), item
    # Each overlap case keeps the slot, instance and VCN bounds unchanged.
    for label, lcn in (("mft", m["m"]//c), ("other-part", m["vmap"][0][1]),
                       ("list", m["vlist"]//c), ("record-bitmap", m["rb"]//c)):
        item = bytearray(raw)
        put(item, field+66, lcn, 3)
        yield label, item


def conflicts(exe):
    source, wanted = new(512, 1024)
    raw, m = volume(source, 2, external=True)
    count = 0
    for label, item in controls(raw, m):
        assert item != raw and len(item) == len(raw), label
        with TemporaryDirectory() as td:
            job = ImageJob(exe, Path(td), "ntfs", bytes(item))
            try:
                deny(job, "--include-live", "--allow-partial", "--save-index")
            except Exception:
                print("unexpected", label, flush=True)
                raise
            assert not snapshot(job.out)
        count += 1
    assert count == 38
    c, r = m["c"], m["r"]
    holes = [m["vol"], m["vol"]+r-1, m["vlist"]+m["vlen"]-1, m["rb"]+m["vslots"][-1]//8,
             *m["vparts"], *(byte_at(m, lcn) for _, lcn, _ in m["vmap"]), byte_at(m, m["vlist"]//c)]
    assert len(set(holes)) == len(holes)
    with TemporaryDirectory() as td:
        job = ImageJob(exe, Path(td), "ntfs", raw)
        for off in holes:
            deny(job, "--include-live", "--allow-partial", "--gap", f"{off}:1")
        assert not snapshot(job.out)
        report, only = job.run("--include-live", "--gap", f'{m["user"]}:1')
        assert report["summary"]["status"] == "partial" and only == [wanted[2]]
        _, full = job.run("--include-live", "--gap", f'{m["original"]}:1')
        assert sorted(full) == sorted(wanted)
        assert (job.root/"source").read_bytes() == raw
    print("NT05i conflicts", count, len(holes), len(only), len(full), flush=True)

    source, wanted = new(512, 8192)
    raw, m = volume(source, 2, external=True)
    other = m["mirror"]+6*m["r"]
    item = bytearray(raw)
    item[other:other+m["r"]] = source[other:other+m["r"]]
    assert item != raw
    with TemporaryDirectory() as td:
        deny(ImageJob(exe, Path(td), "ntfs", bytes(item)), "--include-live")
    with TemporaryDirectory() as td:
        job = ImageJob(exe, Path(td), "ntfs", raw)
        deny(job, "--include-live", "--gap", f"{other}:1")
        assert not snapshot(job.out)
        report, full = job.run("--include-live")
        assert sorted(full) == sorted(wanted)
        assert all(any(e["check"] == "NTFS volume bitmap" and "additional mirror pairs 1," in e["reason"]
                       for e in o["evidence"]) for o in report["candidates"])
    print("NT05i mirror", 2, len(full), flush=True)

def redirect(source, raw, m, lcn, size):
    _, head, attrs = raw_attrs(source, 65)
    original, = [a for _, a in attrs if num(a, 0, 4) == 128]
    units = (size-1)//m["c"]+1
    item = run_attr(original, num(original, 14, 2), lcn, 0, units)
    for at, length in ((40, units*m["c"]), (48, size), (56, size)):
        put(item, at, length, 8)
    pos = location(m, 65)
    out = bytearray(raw)
    out[pos:pos+m["r"]] = assemble(head, [item if a == original else a for _, a in attrs])
    return out


def ranges(exe):
    count = 0
    for c in (1024, 8192):
        source, wanted = new(512, c)
        raw, m = volume(source, 2, external=True)
        for lcn in [i for _, i, _ in m["vmap"]]+[m["vlist"]//c]:
            damaged = redirect(source, raw, m, lcn, c)
            with TemporaryDirectory() as td:
                job = ImageJob(exe, Path(td), "ntfs", bytes(damaged))
                r, files = job.run("--include-live", "--allow-partial")
                assert sorted(files) == sorted(wanted[:2])
                item, = [o for o in r["candidates"] if o["file"]["key"]["object"] == "65"]
                run, = item["file"]["runs"]
                assert run["state"] == "missing" and run["reason"] == "reserved NTFS system metadata"
                assert not item["readable"] and run["length"] == c
                count += 1
    print("NT05i reserved", count, flush=True)

    # Place a large stream in the last bitmap extent. Lose one byte
    # describing the middle eight clusters, independently of system bits.
    source, wanted = new(512, 1024)
    raw, m = volume(source, 2, external=True)
    c = m["c"]
    target = next(k for k in range((35 << 20)//c, (38 << 20)//c, 8)
                  if all(not active(m["bits"], 0, k+i) for i in range(24)))
    data = bytes(i%239 for i in range(24*c))
    out = redirect(source, raw, m, target, len(data))
    out[target*c:(target+24)*c] = data
    for i in range(24):
        k = target+i
        bit(out, byte_at(m, k), k%8, 1)
    where = byte_at(m, target+8)
    assert m["vmap"][-1][1]*c <= where < (m["vmap"][-1][1]+m["vmap"][-1][2])*c
    independent(bytes(out), wanted[:2]+[data])
    with TemporaryDirectory() as td:
        job = ImageJob(exe, Path(td), "ntfs", bytes(out))
        r, all_files = job.run("--include-live", "--save-index")
        assert sorted(all_files) == sorted(wanted[:2]+[data])
        args = ("--include-live", "--gap", f"{where}:1")
        deny(job, *args, "--from-index", r["summary"]["index_id"])
        partial, keep = job.run(*args)
        assert sorted(keep) == sorted(wanted[:2]) and partial["summary"]["status"] == "partial"
        report, pieces = job.run(*args, "--allow-partial")
        assert sorted(pieces) == sorted(wanted[:2]+[data[:8*c], data[16*c:]])
        item, = [o for o in report["candidates"] if o["grade"] == "partial"]
        assert item["readable"] == 16*c
        assert [(x["offset"], x["length"]) for x in item["content"]
                if x["state"] == "missing"] == [(8*c, 8*c)]
        assert all(rec["verified"] for rec in report["receipts"])
        assert (job.root/"source").read_bytes() == out
    print("NT05i partial", len(data), 8*c, item["readable"], len(keep), len(pieces), flush=True)

def overwritten(exe):
    from ext4 import kernel_image
    body = b"DRE-kernel-data\n"*8192+b"EndOfRecord"
    source = kernel_image("ntfs")
    start = source.index(body)
    saved = 0
    for n in (1, 2):
        for i in (0, 16, 32):
            raw, m = volume(source, n, external=True, reuse=start+i*4096)
            c = m["c"]
            assert c == 4096 and raw[m["vlist"]:m["vlist"]+c] != source[m["vlist"]:m["vlist"]+c]
            lo, hi = i*c, min((i+1)*c, len(body))
            assert raw[start:start+lo] == body[:lo]
            assert raw[start+hi:start+len(body)] == body[hi:]
            with TemporaryDirectory() as td:
                job = ImageJob(exe, Path(td), "ntfs", raw)
                base, others = job.run("--save-index")
                assert sorted(others) == [b"", b"abc"]
                result, parts = job.run("--allow-partial", "--from-index", base["summary"]["index_id"])
                target, = [v for v in result["candidates"] if v["file"]["size"] == len(body)]
                assert target["file"]["status"] == "deleted" and target["grade"] == "partial"
                missing, = [x for x in target["file"]["runs"] if x["state"] == "missing"]
                assert (missing["offset"], missing["length"]) == (lo, hi-lo)
                assert missing["reason"] == "reserved NTFS system metadata"
                assert target["readable"] == len(body)-(hi-lo)
                spans = [(p, data) for p, data in ((0, body[:lo]), (hi, body[hi:])) if data]
                assert sorted(parts) == sorted(others+[data for _, data in spans])
                delivered = [(rec["logical"]["offset"], data)
                             for rec, data in zip(result["receipts"], parts, strict=True)
                             if len(data) > 3]
                assert sorted(delivered) == spans
                assert all(rec["verified"] for rec in result["receipts"])
                assert (job.root/"source").read_bytes() == raw
                saved += target["readable"]
    print("NT05i overwritten", 6, saved, 6*len(body)-saved, flush=True)

def checked(external):
    def build(source, n=2):
        raw, m = volume(source, n, external=external)
        corroborate(raw, m)
        return raw, m

    def evidence(report, n):
        for obj in report["candidates"]:
            row, = [e for e in obj["evidence"] if e["check"] == "NTFS volume bitmap"]
            assert row["result"] == "corroborated"
            form = "nonresident" if external else "resident"
            assert f", {form} list, " in row["reason"]
            assert obj["file"]["key"]["object"] not in ("6", "55", "56", "57")
            chain = [e for e in obj["evidence"] if e["check"] == "MFT shared extensions"]
            assert len(chain) == n-1
            assert row["reason"].startswith(("volume bitmap segments 1, linked records 1, ",
                f"volume bitmap segments 3, linked records {n+1}, "))

    return build, evidence


def large_mirror(exe, previous):
    for s, c in ((512, 32768), (512, 65536), (4096, 65536)):
        source, wanted = new(s, c)
        for external in (False, True):
            build, proof = checked(external)
            raw, m = build(source, 1)
            independent(raw, wanted)
            pairs = 1+int(56*m["r"] <= c)
            with TemporaryDirectory() as td:
                job = ImageJob(exe, Path(td), "ntfs", raw)
                r, outputs = job.run("--include-live")
                assert sorted(outputs) == sorted(wanted)
                proof(r, 1)
                assert all(any(e["check"] == "NTFS volume bitmap" and
                               f"additional mirror pairs {pairs}," in e["reason"]
                               for e in obj["evidence"]) for obj in r["candidates"])
                assert all(rec["verified"] for rec in r["receipts"])
                if pairs == 2:
                    at = m["mirror"]+55*m["r"]
                    deny(job, "--include-live", "--gap", f"{at}:1")
                assert (job.root/"source").read_bytes() == raw
            if pairs == 2:
                different = bytearray(raw)
                different[at+16] ^= 1
                with TemporaryDirectory() as td:
                    deny(ImageJob(exe, Path(td), "ntfs", bytes(different)), "--include-live")
            print("NT05i large", s, c, int(external), pairs, len(outputs), sum(map(len, outputs)), flush=True)
            if previous:
                with TemporaryDirectory() as td:
                    deny(ImageJob(previous, Path(td), "ntfs", raw), "--include-live")
                    print("NT05i-large previous", s, c, int(external), 0, len(outputs), flush=True)

def main(exe, previous):
    conflicts(exe)
    ranges(exe)
    large_mirror(exe, previous)
    if os.getenv("DRE_PRIVATE_MOUNT") == "1":
        overwritten(exe)
    source, wanted = new(512, 512)
    for external, tag in ((False, "NT05i-inline"), (True, "NT05i-external")):
        build, proof = checked(external)
        for n in (1, 2):
            raw, m = build(source, n)
            assert len(m["vmap"]) == 3 and len(m["vslots"]) == n+1
            independent(raw, wanted)
            with TemporaryDirectory() as td:
                job = ImageJob(exe, Path(td), "ntfs", raw)
                report, files = job.run("--include-live", "--save-index")
                proof(report, n)
                assert len(files) == 3 and sorted(files) == sorted(wanted)
                assert all(rec["verified"] for rec in report["receipts"])
                assert (job.root/"source").read_bytes() == raw
                print(tag, "streams", 512, 512, n, len(files), sum(map(len, files)), flush=True)
            if previous:
                with TemporaryDirectory() as td:
                    deny(ImageJob(previous, Path(td), "ntfs", raw), "--include-live")
                    print(tag, "previous", 512, 512, n, 0, len(files), flush=True)
        layouts(exe, previous, build, proof, tag)
        if os.getenv("DRE_PRIVATE_MOUNT") == "1":
            native(exe, previous, build, proof, tag)
    if previous:
        versions(exe, previous, old="14", tag="NT05i-upgrade")
    if os.getenv("DRE_RESTART_TEST"):
        interrupt(exe, checked(True)[0], "NT05i")


if __name__ == "__main__":
    require_lab()
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None)

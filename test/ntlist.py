"""Real attribute lists from ntfs-3g. Private, disposable ordinary files only."""
from pathlib import Path
import hashlib
import os
import re
import struct
import sys
import tempfile

from ext4 import tool
from ntfs import layout
from selectfiles import Job


def fresh(root, sector=512):
    image = root / "disk"
    with image.open("xb") as out:
        out.truncate(48 << 20)
    tool("mkntfs", "-F", "-Q", "-s", sector, "-c", 4096, image)
    return image


def insert(image, body, stream=""):
    src = image.parent / "payload"
    src.write_bytes(body)
    opt = ["-N", stream] if stream else []
    tool("ntfscp", *opt, image, src, "/report")


def oracle(image, known):
    dump = tool("ntfsinfo", "-v", "-t", "-F", "/report", image).decode()
    assert "Dumping attribute $ATTRIBUTE_LIST" in dump
    for name, expected in known.items():
        actual = tool("ntfscat", *(["-n", name] if name else []), image, "/report")
        assert expected == actual, name
    return dump


def streams(sector, count):
    with tempfile.TemporaryDirectory() as tmp:
        image = fresh(Path(tmp), sector)
        known = {"": b"base-data"}
        insert(image, known[""])
        for i in range(count):
            name = f"Result{i}" if i+1 != count else "archive-long"
            body = hashlib.shake_256(name.encode()).digest(8197+i if i % 3 == 0 else 65+i)
            insert(image, body, name)
            known[name] = body
        info = oracle(image, known)
        numbers = re.findall(r"Dumping attribute \$DATA .*?from mft record (\d+)", info)
        assert len(numbers) == len(known) and len(set(numbers)) > 1
        return image.read_bytes(), known, info


def multiple():
    with tempfile.TemporaryDirectory() as tmp:
        image = fresh(Path(tmp))
        insert(image, b"base-data")
        for n in range(1, 416):
            tool("ntfsfallocate", "-l", 4096, "-o", n*8192, image, "/report")
        size = 831*4096
        before = b"base-data" + bytes(size-9)
        info = oracle(image, {"": before})
        assert info.count("Dumping attribute $DATA") >= 3
        sparse = image.read_bytes()
        after = hashlib.shake_256(b"multiple").digest(size)
        insert(image, after)
        info = oracle(image, {"": after})
        assert info.count("Dumping attribute $DATA") >= 4
        return sparse, before, image.read_bytes(), after, info


def raw_attrs(data, ino):
    mft, _, size = layout(data)
    pos = mft+ino*size
    b = bytearray(data[pos:pos+size])
    assert b[:4] == b"FILE"
    usa, slots = struct.unpack_from("<HH", b, 4)
    stride = size//(slots-1)
    for i in range(1, slots):
        assert b[stride*i-2:stride*i] == b[usa:usa+2]
        b[stride*i-2:stride*i] = b[usa+i*2:usa+i*2+2]
    offset = struct.unpack_from("<H", b, 20)[0]
    attrs = []
    while struct.unpack_from("<I", b, offset)[0] != 0xffffffff:
        _, length = struct.unpack_from("<II", b, offset)
        assert 24 <= length <= len(b)-offset
        attrs.append((offset, bytes(b[offset:offset+length])))
        offset += length
    return pos, b, attrs


def list_layout(raw, ino=64):
    _, _, records = raw_attrs(raw, ino)
    entry, = [a for _, a in records if a[:4] == b"\x20\0\0\0"]
    assert entry[8] and struct.unpack_from("<Q", entry, 16)[0] == 0
    offset = struct.unpack_from("<H", entry, 32)[0]
    # The original fixtures used one 4 KiB cluster. Include split lists on
    # smaller clusters, keeping physical addresses for targeted test gaps.
    cluster = layout(raw)[1]
    size = struct.unpack_from("<Q", entry, 48)[0]
    assert 0 < size <= 1<<20
    blocks = []
    lcn = 0
    while entry[offset]:
        width, amount = divmod(entry[offset], 16)
        offset += 1
        assert 1 <= width <= 8 and 1 <= amount <= 8 and offset+amount+width <= len(entry)
        length = int.from_bytes(entry[offset:offset+amount], "little")
        offset += amount
        lcn += int.from_bytes(entry[offset:offset+width], "little", signed=True)
        offset += width
        assert 0 < length <= len(raw)//cluster and lcn > 0 and (lcn+length)*cluster <= len(raw)
        assert (len(blocks)+length)*cluster <= (1<<20)+cluster
        blocks.extend((lcn+i)*cluster for i in range(length))
    assert len(blocks)*cluster >= size and len(blocks)==len(set(blocks))
    listing = b"".join(raw[p:p+cluster] for p in blocks)[:size]
    cursor = 0
    tos = []
    while cursor < size:
        typ, n, chars, off, low, ref, instance = struct.unpack_from("<IHBBQQH", listing, cursor)
        assert n >= 26 and cursor+n <= size and off+2*chars <= n
        name = listing[cursor+off:cursor+off+2*chars].decode("utf-16-le")
        physical = blocks[cursor//cluster]+cursor%cluster
        tos.append((physical, typ, ref & ((1 << 48)-1), instance, name, low))
        cursor += n
    return tos


def job(exe, raw, *opts, live=True):
    with tempfile.TemporaryDirectory() as tmp:
        flags = ["--include-live"] if live else []
        return Job(exe, Path(tmp).resolve(), "ntfs", raw).run(*flags, *opts)


def verify(report, bodies, expected, path=True, deleted=False):
    items = report["candidates"] or []
    by_id = {c["id"]: c for c in items}
    actual = {}
    assert len(items) == len(by_id) == len(expected) == len(bodies)
    for receipt, payload in zip(report["receipts"] or [], bodies, strict=True):
        assert receipt["verified"]
        item = by_id[receipt["candidate_id"]]
        obj = item["file"]
        assert item["grade"] == "mapped" and obj["status"] == ("deleted" if deleted else "live")
        assert any(e["check"] == "NTFS attribute list" for e in obj["evidence"])
        assert bool([link for link in obj.get("links", []) if link["proven"]]) == path
        if path:
            assert obj["links"][0]["path"] == "report"
        actual[obj["key"].get("stream", "")] = payload
    assert actual == expected, (len(actual), len(expected), list(actual.keys())[:5])


def resume_check(raw):
    # Exercise every cursor in a new scanner through the public harness.
    import subprocess
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        (root / "ntfs").mkdir()
        (root / "ntfs"/"data.data").write_bytes(raw)
        subprocess.run(["go", "test", "-v", "-count=1", "-run",
                        "^TestDriverFixtures$/^ntfs$", "./pkg/dre"],
                       env=dict(os.environ, DRE_DRIVER_FIXTURES=str(root)),
                       check=True, timeout=180)


def bad(raw, pos, value=None):
    damaged = bytearray(raw)
    if value is None:
        damaged[pos] ^= 1
    else:
        damaged[pos:pos+len(value)] = value
    return bytes(damaged)


def check_streams(exe):
    for sector, count in [(512, 44), (4096, 91), (512, 141)]:
        raw, expected, info = streams(sector, count)
        r, bodies = job(exe, raw)
        verify(r, bodies, expected)
        assert not r["filesystems"][0].get("issues")
        assert all(it["file"]["key"]["object"] == "64" for it in r["candidates"])
        chosen = next(c for c in r["candidates"] if c["file"]["key"].get("stream") == "archive-long")
        single, selected = job(exe, raw, "--candidate", chosen["id"])
        assert selected == [expected["archive-long"]]
        assert single["receipts"][0]["candidate_id"] == chosen["id"]
        if count > 128:
            assert r["filesystems"][0]["batches"] >= 2
            resume_check(raw)
        records = re.findall(r"Dumping attribute \$DATA .*?from mft record (\d+)", info)
        print("NT04 sector", sector, len(expected), "streams", sum(map(len, expected.values())),
              "bytes in", len(set(records)), "records", flush=True)


def isolate(exe):
    raw, known, _ = streams(512, 8)
    refs = list_layout(raw)
    pos, _, number, _, _, _ = next(v for v in refs if v[4] == "archive-long")
    assert number == 65
    base, _, _ = raw_attrs(raw, number)
    no_last = {k: v for k, v in known.items() if k != "archive-long"}
    filename, = [x for x in refs if x[1] == 0x30]
    assert filename[2] == number
    for delta in (16, 32, 38, 44, 510, 1022):
        r, bodies = job(exe, bad(raw, base+delta))
        verify(r, bodies, no_last, False)
        assert r["filesystems"][0].get("issues")
    for delta in (22, 24, 26):
        r, bodies = job(exe, bad(raw, pos+delta, b"\x70"))
        verify(r, bodies, no_last)
    # Damage only the name reference. Do not promote an unrelated alias.
    for stale in (b"\x00", b"\x02"):
        r, bodies = job(exe, bad(raw, filename[0]+22, stale))
        verify(r, bodies, known, False)
    r, bodies = job(exe, raw, "--gap", f"{base+17}:1")
    verify(r, bodies, no_last, False)
    start = refs[0][0]
    # Recursive list, unaligned record, invalid name, duplicate slot, old base.
    first_data = next(x for x in refs if x[1] == 128)
    for image in (bad(raw, start, b"\x20"), bad(raw, start+4, b"\x1b"),
                  bad(raw, pos+7, b"\x0a"), bad(raw, first_data[0]+24, b"\0\0"),
                  bad(raw, start+22), bad(raw, pos+6, b"\xff")):
        r, bodies = job(exe, image)
        assert not bodies and not r["candidates"] and r["filesystems"][0]["issues"]
    r, bodies = job(exe, raw, "--gap", f"{start+7}:1")
    assert not bodies and not r["candidates"]
    print("NT04 19 malformed or missing list/reference/record cases, independent names and streams", flush=True)


def check_multiple(exe):
    sparse, before, full, after, _ = multiple()
    for raw, body in [(sparse, before), (full, after)]:
        report, outputs = job(exe, raw)
        verify(report, outputs, {"": body})
        assert not report["filesystems"][0].get("issues")
    # The first reference is in the base record, the others in extension
    # records. Their runlist deltas start from zero independently.
    data = [v for v in list_layout(full) if v[1] == 128]
    assert len(data) >= 4 and data[0][5] == 0
    idx = len(data)//2
    ref, _, number, _, _, low = data[idx]
    start, end = low*4096, data[idx+1][5]*4096
    pos, _, attrs = raw_attrs(full, number)
    at, = [p for p, a in attrs if a[:4] == b"\x80\0\0\0"]
    gap = ["--gap", f"{pos+16}:1"]
    for extra in ([], ["--allow-partial"]):
        report, outputs = job(exe, full, *gap, *extra)
        candidate, = report["candidates"]
        assert candidate["grade"] == "partial" and candidate["readable"] == len(after)-(end-start)
        lost, = [r for r in candidate["file"]["runs"] if r["state"] == "missing"]
        assert lost["offset"] == start and lost["length"] == end-start
        if not extra:
            assert not outputs
            continue
        covered = 0
        for receipt, part in zip(report["receipts"], outputs, strict=True):
            cursor = receipt["logical"]["offset"]
            if covered == start:
                covered = end
            assert cursor == covered and part == after[cursor:cursor+len(part)]
            covered += len(part)
        assert covered == len(after)
    for fault in [ref+8, ref+22, ref+24, pos+32, pos+at+16, pos+at+24]:
        report, outputs = job(exe, bad(full, fault))
        assert not outputs and report["filesystems"][0]["issues"]
    print("NT04", len(data), "segments, size", len(after), "missing", start, end-start,
          "survivors", len(after)-(end-start), "no shifting and six conflicting references", flush=True)


def parity(exe, raw, source, record, expected):
    from mdread import graph
    from mdten import compare
    from parity import encode
    from stack import signature
    from storage import storage_job
    unit = 4096
    cells = encode(raw, 6, 5, 4, unit)
    page = list_layout(raw, record)[0][0]
    p = (page//(2*unit))*unit+17
    logical = (p//unit)*2*unit+p%unit
    for lost in (False, True):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp).resolve()
            spec = graph(folder, cells, len(raw), level=6, layout=5, unit=unit, absent=(0, 1),
                         holes={2: [(p, 1)]} if lost else None, span=len(cells[0])+(2 << 20))
            report, got = storage_job(exe, folder, spec, ["--driver", "ntfs"], replay=False)
            gaps = [(logical, logical+1), (logical+unit, logical+unit+1)] if lost else []
            compare(folder, report, raw, gaps, rebuilt=len(raw)-len(gaps))
            if lost:
                assert not got and not report["candidates"] and report["filesystems"][0]["issues"]
            else:
                assert signature(report) == signature(source) and got == [expected]
    print("IT02 S26 NTFS released list over RAID6 P/Q rebuilt, missing list byte blocks output", flush=True)


def kernel(exe):
    from ext4 import kernel_image
    from allocation import inspect
    expected = bytes(4096).join(hashlib.shake_256(str(i).encode()).digest(4096) for i in range(416))
    for deleted in (False, True):
        raw = kernel_image("ntfs-list-deleted" if deleted else "ntfs-list")
        r, bodies = job(exe, raw, live=not deleted)
        verify(r, bodies, {"": expected}, not deleted, deleted)
        candidate, = r["candidates"]
        record = int(candidate["file"]["key"]["object"])
        refs = [v for v in list_layout(raw, record) if v[1] == 0x80]
        assert len(refs) >= 3 and refs[0][2] != record
        runs = candidate["file"]["runs"]
        assert len(runs) == 831
        for j, run in enumerate(runs):
            assert run["offset"] == j*4096 and run["length"] == 4096
            if j % 2:
                assert run["state"] == "known_zero"
            else:
                assert run["state"] == "data"
                physical = run["physical"]
                assert raw[physical:physical+4096] == expected[j*4096:(j+1)*4096]
        if deleted:
            block = runs[610]["physical"]
            a = inspect(exe, raw, "ntfs", block, 4096, "--allocation-history")
            assert a["free_bytes"] == 4096
            assert any(x["kind"] == "claim" and x.get("owner", "").startswith(f"{record}/")
                       for x in a["evidence"])
            wrong = job(exe, raw, "--directory", "report", live=False)[1]
            assert not wrong
            parity(exe, raw, r, record, expected)
        print("NT04 kernel", candidate["file"]["status"], len(refs), "records",
              len(expected), "bytes 416 data and 415 sparse, path", not deleted, flush=True)


if __name__ == "__main__":
    if os.getenv("DRE_REMOTE_LAB") != "1" or os.geteuid() == 0:
        raise RuntimeError("requires the unprivileged remote lab")
    exe = Path(sys.argv[1]).resolve()
    check_streams(exe)
    isolate(exe)
    check_multiple(exe)
    if os.getenv("DRE_PRIVATE_MOUNT") == "1":
        kernel(exe)

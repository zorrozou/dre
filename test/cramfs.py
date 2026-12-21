"""Independent CramFS originals, util-linux writer, decoder and broken images."""
import os
from pathlib import Path
from random import Random
import struct
import sys
from tempfile import TemporaryDirectory
import zlib

from acceptance import digest
from btrfsset import index
from ext4 import tool
from restart import verify_indexed_files
from selectfiles import Job
from storage import storage_job, striped


def run(exe, image, *options, live=True):
    with TemporaryDirectory() as tmp:
        job = Job(exe, Path(tmp).resolve(), "cramfs", image)
        args = ["--include-live"] if live else []
        r, bodies = job.run(*args, *options)
        assert (job.root / "source").read_bytes() == image
        return r, bodies


def compare(r, bodies, files):
    fs, = r["filesystems"]
    assert fs["status"] == "completed", fs
    paths = index(r)
    assert paths.keys() == files.keys(), (list(files), list(paths))
    receipts = r.get("receipts") or []
    assert len(receipts) == len(bodies) == len(files)
    by_id = {rec["candidate_id"]: body for rec, body in zip(receipts, bodies, strict=True)
             if rec["verified"] and rec["sha256"] == digest(body)}
    assert len(by_id) == len(files)
    for name, data in files.items():
        obj = paths[name]
        assert obj["grade"] == "mapped" and obj["file"]["status"] == "live", name
        link, = obj["file"]["links"]
        assert link["proven"] and link["visibility"] == "visible"
        assert any(e["check"].endswith("CRC32") and e["result"] == "matched" for e in obj["evidence"])
        assert by_id[obj["id"]] == data, name
    return paths


def make(files, page, order, *args, extract=False):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        src, image, prefix = root / "src", root / "image", root / "inserted"
        src.mkdir()
        prefix.write_bytes(Random(825).randbytes(97))
        for name, data in files.items():
            target = src / name
            target.parent.mkdir(exist_ok=True, parents=True)
            target.write_bytes(data)
        (src / "unoccupied").mkdir()
        if files:
            (src / "link").symlink_to(next(iter(files)))
        opts = [prefix if a == "prefix" else a for a in args]
        tool("mkfs.cramfs", "-N", order, "-b", str(page), "-e", "17", *opts, src, image)
        raw = image.read_bytes()
        if extract:
            target = root / "extract"
            tool("fsck.cramfs", "-b", str(page), "--extract=" + str(target), image)
            for name, data in files.items():
                assert (target / name).read_bytes() == data
            assert raw == image.read_bytes()
        return raw


def originals(page):
    value = Random(107).randbytes(page) + bytes(page) + b"x"*page + b"short"
    return {"docs/alpha": value, "alias": value, "docs/空": b"", "docs/尾部": b"end"*67,
            "zero": bytes(2*page+41), "docs/sub/name": Random(15).randbytes(page+1),
            "a"*252: Random(733).randbytes(page)}


def matrix(exe):
    total = checked = streams = independent = 0
    for page in [512, 1024, 2048, 4096, 8192, 16384, 32768, 65536]:
        files = originals(page)
        for order in ("little", "big"):
            for args in ([], ["-p"], ["-z"], ["-z", "-p", "-i", "prefix"]):
                extract = "-z" not in args
                raw = make(files, page, order, *args, extract=extract)
                paths = compare(*run(exe, raw), files)
                assert paths["docs/alpha"]["id"] != paths["alias"]["id"]
                assert paths["docs/alpha"]["file"]["runs"] == paths["alias"]["file"]["runs"]
                states = [v["state"] for v in paths["alias"]["file"]["runs"]]
                assert states == ["decoded", "known_zero" if "-z" in args else "decoded", "decoded", "decoded"]
                done = set()
                for name, obj in paths.items():
                    for piece in obj["file"].get("runs") or []:
                        if piece["state"] != "decoded":
                            continue
                        at = piece["offset"]
                        source, = piece["unit"]["inputs"]
                        p, n = source["physical"], source["length"]
                        if p in done:
                            continue
                        done.add(p)
                        value = zlib.decompress(raw[p:p+n])
                        assert value == files[name][at:at+piece["length"]]
                checked += 1
                independent += extract
                total += sum(map(len, files.values()))
                streams += len(done)
        print("CR01", page, "bytes/page both byte orders with boot, holes, shifted root and sharing", flush=True)
    print("CR01", checked, "images", independent, "fsck extractions", total, "bytes", streams,
          "unique zlib streams across images", flush=True)


def seal(buf, fmt="<", at=0):
    struct.pack_into(fmt+"I", buf, at+32, 0)
    struct.pack_into(fmt+"I", buf, at+32, zlib.crc32(buf[at:]))
    return bytes(buf)


def changed(image, at, value, fmt="<"):
    buf = bytearray(image)
    struct.pack_into(fmt+"I", buf, at, value)
    return seal(buf, fmt)


def synthetic(fmt):
    # Distinct direct and conventional representations. Consecutive
    # conventional ends follow direct raw AND length-prefixed zlib blocks.
    page = 4096
    parts = [Random(5).randbytes(page), b"B"*page, b"C"*page,
             Random(20).randbytes(page), bytes(page), b"final"]
    table, entry = 128, 76
    disk = bytearray(5*page)
    def pack(at, *args):
        struct.pack_into(fmt+str(len(args))+"I", disk, at, *args)
    def inode(at, mode, size, location, width):
        if fmt == "<":
            pack(at, mode, size, location//4 << 6 | width)
        else:
            pack(at, mode << 16, size << 8, width << 26 | location//4)
    pack(0, 0x28cd3d45, len(disk), 0x903)
    disk[16:32] = b"Compressed ROMFS"
    pack(40, len(parts), 2)
    inode(64, 0x41ed, 16, entry, 0)
    inode(entry, 0x81a4, sum(map(len, parts)), table, 1)
    disk[entry+12:entry+16] = b"name"
    disk[page:2*page] = parts[0]
    second, third = zlib.compress(parts[1]), zlib.compress(parts[2])
    disk[2*page:2*page+len(second)] = second
    struct.pack_into(fmt+"H", disk, 3*page, len(third))
    disk[3*page+2:3*page+2+len(third)] = third
    start = 3*page+2+len(third)
    end = start+page
    disk[start:end] = parts[3]
    pack(table, 0xc0000000 | (page//4), 2*page+len(second),
         0x40000000 | (3*page//4), 0x80000000 | end, end, 0xc0000000 | ((end+3)//4))
    # The final direct block is 4-byte aligned, never word-rounded down.
    aligned = (end+3)//4*4
    disk[aligned:aligned+5] = parts[5]
    return seal(disk, fmt), {"name": b"".join(parts)}


def extended(exe):
    for fmt in ("<", ">"):
        img, files = synthetic(fmt)
        paths = compare(*run(exe, img), files)
        runs = paths["name"]["file"]["runs"]
        assert [x["state"] for x in runs] == ["data", "decoded", "decoded", "data", "known_zero", "data"]
        assert runs[0]["physical"] == 4096 and runs[2]["unit"]["inputs"][0]["physical"] == 12290
        assert runs[3]["physical"] == 12290 + len(zlib.compress(b"C"*4096))
        mutations = [
            (8, 0x103), (8, 0x803), (40, 7), (44, 0), (44, 19), (128, 0xc0000000 | 32),
            (128, 0xc0000000 | 19), (132, 8191), (132, len(img)+1),
            (136, 0x40000000 | (len(img)//4)), (136, 0x40000000 | 19),
            (140, 0x80000000 | (runs[3]["physical"]+4095)), (148, 0xc0000000 | (len(img)//4-1))]
        for at, value in mutations:
            bad = changed(img, at, value, fmt)
            r, bodies = run(exe, bad, "--allow-partial")
            assert not bodies and not r["candidates"], (fmt, at, value)
        print("CR01", fmt, "direct/ordinary raw and compressed, hole, tail and", len(mutations),
              "re-sealed invalid layouts", flush=True)


def follow(exe):
    files = originals(4096)
    img = make(files, 4096, "big", "-p", "-z", "-i", "prefix")
    paths = compare(*run(exe, img), files)
    compare(*run(exe, b"x"*512 + img[512:]), files)
    assert not run(exe, img, live=False)[1]
    _, data = run(exe, img, "--directory", "docs")
    assert sorted(data) == sorted(body for path, body in files.items() if path.startswith("docs/"))
    with TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        spec = striped(root, img + bytes(-len(img) % (512*3)), 512, 3)
        compare(*storage_job(exe, root, spec, ["--driver", "cramfs", "--include-live"]), files)
    with TemporaryDirectory() as tmp:
        path = Path(tmp) / "image"
        path.write_bytes(img)
        path.chmod(0o400)
        verify_indexed_files(exe, path, "cramfs", files, "docs/alpha")
    empty = make({}, 4096, "little")
    compare(*run(exe, empty), {})
    small = {"one": b"k", "two": b"text"}
    report, bodies = run(exe, make(small, 4096, "little"))
    one = compare(report, bodies, small)["one"]
    assert any("ambiguous" in item["reason"] for item in one["evidence"])
    where = paths["alias"]["file"]["runs"][2]["unit"]["inputs"][0]["physical"]
    broken = bytearray(img)
    broken[where+2] ^= 0x55
    r, data = run(exe, bytes(broken), "--allow-partial")
    assert not data and "CRC mismatch" in r["filesystems"][0]["issues"][0]["reason"]
    for raw, options in [(img, ["--gap", f"{where+2}:1"]), (seal(broken, ">", 512), [])]:
        r, data = run(exe, raw, "--allow-partial", *options)
        idx = index(r)
        assert set(idx) == files.keys()
        if options:
            assert r["filesystems"][0]["status"] == "partial"
            assert all(any(e["result"] == "unavailable" and "CRC32" in e["check"] for e in o["evidence"])
                       for o in idx.values())
        for name, body in files.items():
            loss = 4096 if name in ("alias", "docs/alpha") else 0
            assert idx[name]["readable"] == len(body) - loss, name
        lookup = {idx[k]["id"]: v for k, v in files.items()}
        for rec, body in zip(r["receipts"], data, strict=True):
            offset = rec["logical"]["offset"]
            assert body == lookup[rec["candidate_id"]][offset:offset+len(body)]
        assert sum(map(len, data)) == sum(map(len, files.values())) - 8192
    print("CR01 shared block missing in two objects, failed CRC, bad zlib, boot exception,"
          " directory, empty, page ambiguity and striped view", flush=True)


if __name__ == "__main__":
    matrix(sys.argv[1])
    extended(sys.argv[1])
    follow(sys.argv[1])

"""ROMFS roots, metadata protection, aliases, independent payloads and gaps."""
import hashlib
import os
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from btrfsset import index
from restart import verify_indexed_files
from selectfiles import Job


def put(buf, at, value):
    struct.pack_into(">I", buf, at, value)


def seal(buf, at, n):
    put(buf, at+12, 0)
    put(buf, at+12, -sum(struct.unpack_from(">"+str(n//4)+"I", buf, at)) & 0xffffffff)


def item(buf, at, kind, after, spec, name, body=b""):
    raw = name.encode() if isinstance(name, str) else name
    header = 16 + (len(raw)+16)//16*16
    struct.pack_into(">4I", buf, at, after | kind, spec, len(body), 0)
    buf[at+16:at+header] = raw.ljust(header-16, b"\0")
    seal(buf, at, header)
    buf[at+header:at+header+len(body)] = body


def mini():
    # A forward alias through another alias and a multiword name. Only
    # the physical payload is counted when checking the delivery receipts.
    b = bytearray(2048)
    b[:8] = b"-rom1fs-"
    b[16:20] = b"test"
    put(b, 8, 1984)
    item(b, 32, 9, 64, 32, ".")
    item(b, 64, 0, 96, 32, "..")
    item(b, 96, 0, 128, 128, "alias")
    item(b, 128, 0, 160, 160, "other")
    body = hashlib.shake_256(b"arbitrary").digest(1024)
    item(b, 160, 2, 1248, 0, "long-header-label", body)
    item(b, 1248, 2, 1280, 0, "empty")
    item(b, 1280, 9, 0, 1312, "tree")
    item(b, 1312, 0, 1344, 1280, ".")
    item(b, 1344, 0, 1376, 32, "..")
    item(b, 1376, 3, 1424, 0, "symlink", b"../other")
    files = {"alias": body, "other": body, "long-header-label": body, "empty": b""}
    for i in range(11):
        at = 1424+i*48
        data = bytes([i])*13
        item(b, at, 2, 0 if i == 10 else at+48, 0, f"file{i:02}", data)
        files[f"tree/file{i:02}"] = data
    seal(b, 0, 512)
    return bytes(b), files


def trial(exe, raw, *opts):
    with TemporaryDirectory() as tmp:
        job = Job(exe, Path(tmp).resolve(), "romfs", bytes(raw))
        r, bodies = job.run(*opts)
        assert (job.root/"source").read_bytes() == raw
        return r, bodies


def compare(r, bodies, files):
    assert r["summary"]["status"] == "completed", r["filesystems"]
    paths = index(r)
    assert paths.keys() == files.keys(), (paths.keys(), files.keys())
    delivered = {x["candidate_id"]: b for x, b in zip(r["receipts"], bodies, strict=True)}
    assert len(delivered) == len(bodies) == len({c["id"] for c in paths.values()})
    for name, original in files.items():
        c = paths[name]
        assert c["grade"] == "mapped" and c["file"]["status"] == "live"
        assert delivered[c["id"]] == original, name
        assert any(l["proven"] and l["path"] == name for l in c["file"]["links"])
        assert any(x["check"] == "ROMFS metadata" for x in c["evidence"])
    return paths


def broken(exe, raw):
    def withheld(b, *flags):
        r, data = trial(exe, b, "--include-live", "--allow-partial", *flags)
        assert not data and not r.get("candidates"), r["filesystems"]
        assert r["filesystems"][0]["status"] in ("partial", "not_matched")

    def change(pos, field, value):
        b = bytearray(raw)
        put(b, pos+field, value)
        seal(b, pos, 48 if pos == 160 else 32)
        seal(b, 0, 512)
        return b

    # Recompute both checksums to make each structural test independent.
    cases = [
        change(32, 4, 64), change(64, 4, 1280), change(96, 0, 96),
        change(128, 4, 96), change(96, 4, 1280), change(96, 4, 161),
        change(96, 4, 640), change(96, 4, 0xfffffff0), change(160, 4, 48),
        change(160, 8, 0xfffffffe), change(160, 8, 1060),
        change(1280, 4, 96), change(1312, 4, 32), change(1344, 4, 1280),
        change(1248, 0, 0xfffffff2), change(1376, 0, 1379),
        change(1424, 4, 96), change(1424, 8, 0xffffffff), change(1424, 0, 1473),
        change(1424, 8, 17),
    ]
    for at in (0, 15, 473, 1248, 1264, 1424, 1440):
        data = bytearray(raw)
        data[at] ^= 0x40
        cases.append(data)
    for bad in (b"file00", b"../bad", b"", b"bad/next"):
        data = bytearray(raw)
        item(data, 1472, 2, 1520, 0, bad, b"a")
        cases.append(data)
    # A valid-looking record in file data is not a hard-link target.
    data = change(96, 4, 640)
    item(data, 640, 2, 0, 0, "invented", b"no")
    cases.append(data)
    data = bytearray(raw)
    data[1440:1568] = b"x"*128
    cases.append(data)
    cases.extend((raw[:1983], raw[:96], raw[:9]))
    for i, b in enumerate(cases):
        try:
            withheld(b)
        except AssertionError as e:
            raise AssertionError(("mutation", i)) from e
    for at in (0, 31, 511, 1250, 1440):
        withheld(raw, "--gap", f"{at}:1")
    print("RO01", len(cases), "broken images and five metadata gaps withheld", flush=True)


def basic(exe):
    raw, files = mini()
    r, data = trial(exe, raw, "--include-live")
    names = compare(r, data, files)
    assert len(data) == 13 and names["alias"] is names["other"] is names["long-header-label"]
    assert names["alias"]["file"]["runs"][0]["physical"] == 208
    assert not trial(exe, raw)[1]
    r, b = trial(exe, raw, "--include-live", "--directory", "tree")
    selected = {c["candidate_id"]: v for c, v in zip(r["receipts"], b, strict=True)}
    tree = {k: v for k, v in files.items() if k.startswith("tree/")}
    assert len(b) == len(tree) and all(selected.get(index(r)[k]["id"]) == v for k, v in tree.items())
    wrapped = b"!"*103+raw+b"?"*256
    r, b = trial(exe, wrapped, "--find-volumes", "--window", "107")
    assert not b and [v["span"] for v in r["volumes"]] == [dict(offset=103, length=1984)]
    compare(*trial(exe, wrapped, "--read", "103:1984", "--include-live"), files)
    assert not trial(exe, wrapped, "--find-volumes", "--gap", "109:1")[0].get("volumes")
    assert r["volumes"][0]["probe"]["block_size"] == 16
    edge = (4 << 20) - 3
    r, b = trial(exe, b"-rom1fs-"+bytes(edge-8)+raw, "--find-volumes")
    assert not b and [v["span"] for v in r["volumes"]] == [dict(offset=edge, length=1984)]
    # A single data gap is not a broken directory. Keep both readable parts.
    r, b = trial(exe, raw, "--include-live", "--gap", "555:73", "--allow-partial")
    x = index(r)["alias"]
    assert x["grade"] == "partial" and x["readable"] == 951
    pieces = [(s["logical"]["offset"], part) for s, part in zip(r["receipts"], b, strict=True)
              if s["candidate_id"] == x["id"]]
    assert sorted(pieces) == [(0, files["alias"][:347]), (420, files["alias"][420:])]
    assert len(b) == 14
    # Unchecked contents beyond the prefix remain mapped, not verified
    # against an original. A known-file digest must reject changed data.
    changed = bytearray(raw)
    changed[590] ^= 1
    r, b = trial(exe, changed, "--include-live", "--object", "160",
                 "--match-sha256", hashlib.sha256(files["alias"]).hexdigest())
    assert not b
    print("RO01 13 objects 15 names, forward links, origin 103, 73-byte gap and digest", flush=True)
    broken(exe, raw)


def generate(alignment):
    assert os.getuid() != 0 and os.environ.get("DRE_PRIVATE_MOUNT") == "1"
    recipe = Path(__file__).with_name("create-romfs.sh").read_text()
    deb = os.getenv("DRE_ROMFS_DEB")
    cmd = ["sudo", "-n", "unshare", "--mount", "--propagation", "private",
           "/bin/bash", "-c", recipe, "--", str(alignment), "package" if deb else "system"]
    done = subprocess.run(cmd, capture_output=True, input=Path(deb).read_bytes() if deb else b"", timeout=90)
    assert done.returncode == 0 and len(done.stdout) % 1024 == 0, done.stderr[-800:]
    return done.stdout


def native(exe):
    files = {"tree/deep/payload": hashlib.shake_256(b"ROMFS").digest(98417),
             "tree/empty": b"", "tree/资料": b"abc"*15, "tree/"+"a"*95: b"align",
             "tree/program": b"not an executable"}
    for i in range(67):
        files[f"rows/file{i:02}"] = hashlib.shake_256(bytes([i])).digest(13*i+1)
    for a in (16, 64, 256, 1024, 4096):
        raw = generate(a)
        r, data = trial(exe, raw, "--include-live")
        found = compare(r, data, dict(files, alias=files["tree/deep/payload"]))
        assert found["alias"] is found["tree/deep/payload"] and len(data) == 72
        for c in found.values():
            for run in c["file"].get("runs") or ():
                assert run["physical"] % a == 0
        assert r["filesystems"][0]["batches"] == 2
        print("RO01 kernel", a, len(data), "objects", len(found), "names", sum(map(len, data)), "bytes", flush=True)
    if os.getenv("DRE_RESTART_TEST"):
        with TemporaryDirectory() as tmp:
            p = Path(tmp)/"volume"
            p.write_bytes(raw)
            p.chmod(0o400)
            verify_indexed_files(exe, p, "romfs", files, "tree/deep/payload")
            assert p.read_bytes() == raw


if __name__ == "__main__":
    if os.getenv("DRE_REMOTE_LAB") != "1" or os.getuid() == 0:
        raise SystemExit("Remote non-root test machine only")
    basic(sys.argv[1])
    if os.getenv("DRE_ROMFS") == "1" and os.getenv("DRE_PRIVATE_MOUNT") == "1":
        native(sys.argv[1])

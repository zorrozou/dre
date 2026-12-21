"""Use upstream tools as independent writer and reader on isolated files."""
import hashlib
import os
from pathlib import Path
import struct
import sys
import tempfile

from btrfsset import index
from ext4 import tool
from selectfiles import Job


def u64(data, offset):
    return struct.unpack_from("<Q", data, offset)[0]


def make(files, *opts, codec="gzip", alias=True, block=4096):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        src, image, out = root/"tree", root/"image", root/"unpacked"
        src.mkdir()
        for key, body in files.items():
            path = src/key
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(body)
        if alias:
            (src/"also").hardlink_to(src/"docs"/"body")
            (src/"ignore").symlink_to("docs/body")
            (src/"empty-dir").mkdir()
        tool("mksquashfs", src, image, "-noappend", "-comp", codec, "-processors", 2,
             "-no-progress", "-no-xattrs", "-b", block, *opts)
        tool("unsquashfs", "-processors", 2, "-no-progress", "-d", out, image)
        for key, body in files.items():
            assert (out/key).read_bytes() == body
        if alias:
            assert (out/"also").samefile(out/"docs"/"body") and (out/"ignore").is_symlink()
        return image.read_bytes()


def recover(exe, image, *opts, live=True):
    with tempfile.TemporaryDirectory() as tmp:
        job = Job(exe, Path(tmp).resolve(), "squashfs", image)
        args = ["--include-live"] if live else []
        return job.run(*args, *opts)


def verify(exe, image, files, alias=True):
    report, bodies = recover(exe, image)
    fs = report["filesystems"][0]
    assert fs["status"] == "completed", (fs, len(bodies))
    paths = index(report)
    assert set(paths) == set(files) | ({"also"} if alias else set())
    receipts = report["receipts"]
    assert len(receipts) == len(files) == len(bodies)
    by_id = {r["candidate_id"]: b for r, b in zip(receipts, bodies) if r["verified"]}
    assert len(by_id) == len(files)
    if alias:
        assert paths["also"] is paths["docs/body"]
    for key, original in files.items():
        obj = paths[key]
        assert obj["grade"] == "mapped", (key, obj["grade"])
        assert all(l["proven"] for l in obj["file"]["links"])
        assert by_id[obj["id"]] == original, key
    return paths


def tamper(data, at):
    return data[:at] + bytes([data[at] ^ 1]) + data[at+1:]


def basic(exe):
    files = {"docs/body": b"a"*4096 + hashlib.shake_256(b"entropy").digest(4096)
             + bytes(4096) + b"end!"*79, "docs/小样": b"xyz"*191,
             "other": b"newer"*56, "empty": b"", "docs/deep/end": b"a"*4096}
    first = make(files, "-always-use-fragments")
    paths = verify(exe, first, files)
    runs = paths["also"]["file"]["runs"]
    assert [r["state"] for r in runs] == ["decoded", "data", "known_zero", "decoded"]
    shared = paths["docs/小样"]["file"]["runs"][0]["unit"]["inputs"][0]
    assert shared == paths["other"]["file"]["runs"][0]["unit"]["inputs"][0]
    assert any(paths[k]["file"]["runs"][0]["unit"].get("skip", 0)
               for k in ["docs/小样", "other"])
    tail = runs[-1]["unit"]["inputs"][0]
    assert not recover(exe, first, live=False)[1]
    r, b = recover(exe, first, "--directory", "docs")
    assert sorted(b) == sorted(x for k, x in files.items() if k.startswith("docs/"))
    for options in (("-noI", "-noF", "-noD", "-no-exports"), ("-no-fragments",),
                    ("-Xcompression-level", 1)):
        verify(exe, make(files, *options), files)
    verify(exe, make(files, block=1 << 20), files)
    print("SQ01 five packings", len(files), "objects,", len(paths), "paths,",
          sum(map(len, files.values())), "bytes per image, names, aliases, sparse, stored and zlib")
    def check_parts(report, bodies, broken):
        found = index(report)
        assert set(found) == set(paths)
        receipts = report["receipts"]
        assert len(receipts) == len(bodies)
        for name, original in files.items():
            obj = found[name]
            expected = len(original)
            if name in ("docs/小样", "other") and shared["physical"] in broken:
                expected = 0
            if name == "docs/body" and tail["physical"] in broken:
                expected = 12288
            assert obj["readable"] == expected, (name, obj["readable"], expected)
            pieces = [(rec["logical"]["offset"], b) for rec, b in zip(receipts, bodies)
                      if rec["candidate_id"] == obj["id"] and rec["verified"]]
            at = 0
            for offset, b in sorted(pieces):
                assert at == offset and b == original[at:at+len(b)]
                at += len(b)
            assert at == expected
    for physical in {shared["physical"], tail["physical"]}:
        for image, gap in ((tamper(first, physical+3), []),
                           (first, ["--gap", f"{physical+1}:1"])):
            r, b = recover(exe, image, "--allow-partial", *gap)
            check_parts(r, b, {physical})
    frag_page = u64(first, u64(first, 80))
    pos = u64(first, 64) + (u64(first, 32) >> 16)
    r, b = recover(exe, first, "--gap", f"{frag_page+2}:1", "--allow-partial")
    check_parts(r, b, {shared["physical"], tail["physical"]})
    for at in [pos+2, u64(first, 72)+2, u64(first, 80), u64(first, 88)]:
        r, b = recover(exe, first, "--gap", f"{at}:1")
        assert not b and r["filesystems"][0]["status"] == "partial"
    r, b = recover(exe, make(files, codec="xz"))
    assert not b and r["filesystems"][0]["status"] == "unsupported"
    print("SQ01 independent fragment metadata and payload faults, incomplete indices, damaged root and XZ passed")


def large(exe):
    # More than 512 separate fragment blocks and more than 2048 block
    # lengths in one inode require crossing page boundaries in three tables.
    files = {f"nested/name-{n:04d}-abcdefghijklmnopqrstuvwxyz":
             n.to_bytes(4, "big") + bytes([1+n % 239])*2500 for n in range(521)}
    files["large"] = b"S" + bytes(2061*4096-1) + b"last"
    data = make(files, "-always-use-fragments", alias=False)
    fragments = struct.unpack_from("<I", data, 16)[0]
    assert fragments > 512
    r, _ = recover(exe, data, "--list-only")
    fs = r["filesystems"][0]
    found = index(r)
    assert len(found) == len(files) and fs["status"] == "completed", (len(found), fs)
    assert all(found[k]["file"]["size"] == len(b) for k, b in files.items())
    assert len(found["large"]["file"]["runs"]) == 2062
    selected = ["large", min(files.keys()-{"large"}), max(files)]
    args = sum((["--object", found[k]["file"]["key"]["object"]] for k in selected), [])
    r, bodies = recover(exe, data, *args)
    assert sorted(bodies) == sorted(files[k] for k in selected)
    assert r["summary"]["written"] == sum(len(files[k]) for k in selected)
    print("SQ01 multi-page listing", len(files), "objects,", fragments,
          "fragment blocks, 2062 runs and selected", r["summary"]["written"], "bytes verified")


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.geteuid() == 0:
        raise SystemExit("Run unprivileged on the designated lab with assertions enabled")
    binary = Path(sys.argv[1]).resolve()
    basic(binary)
    large(binary)

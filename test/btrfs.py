"""Offline Btrfs fixtures. All member paths are created in this run."""
from pathlib import Path
import hashlib
import os
import subprocess
import sys
import tempfile
import zlib

from acceptance import run_job, cli
from ext4 import tool


def blank(path, size=192 << 20):
    with path.open("xb") as output:
        output.truncate(size)


def source_tree(root):
    src = root / "source"
    expected = {}
    for directory, key in (("docs", b"one"), ("older/docs", b"two")):
        parent = src / directory
        parent.mkdir(parents=True)
        for name, body in {
            "report": hashlib.shake_256(key).digest(87301),
            "short": key * 73, "empty": b"", "long": key * (129 * 1024)
        }.items():
            (parent / name).write_bytes(body)
            expected[directory + "/" + name] = body
        os.link(parent / "report", parent / "other")
    return src, expected


def format_single(root, src, *options):
    image = root / "volume.img"
    blank(image)
    tool("mkfs.btrfs", "-q", "-f", "-n", 16384, "-s", 4096, "-m", "dup",
         "-d", "single", "-r", src, "--subvol", "ro:older", *options, image)
    tool("btrfs", "check", "--readonly", "--check-data-csum", image)
    image.chmod(0o400)
    return image


def layout(root):
    east, west = root / "east", root / "west"
    blank(east)
    blank(west)
    tool("mkfs.btrfs", "-q", "-f", "-m", "raid1", "-d", "raid1", east, west)
    for member in east, west:
        member.chmod(0o400)
    subprocess.run(["go", "test", "-race", "-count=1", "-v", "./internal/fs/btrfs"],
                   env=dict(os.environ, DRE_BTRFS_FIXTURE=str(root), DRE_BTRFS_MIXED=""),
                   timeout=120, check=True)
    print("Btrfs layout passed single+DUP, subvolumes, RAID1, unavailable and conflicting copies")


def job(exe, data, *args):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        s, candidates, receipts = run_job(exe, root, data, ["--driver", "btrfs", *args])
        r = cli(exe, "query", "--work", root / "work", "--job", s["job_id"])
        assert all(x["driver"] == "btrfs" for x in candidates)
        bodies = [(root / "out" / ("job-" + s["job_id"]) / rec["file"]).read_bytes()
                  for rec in receipts]
        return r, bodies


def verify(r, bodies, expected, prefix="", *, count=None):
    assert len(r["candidates"] or []) == (count if count is not None else len(expected)), (
        r["summary"], r["filesystems"])
    idx = {c["id"]: c for c in r["candidates"] or []}
    actual = {}
    for rec, body in zip(r["receipts"] or [], bodies, strict=True):
        x = idx[rec["candidate_id"]]
        obj = x["file"]
        assert obj["status"] == "live" and x["grade"] == "mapped"
        links = obj.get("links", [])
        paths = {k["path"] for k in links if k["proven"] and k["visibility"] == "visible"}
        assert all(link["proven"] for link in links)
        path, = paths & expected.keys()
        assert path not in actual
        assert path.startswith(prefix)
        actual[path] = body
        if path.endswith("/report"):
            assert paths == {path, path[:-6] + "other"}
    assert actual.keys() == {k for k in expected if k.startswith(prefix)}, list(actual)[:20]
    assert all(expected[k] == v for k, v in actual.items()), "wrong version or contents"
    return idx


def files(exe, image, expected, *, deep, label="CRC32C"):
    data = image.read_bytes()
    located, output = job(exe, b"!"*137+data+b"?"*333, "--find-volumes")
    item, = located["volumes"]
    assert not output and not located.get("candidates")
    assert item["span"] == dict(offset=137, length=len(data))
    report, bodies = job(exe, data, "--include-live")
    idx = verify(report, bodies, expected)
    assert item["probe"]["volume_id"] == report["filesystems"][0]["probe"]["volume_id"]
    print("BT08 single", label, "length", len(data), flush=True)
    assert report["summary"]["status"] == "completed"
    candidates = [x for x in idx.values() if x["readable"] == 87301]
    assert len(candidates) == 2
    first, second = sorted(candidates, key=lambda x: int(x["file"]["key"]["tree"]))
    a, b = first["file"]["key"], second["file"]["key"]
    assert a["tree"] == "5" and b["tree"] == "256"
    assert a["snapshot"] != b["snapshot"] and first["id"] != second["id"]
    assert len({key["object"] for key in (a, b)}) == 1
    if not deep:
        print("Btrfs", label, "passed", len(bodies), sum(map(len, bodies)))
        return
    verify(*job(exe, data, "--include-live", "--directory", "docs"), expected, "docs/")
    none, out = job(exe, data)
    assert not out and not none.get("candidates")
    shifted = b"!" * 137 + data + b"?" * 333
    r, bodies = job(exe, shifted, "--include-live", "--read", f"137:{len(data)}")
    again = verify(r, bodies, expected)
    assert again.keys() == idx.keys()
    where = data.index(expected["docs/report"])
    assert first["content"][0]["physical"] == where
    assert again[first["id"]]["content"][0]["physical"] == where + 137
    assert data.count(expected["docs/report"]) == 1
    damage = where + 4096 + 11
    broken = data[:damage] + bytes([data[damage] ^ 255]) + data[damage+1:]
    intact = [v for k, v in expected.items() if k != "docs/report"]
    r, bodies = job(exe, broken, "--include-live")
    assert sorted(bodies) == sorted(intact)
    assert len(r["candidates"]) == 8
    part, = [x for x in r["candidates"] if x["grade"] == "partial"]
    assert part["readable"] == 87301-4096 and part["disposition"] == "withheld"
    assert [(z["offset"], z["length"], z["state"]) for z in part["content"]] == [
        (0, 4096, "data"), (4096, 4096, "missing"), (8192, 87301-8192, "data")]
    r, bodies = job(exe, broken, "--include-live", "--allow-partial")
    assert sorted(bodies) == sorted(intact + [
        expected["docs/report"][:4096], expected["docs/report"][8192:]])
    print("Btrfs", label, "passed 8 files 10 paths 967616 bytes, rebasing, 4096-byte isolated loss")


def compressed(exe, root, codec="zlib", sector=4096, level=None):
    base = root / (codec+str(sector))
    src = base / "src"
    src.mkdir(parents=True)
    expected = {"inline": b"hi"*450, "tiny": b"hi", "small": b"h"*13000,
                "two": (b"records"*18000 + hashlib.shake_256(b"q").digest(5072))*3 + b"last"*2000,
                "random": hashlib.shake_256(b"q").digest(90000)}
    for name, body in expected.items():
        (src / name).write_bytes(body)
    image = base / "compressed.img"
    blank(image)
    options = ["--csum", "xxhash"] if sector > 4096 else []
    algorithm = codec if level is None else f"{codec}:{level}"
    tool("mkfs.btrfs", "-q", "-f", "-s", sector, "-n", max(sector,16384), "-m", "dup", "-d", "single",
         *options, "--compress", algorithm, "-r", src, image)
    tool("btrfs", "check", "--readonly", "--check-data-csum", image)
    image.chmod(0o400)
    data = image.read_bytes()
    report, bodies = job(exe, data, "--include-live")
    idx = verify(report, bodies, expected)
    if codec == "zstd":
        from zstd import Reference
        lib=Reference()
        if before:=os.getenv("DRE_BEFORE_ZSTD"):
            from btrfslzo import baseline
            baseline(*job(Path(before).resolve(),data,"--include-live"),expected,sector,codec)
    obj = {x["file"]["links"][0]["path"]: x for x in idx.values()}
    checked = 0
    for name in ("inline", "small", "two"):
        for piece in obj[name]["content"]:
            if piece["state"] == "data":
                assert sector > 4096 and name == "two" and piece["offset"] == 3*131072
                continue
            dec = piece["decoding"]
            checked += 1
            assert dec["codec"] == codec and piece["state"] == "decoded"
            # Recheck both complete input and output independently.
            packed = b"".join(data[s["physical"]:s["physical"]+s["length"]] for s in dec["inputs"])
            if codec == "zstd":
                frame=packed[:len(packed)-dec.get("padding",0)]
                assert not any(packed[len(frame):])
                plain=lib.decode(frame,dec["decoded_size"])
                assert plain is not None
            else:
                plain = zlib.decompress(packed)
            assert len(plain) == dec["actual_size"] <= dec["decoded_size"]
            assert hashlib.sha256(packed).hexdigest() == dec["input_sha256"]
            assert hashlib.sha256(plain).hexdigest() == dec["output_sha256"]
            pos = piece["offset"]
            assert plain[:piece["length"]] == expected[name][pos:pos+piece["length"]]
    pieces = obj["two"]["content"]
    assert [p["length"] for p in pieces] == [131072]*3 + [8000]
    if sector == 4096:
        assert pieces[-1]["decoding"]["decoded_size"] == 8192
    else:
        assert pieces[-1]["state"] == "data"
    assert checked == (6 if sector == 4096 else 5)
    assert obj["small"]["content"][0]["decoding"]["decoded_size"] == max(16384,sector)
    assert all(obj[k]["content"][0]["state"] == "data" for k in ("tiny", "random"))
    other = [v for k, v in expected.items() if k != "two"]
    where = pieces[1]["decoding"]["inputs"][0]["physical"]+17
    corrupt = data[:where] + bytes([data[where] ^ 1]) + data[where+1:]
    r, b = job(exe, corrupt, "--include-live")
    assert sorted(b) == sorted(other)
    part, = [x for x in r["candidates"] if x["grade"] == "partial"]
    assert part["readable"] == len(expected["two"])-131072
    assert [(p["offset"], p["length"]) for p in part["content"]
            if p["state"] == "missing"] == [(131072, 131072)]
    r, b = job(exe, data, "--gap", f"{where}:1", "--include-live", "--allow-partial")
    part, = [x for x in r["candidates"] if x["grade"] == "partial"]
    fragments = [(k["logical"]["offset"], v) for k, v in zip(r["receipts"], b, strict=True)
                 if k["candidate_id"] == part["id"]]
    assert min(i for i, _ in fragments if i) == 262144
    assert sum(len(v) for _, v in fragments) == len(expected["two"])-131072
    for i, body in fragments:
        assert body == expected["two"][i:i+len(body)]
    expansion = sum(p["decoding"]["decoded_size"] for p in pieces if "decoding" in p)
    r, b = job(exe, data, "--include-live", "--max-expanded", str(expansion-1) if codec == "zstd" else "401216")
    assert sorted(b) == sorted(other)
    item, = [x for x in r["candidates"] if x["disposition"] == "withheld"]
    assert any(f["check"] == "expanded-size" for f in item["evidence"])
    if codec == "zstd" and sector == 4096:
        from restart import verify_indexed_files
        verify_indexed_files(exe,image,"btrfs",expected,"two")
    print("Btrfs",algorithm,sector,checked,"streams, passed 5 files", sum(map(len, bodies)),
          "bytes, corrupt unit [131072,262144), partial and expansion budget", flush=True)


def upgrade(exe, previous, image, expected, previous_version="10"):
    from selectfiles import Job
    from indexed import deny
    data = image.read_bytes()
    for bias in (0, 137):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            raw = b"!"*bias + data + (b"?"*333 if bias else b"")
            j = Job(previous, root, "btrfs", raw)
            flags = ["--include-live"]
            if bias:
                flags += ["--read", f"{bias}:{len(data)}"]
            inventory, _ = j.run(*flags, "--list-only", "--save-index")
            assert inventory["filesystems"][0]["driver"]["version"] == previous_version
            old = inventory["summary"]["index_id"]
            auth = ["--plan", root/"plan", "--approve", inventory["summary"]["job_id"]]
            j.exe = exe
            cli(exe, "resume", *auth, fail=True)
            deny(j, *flags, "--from-index", old)
            assert not list(j.out.iterdir())
            current, _ = j.run(*flags, "--list-only", "--save-index")
            assert current["filesystems"][0]["driver"]["version"] == "12"
            fresh = current["summary"]["index_id"]
            assert old != fresh
            # The old program must not accept a plan or an index from the future.
            j.exe = previous
            cli(previous, "resume", "--plan", root/"plan", "--approve",
                current["summary"]["job_id"], fail=True)
            deny(j, *flags, "--from-index", fresh)
            assert not list(j.out.iterdir())
            # Both valid pairs still work and recover the independent originals.
            results = []
            for binary, key in ((previous, old), (exe, fresh)):
                j.exe = binary
                report, bodies = j.run(*flags, "--from-index", key)
                assert report["summary"]["reused_index"] == key
                verify(report, bodies, expected)
                results.append(report["summary"]["job_id"])
            assert results[0] != results[1]
            assert (root/"source").read_bytes() == raw
            print("BT08 upgrade offset", bias, "plans and indexes rejected both ways,",
                  len(bodies), "files", sum(map(len, bodies)), "bytes on each version", flush=True)


def mixed_blocks(exe):
    # Original files, aliases, subvolume and inline items come from the
    # writer. No filesystem structures are modified in this experiment.
    for profile in ("single", "dup"):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            src, expected = source_tree(root)
            image = root / "volume.img"
            blank(image)
            tool("mkfs.btrfs", "-q", "-f", "-M", "-n", 4096, "-s", 4096,
                 "-m", profile, "-d", profile, "-r", src, "--subvol", "ro:older", image)
            tool("btrfs", "check", "--readonly", "--check-data-csum", image)
            image.chmod(0o400)
            data = image.read_bytes()
            r, bodies = job(exe, data, "--include-live")
            verify(r, bodies, expected)
            assert not r["filesystems"][0].get("issues")
            subprocess.run(["go", "test", "-race", "-count=1", "-v",
                            "-run", "^TestTreeInventory$", "./internal/fs/btrfs"],
                           env=dict(os.environ, DRE_BTRFS_FIXTURE=str(root), DRE_BTRFS_MIXED=profile),
                           check=True, timeout=120)
            if previous := os.getenv("DRE_BEFORE_BTRFS_RESERVATIONS"):
                upgrade(exe, previous, image, expected, "11")
            assert image.read_bytes() == data
            print("BT09 mixed", profile, len(bodies), sum(map(len, bodies)), "bytes", flush=True)


def main(exe):
    if os.environ.get("DRE_REMOTE_LAB") != "1" or os.getuid() == 0:
        raise SystemExit("Requires non-root isolated remote lab")
    mixed_blocks(exe)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        src, expected = source_tree(root)
        image = format_single(root, src)
        if previous := os.getenv("DRE_BEFORE_BTRFS_LOCATOR"):
            upgrade(exe, previous, image, expected)
        compressed(exe, root)
        compressed(exe, root, "zstd")
        for sector, level in [(8192,1), (16384,5), (32768,8), (65536,15)]:
            compressed(exe, root, "zstd", sector, level)
        layout(root)
        files(exe, image, expected, deep=True)
        sub = root / "sha256"
        sub.mkdir()
        files(exe, format_single(sub, src, "--csum", "sha256"), expected, deep=False, label="SHA-256")
        sub = root / "xxhash"
        sub.mkdir()
        image = format_single(sub, src, "--csum", "xxhash")
        for at in (65536, 64 << 20):
            with image.open("rb") as handle:
                handle.seek(at + 196)
                assert int.from_bytes(handle.read(2), "little") == 1
        files(exe, image, expected, deep=True, label="XXH64")


if __name__ == "__main__":
    main(sys.argv[1])

"""Offline Btrfs fixtures. All member paths are created in this run."""
from pathlib import Path
import hashlib
import os
import subprocess
import sys
import tempfile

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
                   env=dict(os.environ, DRE_BTRFS_FIXTURE=str(root)),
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


def files(exe, image, expected, *, deep):
    data = image.read_bytes()
    report, bodies = job(exe, data, "--include-live")
    idx = verify(report, bodies, expected)
    assert report["summary"]["status"] == "completed"
    candidates = [x for x in idx.values() if x["readable"] == 87301]
    assert len(candidates) == 2
    first, second = sorted(candidates, key=lambda x: int(x["file"]["key"]["tree"]))
    a, b = first["file"]["key"], second["file"]["key"]
    assert a["tree"] == "5" and b["tree"] == "256"
    assert a["snapshot"] != b["snapshot"] and first["id"] != second["id"]
    assert len({key["object"] for key in (a, b)}) == 1
    if not deep:
        print("Btrfs SHA-256 passed", len(bodies), sum(map(len, bodies)))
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
    print("Btrfs CRC32C passed 8 files 10 paths 967616 bytes, rebasing, 4096-byte isolated loss")


def main(exe):
    if os.environ.get("DRE_REMOTE_LAB") != "1" or os.getuid() == 0:
        raise SystemExit("Requires non-root isolated remote lab")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        src, expected = source_tree(root)
        image = format_single(root, src)
        layout(root)
        files(exe, image, expected, deep=True)
        sub = root / "sha256"
        sub.mkdir()
        files(exe, format_single(sub, src, "--csum", "sha256"), expected, deep=False)


if __name__ == "__main__":
    main(sys.argv[1])

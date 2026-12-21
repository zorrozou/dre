"""Real Btrfs narrow stripes, replicas and two independent RAID10 columns."""
from itertools import combinations
from pathlib import Path
import mmap
import os
import shutil
import subprocess
import sys
import tempfile

from btrfs import verify
from btrfsset import SIZE, index, original, partial
from storage import storage_job


def create(root, profile, n):
    script = Path(__file__).with_name("create-btrfs-set.sh")
    source = root / "images"
    with source.open("xb") as out:
        subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                        "/bin/bash", "-s", "--", profile],
                       input=script.read_bytes(), stdout=out, check=True, timeout=180)
    assert source.stat().st_size == n * SIZE
    paths = [root / f"member-{i}" for i in range(n)]
    with source.open("rb") as src:
        for path in paths:
            with path.open("xb") as out:
                for _ in range(SIZE >> 20):
                    assert out.write(src.read(1 << 20)) == 1 << 20
            path.chmod(0o400)
    source.unlink()
    return paths


def locate(paths, needle):
    matches = {}
    for i, path in enumerate(paths):
        with path.open("rb") as f, mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_READ) as view:
            start = view.find(needle)
            if start >= 0:
                assert start % 4096 == 0 and view.find(needle, start+1) == -1
                matches[i] = start
    return matches


def run(exe, paths, keep, gaps=None, damaged=False):
    members, attachments = [], []
    first = keep[0]
    for i, path in enumerate(paths):
        spec = dict(id=f"disk-{i}")
        if i in keep:
            spec["path"] = str(path)
            if gaps and i in gaps:
                spec["gaps"] = [dict(offset=gaps[i]+1, length=1)]
        else:
            spec["missing_bytes"] = SIZE
        if i != first:
            spec["role"] = "btrfs"
            attachments.append(dict(id=f"port-{i}", role="btrfs", view=spec["id"]))
        members.append(spec)
    manifest = dict(members=members, views=[], target=f"disk-{first}", attachments=attachments)
    opts = ["--driver", "btrfs", "--include-live"]
    if damaged:
        opts.append("--allow-partial")
    with tempfile.TemporaryDirectory() as tmp:
        return storage_job(exe, Path(tmp).resolve(), manifest, opts)


def check_all(r, bodies):
    verify(r, bodies, original())
    idx = index(r)
    assert len(idx) == 20 and idx["home/report"]["id"] != idx["before/report"]["id"]
    return idx


def data_copies(paths):
    # Inspect every aligned sector once. No chunk keys or DRE addresses are
    # consulted. Short final blocks are identified by their original bytes.
    sectors, by_prefix = {}, {}
    for path, contents in original().items():
        if len(contents) < 4096:  # inline metadata, four replicas
            continue
        for at in range(0, len(contents), 4096):
            data = contents[at:at+4096]
            if not any(data):  # sparse hole or unwritten reservation
                continue
            sectors[path, at] = data
            by_prefix.setdefault(data[:4], {})[data] = {}
    for i, path in enumerate(paths):
        with path.open("rb") as f, mmap.mmap(f.fileno(), 0, access=mmap.ACCESS_READ) as view:
            for offset in range(0, SIZE, 4096):
                for data, found in by_prefix.get(view[offset:offset+4], {}).items():
                    if view[offset:offset+len(data)] == data:
                        assert i not in found
                        found[i] = offset
    copies = {key: by_prefix[data[:4]][data] for key, data in sectors.items()}
    assert all(len(devices) == 2 for devices in copies.values())
    return sectors, copies


def four_stripes(exe, paths):
    sectors, copies = data_copies(paths)
    # An extent uses alternating mirrored pairs. A DIFFERENT chunk may
    # legitimately pair the same devices differently (e.g. after a CoW).
    old = original()["before/report"]
    pairs = [frozenset(copies["before/report", at]) for at in range(0, len(old), 4096)]
    left, right = set(pairs)
    assert left.isdisjoint(right)
    assert all(a != b for a, b in zip(pairs, pairs[16:]))
    complete, fragments, intact = 0, [], 0
    for keep in combinations(range(4), 2):
        r, bodies = run(exe, paths, keep, damaged=True)
        idx = partial(r, bodies)
        assert r["filesystems"][0]["status"] == "partial"
        expected = {key: len(data) for key, data in original().items()}
        for (path, at), sources in copies.items():
            piece, = [p for p in idx[path]["content"] if p["offset"] <= at < p["offset"]+p["length"]]
            found = set(keep).intersection(sources)
            if found:
                assert piece["state"] == "data"
                physical = piece.get("physical", 0)+at-piece["offset"]
                assert any(physical == sources[i] and
                           piece["source_id"] == f"disk-{i}"
                           for i in found), (piece, keep, sources)
            else:
                assert piece["state"] == "missing"
                expected[path] -= len(sectors[path, at])
        assert all(idx[k]["readable"] == v for k, v in expected.items())
        if expected["before/report"] == len(old):
            complete += 1
        else:
            fragments.append(expected["before/report"])
        if sum(expected.values()) == sum(map(len, original().values())):
            check_all(r, bodies)
            intact += 1
        print("BT07 RAID10", keep, "snapshot", expected["before/report"], "current",
              expected["home/report"], "total", sum(expected.values()), flush=True)
    assert complete == 4 and len(fragments) == 2 and sum(fragments) == len(old)
    print("BT07 RAID10 survivor pairs", complete, "full snapshot reports, complementary",
          sorted(fragments), "all files intact in", intact, flush=True)


def replicas(exe, paths):
    keep = list(range(len(paths)))
    pos = locate(paths, original()["home/report"][65536:65536+4096])
    assert len(pos) == len(paths)
    # All but one member lose the SAME sector. One surviving checksum suffices.
    for survivor in keep:
        gaps = {i: at for i, at in pos.items() if i != survivor}
        check_all(*run(exe, paths, keep, gaps))
    idx = partial(*run(exe, paths, keep, pos, damaged=True))
    assert idx["home/report"]["readable"] == 292011-4096
    assert idx["before/report"]["readable"] == 292011
    assert [(p["offset"], p["length"]) for p in idx["home/report"]["content"]
            if p["state"] == "missing"] == [(65536, 4096)]
    # On data with no checksum even a 3:1 vote cannot prove which copy is correct.
    where = locate(paths, original()["raw"][:4096])
    assert len(where) == len(paths)
    changed = paths[0].with_name("changed")
    shutil.copyfile(paths[0], changed)
    with changed.open("r+b") as f:
        at = where[0]+9
        f.seek(at)
        value = f.read(1)[0] ^ 255
        f.seek(at)
        f.write(bytes([value]))
    changed.chmod(0o400)
    idx = partial(*run(exe, [changed, *paths[1:]], keep, damaged=True))
    assert idx["raw"]["readable"] == 12288
    evidence = [e for e in idx["raw"]["evidence"] if e["check"] == "Btrfs replica"]
    assert len(evidence) == len(keep) and all("conflicting contents" in e["reason"] for e in evidence)
    print("BT07", len(keep), "member gap rotation, shared loss, unchecksummed conflict passed", flush=True)


def profile(exe, name, n):
    with tempfile.TemporaryDirectory() as tmp:
        paths = create(Path(tmp).resolve(), name, n)
        all_members = list(range(n))
        check_all(*run(exe, paths, all_members))
        if n > 1:
            check_all(*run(exe, paths, all_members[::-1]))
        if name in ("single0", "double10") and (old := os.getenv("DRE_BEFORE_PROFILES")):
            r, bodies = run(old, paths, all_members)
            fs, = r["filesystems"]
            assert not bodies and fs["probe"]["matched"] and not fs["objects"]
            assert any(i["check"] == "Btrfs layout" and "chunk tree" in i["reason"] for i in fs["issues"])
            print("BT07 before", name, fs["driver"], "0 vs 18 originals", flush=True)
        if name == "raid10":
            four_stripes(exe, paths)
        elif n > 1:
            for i in all_members:
                r, bodies = run(exe, paths, [i])
                check_all(r, bodies)
                assert r["filesystems"][0]["status"] == "partial"
            if n >= 3:
                replicas(exe, paths)
        print("BT07", name, "verified", n, "members", flush=True)


if __name__ == "__main__":
    assert os.environ["DRE_PRIVATE_MOUNT"] == "1"
    for name, n in [("single0", 1), ("double10", 2), ("raid1c3", 3), ("raid1c4", 4), ("raid10", 4)]:
        profile(sys.argv[1], name, n)

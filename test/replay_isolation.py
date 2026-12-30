"""A single ext4 ring on four private members, several independent cut points."""
import json
import os
from pathlib import Path
import sys
import tempfile

from acceptance import cli
from active import Origin, METHOD
from replay_point import at, deletions, verify
from restart import Job, compare
from storage import source_hash, striped
from xfsdevices import require_lab

UNIT = 4096
PREFIX = 513


def addresses(report, paths):
    checked, virtual = 0, 0
    seen = set()
    for item in report["candidates"]:
        runs = item["file"]["runs"]
        cursor = 0
        for part in item["content"]:
            assert part["offset"] == cursor
            end = cursor + part["length"]
            while cursor < end:
                run = next(row for row in runs if row["offset"] <= cursor < row["offset"] + row["length"])
                n = min(end-cursor, run["offset"]+run["length"]-cursor)
                if run["state"] == "known_zero":
                    assert not part.get("source_id") and part["state"] == "known_zero"
                    virtual += n
                else:
                    logical = PREFIX + run["physical"] + cursor-run["offset"]
                    row, rem = divmod(logical, 4*UNIT)
                    which, delta = divmod(rem, UNIT)
                    assert part["source_id"] == f"disk-{which}" and delta+n <= UNIT
                    assert part["physical"] + cursor-part["offset"] == 154+2*which+row*UNIT+delta
                    assert part["physical"]+part["length"] <= paths[part["source_id"]].stat().st_size-4
                    checked += n
                    seen.add(which)
                cursor += n
        assert cursor == item["file"]["size"]
    assert len(seen) == 4 and checked+virtual == report["summary"]["written"]
    return checked, virtual


def options(src, n):
    opts = at(n) if n is not None else METHOD
    return (*opts, "--read", f"{PREFIX}:{len(src.image)}")


def denied(job, *args):
    p = job.plan(*args)
    job.call("run", p, fail=True)
    assert not job.output(p).exists()


def switching(job, src, points, paths):
    keys, saved, ids = {}, {}, set()
    for i, point in enumerate(points[1:], 1):
        mode = options(src, point)
        listing = job.plan(*mode, "--list-only", "--save-index")
        job.call("run", listing)
        snapshot = job.preserve(listing)
        index = snapshot[0]
        key = index["summary"]["index_id"]
        assert len(index["candidates"]) == i and not snapshot[2]
        assert key not in keys.values()
        fresh = job.plan(*mode)
        job.call("run", fresh)
        ref = job.report(fresh)
        verify(src, point, i, ref, job.files(fresh, ref))
        reused = job.plan(*mode, "--from-index", key)
        job.call("run", reused)
        r = job.report(reused)
        verify(src, point, i, r, job.files(reused, r))
        compare(r, ref)
        checked, virtual = addresses(r, paths)
        assert r["summary"]["reused_index"] == key
        assert r["summary"]["read_bytes"] < ref["summary"]["read_bytes"]
        assert ids.isdisjoint(c["id"] for c in r["candidates"])
        ids.update(c["id"] for c in r["candidates"])
        keys[point] = key
        saved[point] = [(listing, snapshot), (fresh, job.preserve(fresh)), (reused, job.preserve(reused))]
        print("JB02h point", i, "physical", checked, "zero", virtual)
        print("read", i, index["summary"]["read_bytes"], ref["summary"]["read_bytes"], r["summary"]["read_bytes"])
    # Same source, offset, volume UUID and inode identity. A change in
    # just the requested commit must defeat reuse, in both directions.
    conflicts = 0
    for original, key in keys.items():
        for other in [*points[1:], None]:
            if other == original:
                continue
            denied(job, *options(src, other), "--from-index", key)
            conflicts += 1
        for p, snapshot in saved[original]:
            assert job.preserve(p) == snapshot
    for records in saved.values():
        for p, snapshot in records:
            assert job.preserve(p) == snapshot
    print("JB02h conflicts", conflicts, "jobs", sum(map(len, saved.values())))


def interrupted(exe, worker, root, spec, src, points):
    # A second independently approved branch runs while the first job is
    # stopped. Same work root and members, different replay cutoff only.
    modes = {
        "scan": ("created", "probe", "filesystem-batch", "validated", "reserved", "writing",
                 "intent", "published", "receipt", "index-ready", "done"),
        "list": ("listing-batch", "index-ready", "done"),
        "reuse": ("index-loaded", "published"),
    }
    for mode, stages in modes.items():
        base = None
        for stage in ("direct", *stages):
            j = Job(exe, worker, root/(mode+"-"+stage), spec, ("--driver","ext4"))
            opts = options(src, points[2])
            if mode == "reuse":
                seed = j.plan(*opts, "--list-only", "--save-index")
                j.call("run", seed)
                key = j.report(seed)["summary"]["index_id"]
                args = ("--from-index", key)
            else:
                args = ("--save-index",) if mode == "scan" else ("--list-only", "--save-index")
            p = j.plan(*opts, *args)
            if stage == "direct":
                j.call("run", p)
                base = j.report(p)
                if mode != "list":
                    verify(src, points[2], 2, base, j.files(p, base))
                continue
            j.stop(p, stage)
            saved = j.preserve(p)
            changed = j.root/"wrong.json"
            changed.write_text(json.dumps(dict(p, request=dict(p["request"], replay_at=str(points[3])))))
            cli(exe, "resume", "--plan", changed, "--approve", p["id"], fail=True)
            assert saved == j.preserve(p)
            # Even a completed publication without its receipt must be
            # invisible to a new branch and survive its completion unchanged.
            other = j.plan(*options(src, points[3]))
            assert other["id"] != p["id"]
            j.call("run", other)
            later = j.preserve(other)
            verify(src, points[3], 3, later[0], j.files(other, later[0]))
            assert saved == j.preserve(p)
            for _ in range(2):
                j.call("resume", p)
                r = j.report(p)
                compare(r, base)
                if mode == "list":
                    assert not j.files(p, r) and not j.output(p).exists()
                else:
                    verify(src, points[2], 2, r, j.files(p, r))
                if mode == "reuse":
                    assert r["summary"]["reused_index"] == key
                else:
                    assert r["summary"]["index_id"].startswith(p["id"]+".")
                assert later == j.preserve(other)
        print("JB02h restart", mode, len(stages), "reruns", 2*len(stages))


def main(exe):
    require_lab()
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    src = Origin(4096)
    points = deletions(src)
    with tempfile.TemporaryDirectory() as name:
        root = Path(name)
        spec = striped(root, b"!"*PREFIX + src.image + b"?"*(4*UNIT-PREFIX), UNIT, 4)
        paths = {m["id"]:Path(m["path"]) for m in spec["members"]}

        def identity():
            return [(p.stat().st_ino, p.stat().st_mtime_ns, source_hash(p)) for p in paths.values()]

        original = identity()
        job = Job(exe, worker, root/"shared", spec, ("--driver", "ext4"))
        switching(job, src, points, paths)
        interrupted(exe, worker, root, spec, src, points)
        assert identity() == original


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())

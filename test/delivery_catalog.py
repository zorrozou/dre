"""RU03n. Persistent content lookup, privately generated fixtures only."""
import argparse
import contextlib
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256
import io
import json
import os
from pathlib import Path
import stat
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from inventory import mixed
from preview import Pair
from queryreports import BODY, GZIP, output
from restart import Job, snapshot


def call(exe, work, *options, fail=False):
    raw = output(exe, "catalog", "--work", work, *options, fail=fail)
    if fail:
        return
    row = json.loads(raw)
    assert not row["checked_now"] and str(work.parent).encode() not in raw
    assert b"private-empty-name" not in raw and b"docs/" not in raw
    return row


def build(exe, work, ids, budget=16<<20, fail=False):
    args = ["--build", "--max-write", budget]
    for v in ids:
        args.extend(("--job", v))
    return call(exe, work, *args, fail=fail)


def independent(path, key):
    raw = path.read_bytes()
    assert raw[-8:] == b"DRECAT01"
    size = int.from_bytes(raw[-16:-8], "big")
    tail = raw[-16-size:-16]
    assert sha256(tail).hexdigest() == key
    obj = json.loads(tail)
    for forbidden in (BODY, b"docs/", b"private-empty-name", b"candidate_id", b".bin"):
        assert forbidden not in raw
    spans = []
    decoded = {}
    for table, width, count in (("groups", 80, "contents"), ("locations", 12, "whole")):
        n = obj["info"][count]
        rows = []
        for i, desc in enumerate(obj[table] or []):
            pos = desc["at"]
            end = pos + width*min(n-i*4096, 4096)
            spans.append((pos, end))
            assert digest(raw[pos:end]) == desc["sha256"]
            rows.extend(raw[j:j+width] for j in range(pos, end, width))
        assert len(rows) == n
        decoded[table] = rows
    last = 0
    for begin, end in sorted(spans):
        assert begin == last
        last = end
    assert last + size + 16 == len(raw)
    assert decoded["groups"] == sorted(decoded["groups"])
    return decoded


def basics(exe, prior):
    with TemporaryDirectory() as td:
        root = Path(td)
        j = Pair(exe, root, BODY*7)
        p = j.plan(*GZIP)
        j.run(p)
        keys = [p["id"]]
        if prior:
            build(prior, j.work, keys, fail=True)
        assert "catalog" in cli(exe, "capabilities")["commands"]
        saved = snapshot(j.work)
        for ids in ([], keys*2, ["."], [keys[0]+"@"], [keys[0]+"@"+"0"*64], keys+["f"*64]):
            build(exe, j.work, ids, fail=True)
        for value in (-1, 0, 1, 559, 560):
            build(exe, j.work, keys, budget=value, fail=True)
        assert snapshot(j.work) == saved
        # Simultaneous publications must agree on the ID and preserve one inode.
        with ThreadPoolExecutor(max_workers=3) as pool:
            results = list(pool.map(lambda _: build(exe, j.work, keys), range(3)))
        assert sum(b["reused"] for b in results) == 2
        assert len({b["catalog_id"] for b in results}) == 1
        a = results[0]
        key = a["catalog_id"]
        path = j.work/("catalog-"+key+".dre")
        assert stat.S_IMODE(path.stat().st_mode) == 0o600
        data = independent(path, key)
        assert len(data["groups"]) == 1
        group, = data["groups"]
        assert group[:32].hex() == digest(BODY) and int.from_bytes(group[32:40], "big") == len(BODY)
        assert [int.from_bytes(group[i:i+4], "big") for i in range(40,80,4)] == [7,1,0,0,7,0,0,0,0,0]
        assert data["locations"] == [bytes(4)+i.to_bytes(4,"big")+bytes([3,0,0,0]) for i in range(7)]
        clean = path.read_bytes()
        assert a["written_including_sort"] == len(clean)+7*80
        cap = a["written_including_sort"]
        original = snapshot(j.work)
        build(exe, j.work, keys, budget=cap-1, fail=True)
        assert build(exe, j.work, keys, budget=cap)["reused"]
        for opts in ((), ("--id", "../bad"), ("--id", "0"*64), ("--id", key, "--build"),
                     ("--job", keys[0]), ("--build", "--job", keys[0]), ("--build", "--summary", "--max-write", 10),
                     ("--build", "--max-write", 5, "--job", keys[0], "--offset", 0)):
            call(exe, j.work, *opts, fail=True)
        def read(*opts, fail=False):
            return call(exe, j.work, "--id", key, *opts, fail=fail)
        for opts in (("--copies",), ("--sha256", "A"*64), ("--sha256", ""), ("--id", key), ("--limit", 0),
                     ("--limit", 257), ("--offset", -1), ("--sources", "--sha256", digest(BODY)),
                     ("--summary", "--limit", 1), ("--check", "--summary"), ("--check", "--offset", 0),
                     ("--check", "--copies"), ("--summary", "--sources"), ("--job", keys[0]),
                     ("--max-write", 3), ("--build=false",), ("--output", root)):
            read(*opts, fail=True)
        assert snapshot(j.work) == original
        assert read("--check")["catalog_verified"]
        assert not read("--summary")["catalog_verified"]
        assert read("--offset", 2**31-1)["rows"] == 1
        for opts in ((), ("--copies",)):
            assert read("--sha256", digest(b"absent"), *opts)["rows"] == 0
        assert read("--sha256", digest(BODY), "--copies", "--offset", 5)["copies"][0]["receipt"] == 5

        tail = int.from_bytes(clean[-16:-8], "big")
        manifest = json.loads(clean[-16-tail:-16])
        group_byte = manifest["groups"][0]["at"] + 1
        loc_byte = manifest["locations"][0]["at"] + 1
        for offset in (loc_byte, group_byte, -17, -9, -1):
            changed = bytearray(clean)
            changed[offset] ^= 1
            path.write_bytes(changed)
            read("--check", fail=True)
            if offset == loc_byte:
                assert not read("--summary")["catalog_verified"]
                read("--sha256", digest(BODY), "--copies", fail=True)
            elif offset == group_byte:
                read(fail=True)
                read("--sha256", digest(BODY), "--copies", fail=True)
            else:
                read("--summary", fail=True)
            build(exe, j.work, keys, fail=True)
            assert path.read_bytes() == changed
            path.write_bytes(clean)
        path.rename(root/"other")
        path.symlink_to(root/"other")
        read("--check", fail=True)
        build(exe, j.work, keys, fail=True)
        assert path.is_symlink() and (root/"other").read_bytes() == clean
        path.unlink()
        (root/"other").rename(path)
        assert snapshot(j.work) == original
        print("RU03n published 3 writers 1 catalog 7 receipts 36 denials 5 mutations 1 symlink")

        x = j.plan(*GZIP, "--match-sha256", digest(b"missing"))
        j.run(x)
        empty = build(exe, j.work, [x["id"]])
        assert empty["contents"] == 0 and not empty["reused"]
        none = call(exe, j.work, "--id", empty["catalog_id"], "--check")
        assert not none["rows"] and none["catalog_verified"]
        print("RU03n empty 1 rejected reference 0 groups fully checked")


def all_cases(exe, work, pins, want, actual):
    before = snapshot(work)
    a = build(exe, work, pins)
    key = a["catalog_id"]
    path = work/("catalog-"+key+".dre")
    assert not a["reused"] and a["jobs"] == len(pins)
    for k in ("contents","content_bytes","duplicate_groups","extra_copies","extra_bytes",
              "original_contents","distinct_labels","conflicting_labels","totals"):
        assert a[k] == want[k], (k, a[k], want[k])
    decoded = independent(path, key)
    assert len(decoded["groups"]) == want["contents"]
    assert len(decoded["locations"]) == want["totals"]["whole"]
    state = snapshot(work)
    assert {k:v for k,v in state.items() if k!=path.name} == before
    assert build(exe, work, [k.split("@")[0] for k in pins])["reused"]
    assert snapshot(work) == state
    # The catalog is independently readable, without any checkpoint files.
    copied = work.parent/"copied"
    copied.mkdir()
    (copied/path.name).write_bytes(path.read_bytes())
    def query(*opts):
        return call(exe, copied, "--id", key, *opts)
    def walk(kind, *opts):
        rows = []
        while True:
            b = query(*opts, "--offset", len(rows), "--limit", 2)
            rows.extend(b.get(kind, []))
            if "next" not in b:
                assert len(rows) == b["rows"]
                return rows
            assert b["next"] == len(rows)
    assert walk("sources", "--sources") == want["sources"]
    groups = walk("items")
    assert groups == sorted(want["items"], key=lambda x:(x["sha256"], x["size"]))
    for row in groups:
        sha = row["sha256"]
        assert query("--sha256", sha)["items"] == [row]
        hits = walk("copies", "--sha256", sha, "--copies")
        assert len(hits) == row["copies"]
        assert row["jobs"] == len({hit["source"] for hit in hits})
        assert sum(hit["original_matched"] for hit in hits) == row["original_matches"]
        assert all(sum(hit["grade"] == grade for hit in hits) == row[grade] for grade in ("mapped","verified","structured"))
        for hit in hits:
            assert hit["job_id"]+"@"+hit["snapshot"] == pins[hit["source"]]
            b = actual[hit["source"]][hit["receipt"]]
            assert len(b) == hit["size"] == row["size"] and digest(b) == sha
    status = query("--check")
    assert status["catalog_verified"] and status["read_bytes"] == status["catalog_bytes"] == path.stat().st_size
    assert query("--summary")["read_bytes"] < status["read_bytes"]
    assert snapshot(work) == state


def exits(exe):
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    with TemporaryDirectory() as td:
        root = Path(td)
        image = root/"src"
        image.write_bytes(bytes((4<<20)-2)+BODY*70)
        image.chmod(0o400)
        spec = dict(members=[dict(id="m", path=str(image))], target="m")
        for step in ("batch", "validation-batch", "published", "receipt", "done"):
            j = Job(exe, worker, root/step, spec, GZIP)
            p = j.plan()
            keys = [p["id"]]
            j.stop(p, step, second=step=="validation-batch")
            first = build(exe, j.work, keys, fail=step!="done")
            j.call("resume", p)
            final = build(exe, j.work, keys)
            assert not final["reused"] and final["contents"] == 1 and final["extra_copies"] == 69
            assert build(exe, j.work, keys)["reused"]
            if first:
                assert first["catalog_id"] != final["catalog_id"]
                assert call(exe, j.work, "--id", first["catalog_id"], "--check")["catalog_verified"]
        print("RU03n restart 5 exits 4 unfinished refused 2 separately pinned completions")


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Use the test lab")
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--prior", type=Path)
    parser.add_argument("--images", action="store_true")
    args = parser.parse_args()
    exe = args.exe.resolve()
    basics(exe, args.prior.resolve() if args.prior else None)
    if args.images:
        capture = io.StringIO()
        with contextlib.redirect_stdout(capture):
            mixed(exe, lambda *data: all_cases(exe, *data))
        assert "RU03m offline 17 25 18 6 2 8 1" in capture.getvalue()
        print("RU03n copied 17 jobs 25 receipts 18 whole 6 groups 2 original 8 labels 1 conflict 0 checkpoints")
    if os.getenv("DRE_RESTART_TEST"):
        exits(exe)

"""JB02a. Rebuild region tables independently from synthetic originals."""
from base64 import b64decode, b64encode
from collections import Counter
import gzip
from hashlib import sha256, shake_256
import json
import os
from pathlib import Path
from struct import pack
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from customrules import FRAME, MASK, definition
from discovery_index import stable, verify
from mixed_index import run
from preview import GZIP, LUCENE, Pair, record
from restart import Job, compare, encoded, snapshot
from xfsdevices import require_lab

WIDTH = 4 << 20
TRACK = ("--save-index", "--track-batches")
ARGS = (*GZIP, *LUCENE)


def material():
    data = bytearray(3*WIDTH+417)
    expected = []
    for i, off in enumerate((257, WIDTH-1, WIDTH+6147, 2*WIDTH-2, 2*WIDTH+1001, 3*WIDTH-5)):
        piece = (gzip.compress(shake_256(str(i).encode()).digest(133), mtime=0)
                 if i%3 == 0 else record() if i%3 == 1 else FRAME)
        assert not any(data[off:off+len(piece)])
        data[off:off+len(piece)] = piece
        expected.append(piece)
    assert len(data) == 3*WIDTH+417
    return data, expected


def oracle(data, start=0, end=None, gaps=(), width=WIDTH):
    """Hash each interval with its possible right context, including lost bytes."""
    result = []
    if end is None:
        end = len(data)
    for lo in range(start, end, width):
        hi = min(lo+width+255, end)
        affected = [(max(a, lo), min(b, hi)) for a, b in gaps if b > lo and a < hi]
        body = sha256()
        missing = sha256()
        cur = lo
        for a, b in affected:
            assert cur <= a < b
            body.update(data[cur:a])
            missing.update(pack(">QQ", a, b-a))
            cur = b
        body.update(data[cur:hi])
        message = b"dre/discovery-region/1\x00"+pack(">QQ", lo, hi-lo)+body.digest()+missing.digest()
        result.append(sha256(message).digest())
    return b"".join(result)


def check_table(j, p, want):
    job = p["id"]
    path = j.work/("job-"+job)/"state.json"
    w = json.loads(path.read_bytes())
    if "body" in w:
        assert digest(encoded(w["body"])) == w["digest"]
        state = w["body"]
    else:
        state = w["publication"]["tail"]
    s = state["report"]["summary"]
    stats = cli(j.exe, "query", "--work", j.work, "--job", job, "--stats")
    for row in (stats, s):
        assert row["index_regions"] == len(want)//32 and row["index_region_bytes"] == WIDTH
    assert b64decode(state["region_hashes"], validate=True) == want
    assert len(p["batch_rules"]) == 64 and "+batch-index/1" in p["algorithm"]
    return s["index_id"]


def controls(exe, prior):
    with TemporaryDirectory() as td:
        j = Pair(exe, Path(td), bytes(131072))
        cases = ((*GZIP,), ("--driver", "text", "--save-index"), ("--driver", "ext4", "--save-index"),
                 (*GZIP, "--driver", "ext4", "--save-index"), (*GZIP, "--save-index", "--driver", "text"),
                 (*GZIP, "--save-index", "--partition", 1), (*GZIP, "--save-index", "--max-scan-seconds", 1),
                 (*GZIP, "--save-index", "--scan-from", 1))
        for flags in cases:
            j.plan(*flags, "--track-batches", fail=True)
        regular = j.plan(*GZIP, "--save-index")
        assert "batch_rules" not in regular and "track_batches" not in regular["request"]
        tracked = j.plan(*GZIP, *TRACK)
        assert tracked["id"] != regular["id"]
        assert tracked["batch_rules"] != j.plan(*LUCENE, *TRACK)["batch_rules"]
        if prior:
            flags = ("--source", j.src, "--work", j.work, "--output", j.target, *GZIP, "--save-index")
            assert cli(prior, "plan", *flags) == regular
            cli(prior, "plan", *flags, "--track-batches", fail=True)
        j.run(tracked, grant=regular["id"], fail=True)
        tracked["request"]["track_batches"] = False
        j.run(tracked, fail=True)
        assert not list(j.work.iterdir()) and not list(j.target.iterdir())
        print("JB02a invalid", len(cases), 2, flush=True)


def tables(exe, prior):
    data, expected = material()
    with TemporaryDirectory() as td:
        root = Path(td)
        j = Pair(exe, root, data)
        rule = definition(root, MASK)
        args = (*ARGS, "--rule", rule)
        gaps = [(WIDTH+5600, WIDTH+5673), (2*WIDTH-300, 2*WIDTH-257)]
        gap_flags = tuple(x for a, b in gaps for x in ("--gap", f"{a}:{b-a}"))
        modes = [(), ("--window", 65535), ("--scan-with-hash",), ("--scan-shards", 4),
                 (*gap_flags, "--scan-shards", 3), (*gap_flags, "--scan-with-hash"),
                 ("--read", f"137:{len(data)-193}"), ("--gap", f"{WIDTH-3}:10")]
        bases = []
        rules = set()
        if prior:
            path = root/"prior"
            path.mkdir()
            old = Pair(prior, path, data)
        for i, flags in enumerate(modes):
            inputs = (*args, *flags, "--report-only")
            if prior:
                prev = old.run(old.plan(*inputs, "--save-index"))
            direct = j.run(j.plan(*inputs, "--save-index"))
            p = j.plan(*inputs, *TRACK)
            rules.add(p["batch_rules"])
            full = j.run(p)
            if prior:
                compare(prev, full)
            compare(direct, full)
            for key in ("read_bytes", "scanned", "scan_progress", "preview"):
                assert direct["summary"].get(key) == full["summary"].get(key)
            request = p["request"]
            lo = request["read"].get("offset", 0)
            end = lo+request["read"]["length"]
            lost = [(x["offset"], x["offset"]+x["length"]) for x in request.get("gaps", [])]
            key = check_table(j, p, oracle(data, lo, end, lost))
            assert full["summary"]["index_id"] == key
            assert len(full["candidates"]) == len(expected)-(i == 7), (i, [(c["driver"],c["region"]) for c in full["candidates"]])
            compare(j.run(p, "resume"), full)
            bases.append(direct["summary"]["read_bytes"])
        assert len(rules) == 1 and j.src.read_bytes() == data
        print("JB02a modes", len(modes), *bases, flush=True)


def corrupt(exe):
    data, _ = material()
    with TemporaryDirectory() as td:
        root = Path(td)
        j = Pair(exe, root, data)
        args = (*ARGS, "--rule", definition(root, MASK))
        p = j.plan(*args, "--report-only", *TRACK)
        report = j.run(p)
        index = report["summary"]["index_id"]
        ref = j.run(j.plan(*args))
        q = j.plan(*args, "--from-index", index)
        reused = j.run(q)
        verify(ref, reused, index)
        assert not reused["summary"].get("index_regions")
        path = j.work/("job-"+p["id"])/"state.json"
        original = path.read_bytes()
        out = snapshot(j.target)
        total = 0
        for field in ("hash", "short", "extra", "missing", "rules", "width", "count", "version", "enabled"):
            wrapper = json.loads(original)
            state = wrapper["body"]
            summary = state["report"]["summary"]
            raw = b64decode(state["region_hashes"])
            if field == "hash":
                state["region_hashes"] = b64encode(raw[:3]+bytes([raw[3]^1])+raw[4:]).decode()
            if field == "short":
                state["region_hashes"] = b64encode(raw[:-32]).decode()
            if field == "extra":
                state["region_hashes"] = b64encode(raw+bytes(32)).decode()
            if field == "missing":
                del state["region_hashes"]
            if field == "rules":
                state["plan"]["batch_rules"] = "0"*64
            if field == "width":
                summary["index_region_bytes"] *= 2
            if field == "count":
                summary["index_regions"] += 1
            if field == "version":
                state["plan"]["algorithm"] = state["plan"]["algorithm"].replace("+batch-index/1", "")
            if field == "enabled":
                del state["plan"]["request"]["track_batches"]
            wrapper["digest"] = digest(encoded(state))
            changed = encoded(wrapper)
            assert changed != original
            path.write_bytes(changed)
            cli(exe, "query", *j.ref(p), fail=True)
            cli(exe, "query", *j.ref(p), "--stats", fail=True)
            j.run(q, "resume", fail=True)
            assert path.read_bytes() == changed and snapshot(j.target) == out
            path.write_bytes(original)
            total += 1
        stable(reused, j.run(q, "resume"), len(data))
        assert len(reused["receipts"]) == 4 and reused["summary"]["withheld"] == 2
        assert snapshot(j.target) == out
        print("JB02a records", total, total*3, len(ref["receipts"]), reused["summary"]["reused_discovery_bytes"], flush=True)


def exits(exe):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    raw, expected = material()
    with TemporaryDirectory() as td:
        root = Path(td)
        path = root/"input"
        path.write_bytes(raw)
        path.chmod(0o400)
        spec = dict(members=[dict(id="m", path=str(path))], target="m")
        args = (*ARGS, "--rule", definition(root, MASK))
        args += ("--allow-partial",)
        first = Job(exe, None, root/"ref", spec, args)
        reference, outputs = run(first, first.plan())
        assert Counter(outputs) == Counter(expected)
        want = oracle(raw)
        stages = ("created", "batch", "validated", "published", "receipt", "index-ready", "done")
        for stage in stages:
            j = Job(exe, worker, root/stage, spec, args)
            p = j.plan(*TRACK, "--scan-shards", 4)
            before = j.stop(p, stage)
            if stage != "done":
                assert "index_regions" not in before["summary"] and "index_id" not in before["summary"]
            for _ in range(2):
                j.call("resume", p)
                after = j.report(p)
                compare(after, reference)
                assert j.files(p, after) == outputs
                assert check_table(j, p, want) == after["summary"]["index_id"]
        assert path.read_bytes() == raw
        print("JB02a exits", len(stages), 2*len(stages), len(expected), sum(map(len, expected)), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    controls(exe, prior)
    tables(exe, prior)
    corrupt(exe)
    exits(exe)

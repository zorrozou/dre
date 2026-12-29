"""FC02a. Concurrent logical reads with serial and independent oracles."""
from collections import Counter
from copy import deepcopy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from customrules import MASK, definition
from discovery_index import verify
from fsranges import fingerprint
from mixed_index import run
from parallelscan import GZIP, LUCENE, M, PREVIEW, Pair, WORKERS, image
from restart import Job, compare
from source_rate import (LIMITS, SEARCH, complete_copy, fixture, observed, stack,
                         striped_inputs)
from xfsdevices import require_lab

PARTS = "--scan-shards"


def controls(exe, prior):
    with TemporaryDirectory() as td:
        j = Pair(exe, Path(td), bytes(M))
        serial = j.plan(*GZIP)
        for n in (0, 1):
            assert j.plan(*GZIP, PARTS, n) == serial
        p = j.plan(*GZIP, PARTS, 8)
        assert p["id"] != serial["id"] and p["request"]["scan_shards"] == 8
        assert p["algorithm"].endswith("+scan-shards/1")
        if prior:
            flags = ("--source", j.src, "--work", j.work, "--output", j.target)
            assert cli(prior, "plan", *flags, *GZIP) == serial
            cli(prior, "plan", *flags, *GZIP, PARTS, 2, fail=True)
        j.run(p, grant=serial["id"], fail=True)
        p["request"]["scan_shards"] = 2
        j.run(p, fail=True)
        for n in (-1, 9, 2**63):
            j.plan(*GZIP, PARTS, n, fail=True)
        cases = [("--driver", "ext4"), ("--driver", "text"), ("--driver", "xfs", *GZIP),
                 ("--carve-raw-fragments", *GZIP), (*GZIP, "--scan-with-hash")]
        for args in cases:
            j.plan(*args, PARTS, 4, fail=True)
        assert not list(j.work.iterdir()) and not list(j.target.iterdir())
        print("FC02a invalid", len(cases)+3, 2, flush=True)


def coverage(exe, prior):
    # Each of the first 80 records crosses a 64 KiB boundary. Include a
    # displaced masked signature and 33 adjacent block runs on the fallback.
    data, expected = image()
    with TemporaryDirectory() as td:
        root = Path(td)
        src = root/"src"
        src.write_bytes(data)
        src.chmod(0o400)
        spec = dict(members=[dict(id="m", path=str(src))], target="m")
        rule = definition(root, MASK)
        flags = (*GZIP, *LUCENE, "--rule", rule, "--allow-partial", "--gap", f"{M+15000}:4")
        choices = [(0, 0, M), (2, 0, M), (3, 0, M), (4, 16, M), (7, 0, 333337),
                   (8, 0, 65535), (8, 3, M), (8, 16, M)]
        for text in (False, True):
            args = flags+("--driver", "text") if text else flags
            wanted = expected if text else expected[:80]
            first = None
            for i, (n, workers, window) in enumerate(choices):
                j = Job(prior if prior and i == 0 else exe, None, root/f"job-{text}-{i}", spec, args)
                opts = (PARTS, n) if n else ()
                p = j.plan(*opts, WORKERS, workers, "--window", window)
                r, files = run(j, p)
                assert Counter(files) == Counter(wanted), (i, len(files), len(wanted))
                assert len(r["candidates"]) == len(files) and not r["summary"]["unscanned"]
                if first is None:
                    first = r
                compare(r, first)
                for k in ("scan_progress", "scanned", "read_bytes"):
                    assert r["summary"].get(k) == first["summary"].get(k), (i, k)
            print("FC02a inventory", int(text), len(choices), len(wanted), sum(map(len, wanted)),
                  first["summary"]["read_bytes"], flush=True)
        assert src.read_bytes() == data


def boundaries(exe):
    data, _ = image()
    with TemporaryDirectory() as td:
        j = Pair(exe, Path(td), data)
        cases = [("--gap", f"{M-1}:4"), ("--gap", f"{4*M-1}:1"),
                 ("--max-read", str(len(data)+M//2)), ("--max-candidates", 3),
                 ("--max-scan-seconds", 45), ("--scan-from", 7, "--scan-to", 1173)]
        for k, args in enumerate(cases):
            baseline = None
            for n in (0, 2, 4, 8):
                p = j.plan(*GZIP, *LUCENE, *args, PARTS, n, PREVIEW)
                fail = k in (2, 3)
                j.run(p, fail=fail)
                r = cli(exe, "query", *j.ref(p))
                s = r["summary"]
                assert not r.get("receipts") and not j.target.exists()
                assert (s["status"] == "budget_exhausted") == fail
                if k < 2:
                    assert s["preview"]["files"] == 59
                if baseline is None:
                    baseline = r
                compare(r, baseline)
                for field in ("scanned", "scan_progress", "preview", "read_bytes"):
                    # Work in flight when the marker cap is reached is
                    # charged. No partial checkpoint may be committed.
                    if k == 3 and field == "read_bytes":
                        assert len(data) <= s[field] <= 2*len(data)
                        continue
                    assert s.get(field) == baseline["summary"].get(field), (k, n, field)
        print("FC02a boundaries", len(cases), len(cases)*4, flush=True)

def stripe(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, expected = fixture()
        spec, limits, rates = striped_inputs(root, raw)
        stamp = fingerprint(spec)
        j = Job(exe, None, root/"stripe", spec, SEARCH)
        a, first, calls = observed(j, j.plan("--jobs", 4), limits, {})
        b, out, trace = observed(j, j.plan("--jobs", 4, PARTS, 4, *LIMITS), limits, rates)
        assert calls == trace and first == out and Counter(out) == Counter(expected)
        compare(a, b)
        assert fingerprint(spec) == stamp
        print("FC02a stripe", len(out), sum(map(len, out)), b["summary"]["read_bytes"],
              sum(sum(rows.values()) for rows in calls.values()), flush=True)


def index(exe):
    raw, _ = image()
    with TemporaryDirectory() as td:
        j = Pair(exe, Path(td), raw)
        args = (*GZIP, *LUCENE)
        normal = j.run(j.plan(*args))
        assert len(normal["receipts"]) == 60
        produced = j.run(j.plan(*args, PARTS, 4, PREVIEW, "--save-index"))
        key = produced["summary"]["index_id"]
        j.plan(*args, PARTS, 2, "--from-index", key, fail=True)
        replay = j.run(j.plan(*args, "--from-index", key))
        verify(normal, replay, key)
        assert j.src.read_bytes() == raw
        print("FC02a index", len(normal["receipts"]), normal["summary"]["read_bytes"],
              replay["summary"]["read_bytes"], replay["summary"]["reused_discovery_bytes"], flush=True)


def restart(exe):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    data, _ = image()
    with TemporaryDirectory() as td:
        root = Path(td)
        src = root/"input"
        src.write_bytes(data)
        src.chmod(0o400)
        spec = dict(members=[dict(id="m", path=str(src))], target="m")
        control = Job(exe, None, root/"control", spec, SEARCH)
        normal, expected = run(control, control.plan("--jobs", 4))
        assert len(expected) == 60
        stages = ("batch", "validation-batch", "validated", "batch-reserved", "published", "receipt", "done")
        for stage in stages:
            j = Job(exe, worker, root/stage, spec, SEARCH)
            plan = j.plan(PARTS, 4, "--jobs", 4)
            before = j.stop(plan, stage)
            if stage == "batch":
                assert before["summary"]["unscanned"] == len(data)-4*M
            saved = j.preserve(plan)
            path = j.root/(plan["id"]+".json")
            changed = deepcopy(plan)
            changed["request"]["scan_shards"] = 2
            path.write_text(json.dumps(changed))
            j.call("resume", plan, fail=True)
            assert j.preserve(plan) == saved
            path.write_text(json.dumps(plan))
            for _ in range(2):
                j.call("resume", plan)
                r = j.report(plan)
                compare(r, normal)
                assert j.files(plan, r) == expected
        assert src.read_bytes() == data
        print("FC02a exits", len(stages), 2*len(stages), len(expected), sum(map(len, expected)), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    controls(exe, prior)
    coverage(exe, prior)
    boundaries(exe)
    index(exe)
    complete_copy(lambda: stripe(exe))
    restart(exe)
    for level in (5, 6):
        complete_copy(lambda: stack(exe, level, shards=4))

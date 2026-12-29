"""JB02d. Decide which signature matches to keep during one fingerprint pass."""
from collections import Counter
from copy import deepcopy
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from batch_index import TRACK, WIDTH, material, oracle
from customrules import FRAME, MASK, definition
from discovery_index import verify
from mixed_index import run
from preview import GZIP, Pair
from refresh_index import (REFRESH, changed, changes, check_result, damaged,
                           exits, flags, save)
from refresh_thin import cases
from restart import Job, compare, snapshot
from source_rate import observed
from trace_reads import complete_copy
from xfsdevices import require_lab

FUSED = "--scan-with-hash"
TAG = "+stream-refresh/1"


def compare_reads(exe, prior):
    data, originals = material()
    with TemporaryDirectory() as td:
        root = Path(td)
        old, spec = save(root, "base", data)
        j = Job(exe, None, root/"job", spec, flags(root))
        donor = j.plan(*TRACK, "--report-only", FUSED)
        assert TAG not in donor["algorithm"]
        if prior:
            assert donor == cli(prior, "plan", "--storage", j.spec, "--work", j.work, *j.args,
                                *TRACK, "--report-only", FUSED)
            j.exe = prior
        r, _ = run(j, donor)
        key = r["summary"]["index_id"]
        saved = j.preserve(donor)
        j.exe = exe
        old.rename(root/"offline")
        revised = changed(data)
        src, spec = save(root, "current", revised)
        j.spec.write_text(json.dumps(spec))
        if prior:
            cli(prior, "plan", "--storage", j.spec, "--work", j.work, "--output", j.out,
                *j.args, REFRESH, key, FUSED, fail=True)
        limits = {src: [(0, len(data))]}
        modes = ((), (REFRESH, key), (FUSED,), (FUSED, *TRACK), (REFRESH, key, FUSED))
        reports, calls = [], []
        for mode in modes:
            p = j.plan(*mode)
            assert (TAG in p["algorithm"]) == (mode == modes[-1])
            current, got, counts = observed(j, p, limits, {})
            assert Counter(got) == Counter([originals[0], originals[3], originals[4]])
            if reports:
                compare(reports[0], current)
                assert got == reference
            else:
                reference = got
            reports.append(current)
            calls.append(counts[src])
            if REFRESH in mode:
                assert check_result(j, p, current, key, revised, oracle(data)) == [0, 2, 3]
        assert calls[2] == calls[3] == calls[4]
        assert calls[1] < calls[0] and calls[4] < calls[1]
        assert sum(n * count for (n, _, _), count in (calls[1]-calls[4]).items()) == WIDTH+5
        assert j.preserve(donor) == saved
        new_key = reports[-1]["summary"]["index_id"]
        reused, bodies = run(j, j.plan("--from-index", new_key))
        verify(reports[0], reused, new_key)
        assert reference == bodies
        assert src.read_bytes() == revised and (root/"offline").read_bytes() == data
        print("JB02d reads", len(reference), sum(map(len, reference)),
              *(r["summary"]["read_bytes"] for r in reports), *(sum(c.values()) for c in calls), flush=True)


def budgets(exe):
    raw = bytearray(WIDTH*2)
    for i in range(6):
        raw[256*i:256*i+len(FRAME)] = FRAME
    with TemporaryDirectory() as td:
        root = Path(td)
        j = Pair(exe, root, raw)
        args = ("--rule", definition(root, MASK), "--report-only")
        parent = j.run(j.plan(*args, *TRACK))
        key = parent["summary"]["index_id"]
        opts = (*args, REFRESH, key, FUSED)
        # Both copying a crowded region and searching a changed one can
        # exhaust the same allowance. No incomplete index may be published.
        for which in ("retained", "changed"):
            if which == "changed":
                raw[7001] = 1
                j.src, _ = save(root, "changed", raw)
            plan = j.plan(*opts, "--max-candidates", 1)
            j.run(plan, fail=True)
            r = cli(exe, "query", *j.ref(plan))
            s = r["summary"]
            assert s["status"] == "budget_exhausted" and s["unscanned"] == len(raw)
            assert not s.get("index_id") and not s.get("index_refresh")
            assert s["read_bytes"] == len(raw) and not r.get("candidates")
        incomplete = j.plan(*opts, "--max-read", len(raw)-1)
        before = snapshot(j.work)
        j.run(incomplete, fail=True)
        after = snapshot(j.work)
        lock = "job-"+incomplete["id"]+"/job.lock"
        assert after.keys()-before.keys() == {lock} and not (j.work/lock).read_bytes()
        assert all(after[k] == v for k, v in before.items()) and not j.target.exists()
        print("JB02d budget", 2, len(raw), 1, flush=True)


def refuse(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, _ = material()
        j = Pair(exe, root, raw)
        args = (*flags(root), "--report-only")
        donor = j.run(j.plan(*args, *TRACK))
        key = donor["summary"]["index_id"]
        old = j.run(j.plan(*args, "--save-index"))["summary"]["index_id"]
        before = snapshot(j.work)
        opts = (*args, FUSED, REFRESH, key)
        for extra in (("--scan-shards", 2), ("--max-scan-seconds", 1),
                      ("--from-index", key), ("--member-sha256", "data="+digest(raw))):
            j.plan(*opts, *extra, fail=True)
        valid = j.plan(*opts)
        altered = deepcopy(valid)
        altered["algorithm"] = altered["algorithm"].replace(TAG, "")
        assert altered != valid
        j.run(altered, fail=True)
        j.run(valid, grant="0"*64, fail=True)
        wrong = key[:65]+("0" if key[65] != "0" else "1")+key[66:]
        for bad in ((*args, REFRESH, old), (*args, REFRESH, wrong),
                    (*GZIP, "--report-only", REFRESH, key), (*args, REFRESH, key, "--read", f"1:{len(raw)-1}")):
            j.run(j.plan(*bad, FUSED), fail=True)
        assert snapshot(j.work) == before and not j.target.exists()
        # Sparse size only. Neither of the following plans is ever executed.
        bound = 2 << 40
        j.src = root/"logical"
        with j.src.open("xb") as stream:
            stream.truncate(bound+1)
        j.plan(*opts, fail=True)
        assert TAG in j.plan(*opts, "--read", f"0:{bound}")["algorithm"]
        assert TAG not in j.plan(*args, REFRESH, key)["algorithm"]
        assert TAG not in j.plan(*args, *TRACK, FUSED)["algorithm"]
        assert snapshot(j.work) == before and not j.target.exists()
        print("JB02d refuse", 4, 2, 4, bound, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    complete_copy(lambda: compare_reads(exe, prior))
    budgets(exe)
    refuse(exe)
    changes(exe, stream=True)
    damaged(exe, stream=True)
    exits(exe, stream=True)
    cases(exe, stream=True)

"""JB02b. File-backed changes reuse only identical discovery intervals."""
from base64 import b64decode, b64encode
from collections import Counter
from copy import deepcopy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from batch_index import ARGS, TRACK, WIDTH, check_table, material, oracle
from customrules import FRAME, MASK, definition
from discovery_index import stable, verify
from mixed_index import run
from preview import GZIP, Pair
from restart import Job, compare, encoded, snapshot
from source_rate import observed
from trace_reads import complete_copy
from xfsdevices import require_lab

REFRESH = "--refresh-index"
M = 1 << 20


def check_result(j, plan, report, key, raw, prev, gaps=()):
    summary = report["summary"]
    hashes = oracle(raw, gaps=gaps)
    assert len(hashes) == len(prev)
    parts = list(range(0, len(raw), WIDTH))
    retained = [i for i in range(len(parts)) if hashes[32*i:32*i+32] == prev[32*i:32*i+32]]
    amount = sum(min(WIDTH, len(raw)-parts[i]) for i in retained)
    expected = dict(source_index=key, reused_regions=len(retained), rescanned_regions=len(parts)-len(retained),
                    reused_bytes=amount, rescanned_bytes=len(raw)-amount)
    assert summary["index_refresh"] == expected and summary["index_id"] != key
    assert "reused_index" not in summary and not summary.get("reused_markers")
    stats = cli(j.exe, "query", "--work", j.work, "--job", plan["id"], "--stats")
    assert stats["index_refresh"] == expected
    assert check_table(j, plan, hashes) == summary["index_id"]
    return retained


def flags(root):
    return (*ARGS, "--rule", definition(root, MASK), "--window", M)


def save(root, name, raw):
    source = root/name
    source.write_bytes(raw)
    source.chmod(0o400)
    return source, dict(members=[dict(id="volume", path=str(source))], target="volume")


def changed(data):
    revised = bytearray(data)
    # The first Lucene literal starts in the preceding region. Change its
    # body beyond all lookahead so the marker survives but validation fails.
    revised[WIDTH+853] ^= 1
    return revised


def reads(exe, prior):
    data, originals = material()
    with TemporaryDirectory() as td:
        root = Path(td)
        old, spec = save(root, "before", data)
        j = Job(exe, None, root/"job", spec, flags(root))
        old_plan = j.plan(*TRACK, "--report-only", "--scan-with-hash")
        if prior:
            assert old_plan == cli(prior, "plan", "--storage", j.spec, "--work", j.work, *j.args,
                                   *TRACK, "--report-only", "--scan-with-hash")
            j.exe = prior
        a, _ = run(j, old_plan)
        key = a["summary"]["index_id"]
        assert check_table(j, old_plan, oracle(data)) == key
        donor = j.preserve(old_plan)
        # The old source file is no longer available. No old path is needed.
        old.rename(root/"offline")
        revised = changed(data)
        src, new_spec = save(root, "after", revised)
        j.spec.write_text(json.dumps(new_spec))
        if prior:
            cli(prior, "plan", "--storage", j.spec, "--work", j.work, "--output", j.out, *j.args,
                REFRESH, key, fail=True)
        j.exe = exe
        limits = {src: [(0, len(data))]}
        fresh, actual, normal = observed(j, j.plan(), limits, {})
        fused, together, fused_calls = observed(j, j.plan("--scan-with-hash"), limits, {})
        plan = j.plan(REFRESH, key)
        assert plan["request"]["save_index"] and plan["request"]["track_batches"]
        assert "+refresh-index/1" in plan["algorithm"]
        updated, result, partial = observed(j, plan, limits, {})
        compare(updated, fresh)
        compare(updated, fused)
        assert actual == together == result
        assert Counter(actual) == Counter([originals[0], originals[3], originals[4]])
        assert len(a["candidates"]) == 6
        assert check_result(j, plan, updated, key, revised, oracle(data)) == [0, 2, 3]
        # Four one-MiB requests per full region, plus five bytes of
        # lookahead at each nonterminal boundary for this rule set.
        def spans(owned):
            wanted = Counter()
            for i in owned:
                lo = i*WIDTH
                hi = min((i+1)*WIDTH+5, len(data))
                for at in range(lo, hi, M):
                    n = min(hi-at, M)
                    wanted[(n, at, n)] += 1
            return wanted
        assert normal[src] == partial[src]+spans([0, 2, 3]), normal[src]-partial[src]
        assert partial[src] == fused_calls[src]+spans([1]), partial[src]-fused_calls[src]
        # An ordinary exact reuse still refuses the old donor.
        j.call("run", j.plan("--from-index", key), fail=True)
        assert j.preserve(old_plan) == donor
        newer = updated["summary"]["index_id"]
        reused, delivery = run(j, j.plan("--from-index", newer))
        verify(fresh, reused, newer)
        assert delivery == result and "index_refresh" not in reused["summary"]
        assert src.read_bytes() == revised and (root/"offline").read_bytes() == data
        print("JB02b reads", len(actual), sum(map(len, actual)),
              *(r["summary"]["read_bytes"] for r in (fresh, updated, fused, reused)),
              *(sum(c[src].values()) for c in (normal, partial, fused_calls)), flush=True)


def changes(exe, *, stream=False):
    tag = "JB02d" if stream else "JB02b"
    data, originals = material()
    with TemporaryDirectory() as td:
        root = Path(td)
        path, spec = save(root, "base", data)
        j = Job(exe, None, root/"job", spec, (*flags(root), "--allow-partial"))
        parent = j.plan(*TRACK, "--report-only", "--scan-shards", 4)
        before, _ = run(j, parent)
        key = before["summary"]["index_id"]
        previous = oracle(data)
        saved = j.preserve(parent)
        cases = ("same", "create", "erase", "first254", "first255", "header", "gap", "split", "all")
        totals = [0, 0, 0]
        for case in cases:
            raw = bytearray(data)
            gaps = []
            wanted = originals.copy()
            keep = {
                "same": [0, 1, 2, 3], "create": [0, 2, 3], "erase": [0, 2, 3],
                "first254": [0, 3], "first255": [0, 1, 3],
                "header": [2, 3], "gap": [0, 3], "split": [2, 3], "all": []
            }[case]
            if case == "create":
                raw[WIDTH+17003:WIDTH+17003+len(FRAME)] = FRAME
                wanted.append(FRAME)
            if case == "erase":
                raw[WIDTH+6149] ^= 1
                del wanted[2]
            if case in ("first254", "first255"):
                raw[2*WIDTH+int(case[-3:])] ^= 1
            if case == "header":
                raw[WIDTH] ^= 1
                del wanted[1]
            if case == "gap":
                gaps = [(2*WIDTH+217, 2*WIDTH+234)]
            if case == "split":
                gaps = [(WIDTH-11, WIDTH+32)]
                del wanted[1]
            if case == "all":
                for off in (733, WIDTH+9141, 2*WIDTH+8120, 3*WIDTH+333):
                    raw[off] ^= 1
            opts = tuple(x for a, b in gaps for x in ("--gap", f"{a}:{b-a}"))
            current, spec = save(root, case, raw)
            j.spec.write_text(json.dumps(spec))
            ref, source = run(j, j.plan(*opts))
            assert Counter(source) == Counter(wanted), (case, list(map(len, source)))
            mode = ("--scan-with-hash", "--scan-workers", 4) if stream else ("--scan-shards", 4)
            p = j.plan(*opts, REFRESH, key, *mode, "--jobs", 3)
            r, files = run(j, p)
            assert files == source
            compare(r, ref)
            assert check_result(j, p, r, key, raw, previous, gaps) == keep
            assert current.read_bytes() == raw
            totals[0] += len(files)
            totals[1] += sum(map(len, files))
            totals[2] += len(keep)
            print(tag, "case", case, len(keep), len(files), r["summary"]["index_refresh"]["reused_bytes"],
                  ref["summary"]["read_bytes"], r["summary"]["read_bytes"], flush=True)
        assert j.preserve(parent) == saved and path.read_bytes() == data
        print(tag, "changes", len(cases), *totals, flush=True)


def refusals(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        data, _ = material()
        j = Pair(exe, root, data)
        args = flags(root)
        r = j.run(j.plan(*args, *TRACK, "--report-only"))
        key = r["summary"]["index_id"]
        old = j.run(j.plan(*args, "--save-index", "--report-only"))["summary"]["index_id"]
        before = snapshot(j.work)
        for value in ("", key+"1", key.upper(), key.replace(".", "x"), "x"*64+key[64:]):
            j.plan(*args, REFRESH, value, fail=True)
        for opts in ((REFRESH, key), ("--from-index", key), ("--scan-with-hash", "--scan-shards", 2),
                     ("--max-scan-seconds", 1), ("--candidate", "0"*64), ("--driver", "text"),
                     ("--driver", "xfs"), ("--partition", 1), ("--scan-block", 1)):
            j.plan(*args, REFRESH, key, *opts, fail=True)
        plan = j.plan(*args, REFRESH, key)
        bad = deepcopy(plan)
        bad["request"]["refresh_index"] = old
        j.run(bad, fail=True)
        assert before == snapshot(j.work)
        alternate = dict(MASK)
        alternate["offset"] = 3
        alt = root/"alternate"
        alt.mkdir()
        rule = definition(alt, alternate)
        wrong = key[:65]+("0" if key[65] != "0" else "1")+key[66:]
        rejected = [(*args, REFRESH, old), (*args, REFRESH, wrong), (*GZIP, REFRESH, key),
                    (*args, REFRESH, key, "--read", f"1:{len(data)-1}"),
                    (*ARGS, "--rule", rule, REFRESH, key)]
        for flags2 in rejected:
            p = j.plan(*flags2)
            j.run(p, fail=True)
            report = cli(exe, "query", *j.ref(p))
            assert report["summary"]["unscanned"] == len(data)-int("--read" in flags2)
            assert not report.get("receipts") and not report.get("candidates") and not report["summary"].get("index_id")
        assert not list(j.target.iterdir()) and j.src.read_bytes() == data
        print("JB02b refused", 14, 1, len(rejected), flush=True)


def limits(exe):
    raw = bytearray(WIDTH*2)
    for i in range(6):
        raw[256*i:256*i+len(FRAME)] = FRAME
    with TemporaryDirectory() as td:
        root = Path(td)
        j = Pair(exe, root, raw)
        args = ("--rule", definition(root, MASK), "--report-only")
        parent = j.run(j.plan(*args, *TRACK))
        key = parent["summary"]["index_id"]
        first = j.plan(*args, REFRESH, key, "--max-candidates", 1)
        j.run(first, fail=True)
        s = cli(exe, "query", *j.ref(first))["summary"]
        assert s["status"] == "budget_exhausted" and s["unscanned"] == len(raw)
        assert not s.get("index_id") and not s.get("index_refresh")
        raw[WIDTH+333] = 1
        j.src, _ = save(root, "next", raw)
        second = j.plan(*args, REFRESH, key, "--max-read", len(raw)+4096)
        j.run(second, fail=True)
        s = cli(exe, "query", *j.ref(second))["summary"]
        assert s["status"] == "budget_exhausted" and s["unscanned"] == WIDTH
        assert s["read_bytes"] == len(raw)+4096 and not s.get("index_id") and not s.get("index_refresh")
        assert not j.target.exists()
        print("JB02b limits", 2, s["read_bytes"], s["unscanned"], flush=True)


def damaged(exe, *, stream=False):
    tag = "JB02d" if stream else "JB02b"
    raw, _ = material()
    with TemporaryDirectory() as td:
        root = Path(td)
        j = Pair(exe, root, raw)
        args = flags(root)
        donor = j.plan(*args, *TRACK, "--report-only")
        initial = j.run(donor)
        key = initial["summary"]["index_id"]
        new = j.plan(*args, REFRESH, key, *(("--scan-with-hash",) if stream else ()))
        full = j.run(new)
        output = snapshot(j.target)
        path = j.work/("job-"+new["id"])/"state.json"
        original = path.read_bytes()
        cases = ("mask", "padding", "empty", "status", "source", "reused", "scanned", "count", "id")
        for case in cases:
            envelope = json.loads(original)
            state = envelope["body"]
            info = state["report"]["summary"]["index_refresh"]
            mask = b64decode(state["refresh_mask"])
            assert mask == bytes([15])
            if case == "mask":
                # Change both the decision and the totals coherently. The
                # completed index must still bind the original bitset.
                state["refresh_mask"] = b64encode(bytes([14])).decode()
                info.update(reused_bytes=len(raw)-WIDTH, rescanned_bytes=WIDTH, reused_regions=3, rescanned_regions=1)
            if case == "padding":
                state["refresh_mask"] = b64encode(bytes([31])).decode()
            if case == "empty":
                del state["refresh_mask"]
            if case == "status":
                del state["report"]["summary"]["index_refresh"]
            if case == "source":
                info["source_index"] = "0"*64+"."+"f"*64
            if case == "reused":
                info["reused_bytes"] -= 1
            if case == "scanned":
                info["rescanned_bytes"] += 1
            if case == "count":
                info["reused_regions"] += 1
            if case == "id":
                del state["plan"]["request"]["refresh_index"]
            envelope["digest"] = digest(encoded(state))
            altered = encoded(envelope)
            assert altered != original
            path.write_bytes(altered)
            cli(exe, "query", *j.ref(new), fail=True)
            cli(exe, "query", *j.ref(new), "--stats", fail=True)
            j.run(new, "resume", fail=True)
            assert path.read_bytes() == altered and snapshot(j.target) == output
            path.write_bytes(original)
        stable(full, j.run(new, "resume"), len(raw))
        print(tag, "damage", len(cases), len(cases)*3, flush=True)


def exits(exe, *, stream=False):
    tag = "JB02d" if stream else "JB02b"
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    data, originals = material()
    with TemporaryDirectory() as td:
        root = Path(td)
        old, previous = save(root, "base", data)
        raw = bytearray(data)
        raw[WIDTH+9001:WIDTH+9001+len(FRAME)] = FRAME
        now, spec = save(root, "current", raw)
        args = (*flags(root), "--allow-partial")
        control = Job(exe, worker, root/"fresh", spec, args)
        ref, expected = run(control, control.plan())
        assert Counter(expected) == Counter([*originals, FRAME])
        stages = ("created", "batch", "validated", "published", "receipt", "index-ready", "done")
        for stage in stages:
            j = Job(exe, worker, root/stage, previous, args)
            d = j.plan(*TRACK, "--report-only")
            src, _ = run(j, d)
            key = src["summary"]["index_id"]
            snapshot0 = j.preserve(d)
            j.spec.write_text(json.dumps(spec))
            mode = ("--scan-with-hash",) if stream else ("--scan-shards", 4)
            p = j.plan(REFRESH, key, *mode)
            initial = j.stop(p, stage)
            saved = j.preserve(p)
            if stage != "done":
                assert "index_refresh" not in initial["summary"] and "index_id" not in initial["summary"]
            if stage == "batch":
                assert initial["summary"]["scanned"] == (len(raw) if stream else WIDTH)
                # Move a copied position but leave it in bounds and ordered.
                path = j.work/("job-"+p["id"])/"state.json"
                original = path.read_bytes()
                wrapper = json.loads(original)
                body = wrapper["body"]
                donor_group = next(g for g in body["markers"]["groups"] if g["name"] == "gzip")
                donor_group["headers"][0] += 1
                wrapper["digest"] = digest(encoded(body))
                altered = encoded(wrapper)
                path.write_bytes(altered)
                j.call("resume", p, fail=True)
                assert path.read_bytes() == altered and not snapshot(j.output(p))
                path.write_bytes(original)
            folder = j.work/("job-"+d["id"])
            absent = root/("absent-"+stage)
            folder.rename(absent)
            j.call("resume", p, fail=True)
            assert j.preserve(p) == saved
            absent.rename(folder)
            for _ in range(2):
                j.call("resume", p)
                end = j.report(p)
                compare(end, ref)
                assert j.files(p, end) == expected
                assert check_result(j, p, end, key, raw, oracle(data)) == [0, 2, 3]
            assert j.preserve(d) == snapshot0
        assert old.read_bytes() == data and now.read_bytes() == raw
        print(tag, "exits", len(stages), 2*len(stages), len(expected), sum(map(len, expected)), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    complete_copy(lambda: reads(exe, prior))
    changes(exe)
    refusals(exe)
    limits(exe)
    damaged(exe)
    exits(exe)

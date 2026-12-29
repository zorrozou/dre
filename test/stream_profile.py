"""JB02e. Optional isolated Linux CPU comparison for four delivery modes."""
from collections import Counter, defaultdict
from hashlib import shake_256
from pathlib import Path
from statistics import median
from tempfile import TemporaryDirectory
import argparse
import json
import os
import resource

from batch_index import TRACK, WIDTH, oracle
from customrules import FIXED, FRAME, HEAD, definition
from refresh_index import REFRESH, check_result, save
from restart import Job, compare
from xfsdevices import require_lab

FUSED = "--scan-with-hash"
COUNT = 8
MODES = ("plain", "track", "refresh", "stream")


def images():
    buf = bytearray(shake_256(b"DRE repeated discovery profile 1").digest(COUNT*WIDTH))
    assert HEAD not in buf
    starts = [i*WIDTH+4096+i for i in range(COUNT)]
    for pos in starts:
        buf[pos:pos+len(FRAME)] = FRAME
    return bytes(buf), starts


def arguments(root, size):
    out = ["--window", 1 << 20, "--allow-partial"]
    for i in range(size):
        # One matching rule. The other fixed patterns have distinct stems.
        row = dict(FIXED)
        if i:
            name = f"sample{i}"
            row.update(name=name, header_hex=(f"pattern-{i:02d}!").encode().hex())
        out.extend(("--rule", definition(root, row, f"pattern{i}.json")))
    return tuple(out)


def cpu():
    usage = resource.getrusage(resource.RUSAGE_CHILDREN)
    return usage.ru_utime+usage.ru_stime


def trial(exe, root, old, starts, args, changed, rotation):
    _, src = save(root, "old", old)
    j = Job(exe, None, root/"job", src, args)
    donor = j.plan("--report-only", *TRACK, FUSED)
    key = j.call("run", donor)["index_id"]
    initial = j.preserve(donor)
    new = bytearray(old)
    for i in range(changed):
        new[WIDTH*i+627] ^= 1
    _, spec = save(root, "new", new)
    j.spec.write_text(json.dumps(spec))
    modes = dict(plain=(FUSED,), track=(*TRACK, FUSED), refresh=(REFRESH, key), stream=(REFRESH, key,FUSED))
    plans = {name: j.plan("--report-only", *mode) for name, mode in modes.items()}
    # Time only the child process for "run". Planning, independent
    # comparison, state preservation and offline queries are excluded.
    results = {}
    order = list(MODES)
    if rotation >= 4:
        order.reverse()
    offset = rotation%4
    for name in order[offset:]+order[:offset]:
        begin = cpu()
        summary = j.call("run", plans[name])
        elapsed = round(1e6*(cpu()-begin))
        assert elapsed > 0 and summary["status"] in ("completed", "partial")
        results[name] = elapsed, summary["read_bytes"]
    before = oracle(old)
    ref = j.report(plans["plain"])
    assert Counter((r["region"]["offset"],r["region"]["length"]) for r in ref["candidates"]) == Counter(
        (p, len(FRAME)) for p in starts)
    for name in MODES:
        report = j.report(plans[name])
        compare(report, ref)
        if name in ("refresh", "stream"):
            assert check_result(j, plans[name], report, key, new, before) == list(range(changed,COUNT))
    assert results["plain"][1] == results["track"][1] == results["stream"][1]
    assert (results["refresh"][1] > results["stream"][1]) == (changed > 0)
    assert j.preserve(donor) == initial and not list(j.out.iterdir())
    return results


def experiment(exe, repetitions):
    raw, starts = images()
    os.environ["GOMAXPROCS"] = "1"
    allowed = sorted(os.sched_getaffinity(0))
    os.sched_setaffinity(0, {allowed[os.getpid()%len(allowed)]})
    for size in (1, 16):
        for changed in (0, 1, 8):
            with TemporaryDirectory() as td:
                root = Path(td)
                args = arguments(root, size)
                times = defaultdict(list)
                reads = None
                for n in range(-1, repetitions):
                    with TemporaryDirectory(dir=root) as case:
                        result = trial(exe, Path(case), raw, starts, args, changed, n)
                    amount = [result[name][1] for name in MODES]
                    if n < 0:
                        reads = amount
                        continue
                    assert amount == reads
                    values = [result[name][0] for name in MODES]
                    print("JB02e run", size, changed, n, *values, flush=True)
                    for name, m in zip(MODES, values, strict=True):
                        times[name].append(m)
                print("JB02e medians", size, changed, repetitions,
                      *(round(median(times[name])) for name in MODES), *reads, flush=True)
    print("JB02e verified", 6, repetitions, len(MODES)*6*(repetitions+1), len(starts), len(raw), flush=True)


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--repeats", type=int, choices=(1, 4, 8, 16), default=8)
    options = parser.parse_args()
    experiment(options.exe.resolve(strict=True), options.repeats)

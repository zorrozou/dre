"""Optional LV03a comparisons with warm input and fresh plans. No timing gate."""
from pathlib import Path
from resource import RUSAGE_CHILDREN, getrusage
from statistics import median
from tempfile import TemporaryDirectory
from time import perf_counter_ns
import argparse
import os

from classic_scope import PE, fixture, require_lab
from fsranges import fingerprint
from lvmread import graph
from restart import Job, compare
from trace_files import containers


def measure(exe, root, spec, expected, ref):
    with TemporaryDirectory(dir=root) as temp:
        job = Job(exe, None, Path(temp)/"job", spec,
                  ("--driver", "ext4", "--include-live", "--directory", "docs"))
        plan = job.plan()
        before = getrusage(RUSAGE_CHILDREN)
        start = perf_counter_ns()
        summary = job.call("run", plan)
        elapsed = perf_counter_ns() - start
        after = getrusage(RUSAGE_CHILDREN)
        cpu = after.ru_utime - before.ru_utime + after.ru_stime - before.ru_stime
        report = job.report(plan)
        assert report["summary"] == summary and summary["status"] == "completed"
        assert job.files(plan, report) == expected
        if ref is not None:
            compare(report, ref)
            assert summary["read_bytes"] == ref["summary"]["read_bytes"]
        return report, elapsed / 1_000_000, cpu * 1000


def timed(prior, current, pairs):
    for unit in (4096, PE):
        with TemporaryDirectory() as td:
            root = Path(td).resolve()
            paths, views, _, _, _ = fixture(root, unit)
            name = "prior"
            spec, _ = containers(root, graph(paths, name), {})
            _, expected, _ = views[name]
            series(prior, current, pairs, root, spec, [expected, expected], "LV03a", unit)


def timed_thin(prior, current, pairs):
    from thin_scope import image, NAMES

    with TemporaryDirectory() as td:
        base = Path(td).resolve()
        paths, _, bodies, *_ = image(base)
        for name, body in zip(NAMES, bodies, strict=True):
            root = base/name
            root.mkdir()
            spec, _ = containers(root, graph(paths, name), {})
            series(prior, current, pairs, root, spec, [body], "SN02e", name)


def series(prior, current, pairs, root, spec, expected, tag, case_id):
    original = fingerprint(spec)
    reference, _, _ = measure(prior, root, spec, expected, None)
    measure(current, root, spec, expected, reference)
    samples = {"before": [], "after": []}
    order = (("before", prior), ("after", current))
    for i in range(pairs):
        for label, exe in order[::(1 if i % 2 == 0 else -1)]:
            _, wall, cpu = measure(exe, root, spec, expected, reference)
            samples[label].append((wall, cpu))
            print(tag, "elapsed", case_id, i+1, label,
                  f"{wall:.3f}", f"{cpu:.3f}", flush=True)
    assert fingerprint(spec) == original
    for label, values in samples.items():
        wall, cpu = zip(*values, strict=True)
        print(tag, "median", case_id, pairs, label, reference["summary"]["read_bytes"],
              f"{median(wall):.3f}", f"{median(cpu):.3f}",
              f"{min(wall):.3f}", f"{max(wall):.3f}", flush=True)


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path, required=True)
    parser.add_argument("--pairs", type=int, choices=range(2, 33, 2), default=12)
    parser.add_argument("--thin", action="store_true", help="time the three thin views instead")
    args = parser.parse_args()
    cpus = sorted(os.sched_getaffinity(0))
    os.sched_setaffinity(0, {cpus[os.getpid() % len(cpus)]})
    run = timed_thin if args.thin else timed
    run(args.previous.resolve(strict=True), args.exe.resolve(strict=True), args.pairs)

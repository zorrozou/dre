"""RU02a. Observe requested physical bytes on isolated lab inputs."""
from collections import Counter, defaultdict
from copy import deepcopy
import gzip
from hashlib import shake_256
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory
import time

from acceptance import cli, record
from fsranges import fingerprint
from mixed_index import run
from preview import Pair
from queryreports import GZIP, LUCENE
from restart import Job, compare, snapshot
from storage import striped
from trace_files import separate
from trace_reads import CALL, IncompleteTrace, audit, complete_copy, records
from xfsdevices import require_lab

M = 1 << 20
UNIT = 64 << 10
BPS = "--source-read-bps"
MEMBER = "--member-read-bps"
SEARCH = (*GZIP, *LUCENE, "--window", M//4, "--scan-workers", 4)
LIMITS = (BPS, 16*M, MEMBER, f"disk-1={4*M}", MEMBER, f"disk-0={2*M}")


def fixture():
    image = bytearray(2*M)
    bodies = []
    for i in range(12):
        at = (i*2+1)*UNIT-2
        data = gzip.compress(shake_256(str(i).encode()).digest(22000+i), mtime=0) if i%2 == 0 else record()
        image[at:at+len(data)] = data
        bodies.append(data)
    return image, bodies


def observed(j, plan, limits, rates, fail=False, copies=1):
    paths = list(limits)
    opts = ["strace", "-ttt", "-ff", "-qq", "-s", "0"]
    if len(paths) > 1:
        opts.append("-y")
    for src in paths:
        assert src.is_absolute() and src.is_file() and not src.is_symlink()
        opts.extend(("-P", src))
    with TemporaryDirectory(dir=j.root) as td:
        root = Path(td)
        opts.extend(("-e", "trace=read,readv,pread64,preadv,preadv2,sendfile,splice,copy_file_range,mmap",
                     "-e", "signal=none", "-o", root/"reads", j.exe, "run", "--plan",
                     j.root/(plan["id"]+".json"), "--approve", plan["id"]))
        # Epoch timestamps are truncated to microseconds by this tracer.
        start = time.time_ns()
        proc = subprocess.run(opts, capture_output=True, timeout=100)
        assert proc.returncode == int(fail), proc.stderr[-190:]
        report = j.report(plan)
        assert json.loads(proc.stdout) == report["summary"]
        data = defaultdict(list)
        incomplete = False
        for row in records(root):
            entry = re.fullmatch(r"(\d+)\.(\d{6})\s+(.+)", row)
            assert entry, row[:128]
            stamp = int(entry[1])*10**9+int(entry[2])*1000
            by, detached = separate([entry[3]], paths)
            if detached:
                incomplete = True
                continue
            for src, group in by.items():
                if group:
                    line, = group
                    assert CALL.fullmatch(line)
                    data[src].append((stamp, line))
        assert set(data) == set(paths)
        result = {}
        for src, lines in data.items():
            amount, calls = audit([s for _, s in lines], limits[src], None, copies)
            charged = 0
            for stamp, line in sorted(lines):
                size, at, got = map(int, CALL.fullmatch(line).groups())
                charged += size
                rate = rates.get(src, 0)
                if rate:
                    # One origin's unused allowance can never pay for a
                    # different origin. Check every call, not just total time.
                    assert charged*10**9 <= (stamp-start+1000)*rate, (src.name, charged, rate, stamp-start)
            assert charged == amount
            result[src] = Counter(tuple(map(int, CALL.fullmatch(s).groups())) for _, s in lines)
            assert sum(result[src].values()) == calls
        total = sum(k[2]*v for c in result.values() for k, v in c.items())
        assert total == report["summary"]["read_bytes"]
        if incomplete:
            raise IncompleteTrace
        return report, j.files(plan, report), result


def striped_inputs(root, raw):
    spec = striped(root, raw, UNIT, 2)
    limits, rates = {}, {}
    for member in spec["members"]:
        i = int(member["id"].split("-")[1])
        path = Path(member["path"])
        end = path.stat().st_size-4
        assert end == member["read"]["offset"]+member["read"]["length"]
        limits[path] = [(end-M, end)]
        rates[path] = (2+i*2)*M
    return spec, limits, rates


def multi(exe, prior):
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, bodies = fixture()
        spec, limits, rates = striped_inputs(root, raw)
        before = fingerprint(spec)
        j = Job(exe, None, root/"current", spec, SEARCH)
        control = j.plan("--jobs", 4)
        assert control == j.plan("--jobs", 4, BPS, 0)
        regular, originals, baseline = observed(j, control, limits, {})
        assert Counter(originals) == Counter(bodies)
        if prior:
            assert control == cli(prior, "plan", "--work", j.work, "--output", j.out, "--storage", j.spec,
                                  *SEARCH, "--jobs", 4)
            cli(prior, "plan", "--work", j.work, "--output", j.out, "--storage", j.spec,
                *SEARCH, *LIMITS, fail=True)
            other = Job(prior, None, root/"before", spec, SEARCH)
            old, pieces = run(other, other.plan("--jobs", 4))
            compare(old, regular)
            assert pieces == originals
        paced = j.plan("--jobs", 4, *LIMITS)
        permuted = (*LIMITS[-2:], *LIMITS[2:4], *LIMITS[:2])
        assert paced == j.plan(*permuted, "--jobs", 4)
        assert paced["id"] != control["id"] and "+read-rate/1" in paced["algorithm"]
        rates_list = paced["request"]["member_read_rates"]
        assert rates_list == [dict(id=f"disk-{i}", bytes_per_second=(2+i*2)*M) for i in (0, 1)]
        results, delivered, limited = observed(j, paced, limits, rates)
        assert delivered == originals and limited == baseline
        compare(results, regular)
        delta = cli(exe, "query", "--work", j.work, "--job", paced["id"], "--compare", control["id"])
        assert delta["counts"]
        for src in sorted(limits):
            counts = limited[src]
            total = sum(k[2]*v for k, v in counts.items())
            print("RU02a member", src.name, rates[src], total, sum(counts.values()), flush=True)
        # With just one member override, the other disk remains unpaced.
        p = j.plan(MEMBER, f"disk-0={2*M}", "--jobs", 4)
        narrow, got, calls = observed(j, p, limits, {root/"disk-0": 2*M})
        assert got == originals and calls == baseline
        compare(narrow, regular)

        # The same sealed markers are reusable under a new pacing policy.
        p = j.plan(*LIMITS, "--save-index", "--report-only")
        inventory, _, _ = observed(j, p, limits, rates)
        key = inventory["summary"]["index_id"]
        p = j.plan("--from-index", key, BPS, 8*M)
        selected, pieces, _ = observed(j, p, limits, {src: 8*M for src in limits})
        assert pieces == originals and selected["summary"]["reused_discovery_bytes"] == len(raw)
        compare(selected, regular)
        # The original physical count budget is independent of pacing.
        amount = len(raw)+M//2
        stopped = []
        for rate in ((), LIMITS):
            p = j.plan(*rate, "--max-read", amount, "--report-only")
            partial, pieces, _ = observed(j, p, limits, rates if rate else {}, fail=True)
            assert not pieces and partial["summary"]["status"] == "budget_exhausted"
            assert partial["summary"]["read_bytes"] == amount and partial["summary"]["unscanned"] > 0
            stopped.append(partial)
        compare(*stopped)
        assert fingerprint(spec) == before
        print("RU02a stripe", len(originals), sum(map(len, originals)), regular["summary"]["read_bytes"],
              selected["summary"]["read_bytes"], amount, flush=True)


def single(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, bodies = fixture()
        j = Pair(exe, root, raw)
        invalid = ((BPS, -1), (BPS, 2**63), (MEMBER, "src-0=1000"), (MEMBER, "missing"),
                   (MEMBER, "=1"), (MEMBER, "test=0"), (MEMBER, "test=-1"),
                   (MEMBER, "test=NaN"), (MEMBER, "test=9223372036854775808"))
        for bad in invalid:
            j.plan(*SEARCH, *bad, "--report-only", fail=True)
        reference = j.plan(*SEARCH, "--report-only")
        assert j.plan(*SEARCH, BPS, 0, "--report-only") == reference
        p = j.plan(*SEARCH, "--report-only", BPS, 8*M)
        j.run(p, grant=reference["id"], fail=True)
        changed = deepcopy(p)
        changed["request"]["budget"]["source_read_bps"] = 0
        j.run(changed, fail=True)
        assert not snapshot(j.work)
        expected = j.run(reference)
        start = time.monotonic_ns()
        result = j.run(p)
        elapsed = time.monotonic_ns()-start
        amount = result["summary"]["read_bytes"]
        assert elapsed*(8*M) >= amount*10**9
        assert amount == expected["summary"]["read_bytes"]
        assert result["summary"]["preview"] == expected["summary"]["preview"]
        assert result["summary"]["preview"]["files"] == len(bodies)
        compare(result, expected)
        fused = j.plan(*SEARCH, BPS, 8*M, "--scan-with-hash", "--report-only")
        out = j.run(fused)
        compare(out, expected)
        assert out["summary"]["read_bytes"] == amount-len(raw)
        # Deliberately make one scan batch take longer than the time
        # budget. Waiting consumes that deadline but no source bytes.
        p = j.plan(*SEARCH, BPS, M, "--max-scan-seconds", 1, "--report-only")
        j.run(p, fail=True)
        limit = cli(exe, "query", *j.ref(p))["summary"]
        assert limit["stop_code"] == "scan_time" and limit["status"] == "budget_exhausted"
        assert limit["unscanned"] == len(raw) and not limit["delivered"]
        assert len(raw) <= limit["read_bytes"] < 2*len(raw)
        assert j.src.read_bytes() == raw and not j.target.exists()
        print("RU02a direct", len(invalid), 2, amount, out["summary"]["read_bytes"],
              limit["unscanned"], limit["read_bytes"], flush=True)


def controls(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, _ = fixture()
        spec, _, _ = striped_inputs(root, raw)
        j = Job(exe, None, root/"plans", spec, SEARCH)
        invalid = ((MEMBER, "absent=1"), (MEMBER, "disk=1"), (MEMBER, "payload-0=1"),
                   (MEMBER, "disk-0=19", MEMBER, "disk-0=20"),
                   (BPS, 1024, MEMBER, "disk-0=1025"))
        for args in invalid:
            cli(exe, "plan", "--storage", j.spec, "--work", j.work, "--output", j.out, *SEARCH, *args, fail=True)
        # An explicitly absent input has no physical read clock.
        del spec["members"][0]["path"]
        size = spec["members"][0].pop("read")["length"]
        spec["members"][0]["missing_bytes"] = size
        j = Job(exe, None, root/"absent", spec, SEARCH)
        j.plan(BPS, M)
        cli(exe, "plan", "--storage", j.spec, "--work", j.work, "--output", j.out,
            *SEARCH, MEMBER, "disk-1=123", fail=True)
        assert not snapshot(j.work) and not snapshot(j.out)
        print("RU02a invalid", len(invalid)+1, flush=True)


def stack(exe, level, shards=0):
    # Read an ext4 snapshot and a carved stream through the same authorized
    # leaf windows on a degraded array. Extra loss crosses the Lucene body.
    from carve_thin import DRIVERS, LENGTH, NAMES, OPTIONS, fixture as versions, picture, record as body
    from lvm import PE
    from parity import encode
    from stack_support import inputs, placement
    from thin_stack import address, restrict, write_pool

    with TemporaryDirectory() as td:
        root = Path(td)
        views, _, _, _ = versions(root)
        tables, _, _, disk = write_pool(root, [views[n] for n in NAMES], True)
        name = "later"
        table = tables[NAMES.index(name)+1]
        pos, layout, chunk = 27*M+PE+101, level-3, 16384
        blocks = encode(disk, level, layout, level-2, chunk)
        _, slot, p, q, off, _ = placement(level, layout, chunk, address(table, pos))
        absent, last = ((slot,), p) if level == 5 else ((slot, p), q)
        faults = {f"leaf{last}": [(off, 73)]}
        spec, limits = inputs(root, blocks, len(disk), name, LENGTH, level, layout, chunk, absent, faults)
        assert restrict(spec, limits, tables, table)
        stamp = fingerprint(spec)
        # Standalone carving drops the filesystem and free-space filter.
        args = DRIVERS[2:] if shards else DRIVERS
        opts = OPTIONS[1:] if shards else OPTIONS
        j = Job(exe, None, root/"stack", spec, args)
        normal, first = run(j, j.plan(*opts))
        rates = {path: 16*M for path in limits}
        member, = [m for m in spec["members"] if m["id"] == f"leaf{last}"]
        rates[Path(member["path"])] = 8*M
        flags = (BPS, 16*M, MEMBER, member["id"]+"="+str(8*M))
        extra = ("--scan-shards", shards) if shards else ()
        plan = j.plan(*opts, *flags, *extra)
        limited, second, observed_calls = observed(j, plan, limits, rates, copies=0)
        compare(normal, limited)
        assert normal["summary"]["read_bytes"] == limited["summary"]["read_bytes"]
        text = body(name)
        gap = pos-(27*M-2)
        assert first == second and sorted(second) == sorted([picture("old"), picture("unchanged"),
                                                            text[:gap], text[gap+73:]])
        assert stamp == fingerprint(spec)
        print("FC02a stack" if shards else "RU02a stack", level, len(limits), len(first), sum(map(len, first)),
              normal["summary"]["read_bytes"], sum(sum(c.values()) for c in observed_calls.values()), flush=True)


def restart(exe):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, bodies = fixture()
        spec, _, _ = striped_inputs(root, raw)
        stamp = fingerprint(spec)
        normal = Job(exe, worker, root/"control", spec, SEARCH)
        control, files = run(normal, normal.plan("--jobs", 4))
        assert Counter(files) == Counter(bodies)
        stages = ("batch", "validated", "batch-reserved", "batch-ready", "published", "receipt", "done")
        rules = (BPS, 128*M, MEMBER, f"disk-0={64*M}", "--jobs", 4)
        for stage in stages:
            j = Job(exe, worker, root/stage, spec, SEARCH)
            p = j.plan(*rules)
            j.stop(p, stage)
            before = j.preserve(p)
            original = j.root/(p["id"]+".json")
            for field in ("source", "member"):
                bad = deepcopy(p)
                if field == "source":
                    bad["request"]["budget"]["source_read_bps"] = 0
                else:
                    bad["request"]["member_read_rates"].clear()
                original.write_text(json.dumps(bad))
                j.call("resume", p, fail=True)
                assert j.preserve(p) == before
            original.write_text(json.dumps(p))
            for _ in range(2):
                j.call("resume", p)
                after = j.report(p)
                compare(after, control)
                assert j.files(p, after) == files
        assert fingerprint(spec) == stamp
        print("RU02a exits", len(stages), 2*len(stages), len(files), sum(map(len, files)), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    controls(exe)
    single(exe)
    complete_copy(lambda: multi(exe, prior))
    restart(exe)
    for level in (5, 6):
        complete_copy(lambda: stack(exe, level))

"""FC09j. An indexed mixed job reuses markers but never grants delivery."""
from collections import Counter
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from carve_thin import DRIVERS, LENGTH, NAMES, OPTIONS, fixture, picture, record
from discovery_index import detached, verify
from fsranges import fingerprint
from lvm import M, PE
from mdten import compare
from parity import encode
from restart import Job, compare as same_report, encoded, snapshot
from stack_support import inputs, placement
from thin_scope import observed
from thin_stack import address, coverage, restrict, write_pool
from trace_reads import IncompleteTrace, CALL, audit, complete_copy, records, trace
from xfsdevices import require_lab

FREE = ("--free-carves-only",)
SAVE = ("--save-index", "--report-only")


def run(job, plan):
    summary = job.call("run", plan)
    r = job.report(plan)
    assert r["summary"] == summary
    return r, job.files(plan, r)


def inspect(job, plan, image):
    with TemporaryDirectory(dir=job.root) as td:
        root = Path(td)
        path = job.root/(plan["id"]+".json")
        proc = trace(job.exe, root, path, plan["id"], [image])
        assert proc.returncode == 0, proc.stderr[:200]
        report = job.report(plan)
        assert report["summary"] == json.loads(proc.stdout)
        rows = list(records(root))
        size = image.stat().st_size
        audit(rows, [(0, size)], report["summary"]["read_bytes"], 1)
        calls = Counter(tuple(map(int, CALL.fullmatch(line).groups())) for line in rows)
        return report, job.files(plan, report), calls


def check_pass(a, b, size):
    # Every source request of the new job has an exact counterpart.
    # The difference covers a whole search pass, including boundary reads.
    assert not b-a
    extra = a-b
    spans = sorted((pos, pos+n) for n, pos, _ in extra.elements())
    end = total = 0
    for start, stop in spans:
        assert start <= end < stop
        total += stop-start
        end = stop
    assert end == size and total >= size
    return total, len(spans)


def flat(exe, prior, root, spec, image):
    for label, drivers, scope in (("free", DRIVERS, FREE), ("regular", DRIVERS, ()),
            ("live", DRIVERS, ("--include-live",)), ("auto", (*DRIVERS, "--driver", "ntfs"), ())):
        dest = root/label
        j = Job(exe, None, dest, spec, drivers)
        if prior:
            cli(prior, "plan", "--storage", j.spec, "--work", j.work, *drivers, *scope, *SAVE, fail=True)
        producer = j.plan(*scope, *SAVE)
        assert "+mixedindex/1" in producer["algorithm"] and "+fileindex/" not in producer["algorithm"]
        source, outputs, creation = inspect(j, producer, image)
        assert not outputs and not source.get("receipts") and not j.output(producer).exists()
        key = source["summary"]["index_id"]
        persisted = j.preserve(producer)
        for i, options in enumerate(((), ("--report-only",), ("--directory", "outside"),
                                    ("--match-sha256", digest(record("later"))),
                                    ("--match-sha256", digest(record("base"))))):
            direct = j.plan(*scope, *options)
            consume = j.plan(*scope, "--from-index", key, *options)
            fresh, first, original = inspect(j, direct, image)
            reused, after, actual = inspect(j, consume, image)
            verify(fresh, reused, key)
            assert first == after and reused["summary"]["reused_markers"] >= 4
            if i in (1, 2, 4):
                assert not after
            if i == 3:
                assert after == [record("later")]
            delta, count = check_pass(original, actual, LENGTH)
            a, b = fresh["summary"]["read_bytes"], reused["summary"]["read_bytes"]
            assert a-b == delta
            if i == 1:
                assert creation == original
            if i == 0:
                # Building an index during delivery must not trigger a
                # second read. A separate report has its own up-front cost.
                saved = j.plan(*scope, "--save-index")
                copy, content, accesses = inspect(j, saved, image)
                assert content == first and accesses == original
                same_report(copy, fresh)
                second = copy["summary"]["index_id"]
                export = j.plan(*scope, "--from-index", second)
                check, content, accesses = inspect(j, export, image)
                assert content == first and accesses == actual
                verify(fresh, check, second)
                cost = source["summary"]["read_bytes"]
                paid = cost//delta+1
                print("FC09j cost", label, cost, a, b, paid, flush=True)
            if prior:
                control = Job(prior, None, dest/("before"+str(i)), spec, drivers)
                plan = control.plan(*scope, *options)
                old, bodies, calls = inspect(control, plan, image)
                same_report(old, fresh)
                assert bodies == first and calls == original
            assert j.preserve(producer) == persisted
            print("FC09j flat", label, i, a, b, delta, count, len(after),
                  sum(map(len, after)), int(bool(prior)), flush=True)


def restart(exe, root, spec):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    # A validation checkpoint is emitted every 32 recognised headers.
    # Use more than one batch on a separate copy of the unmounted image.
    many = bytearray(Path(spec["members"][0]["path"]).read_bytes())
    extra = [picture("batch-"+str(i)) for i in range(33)]
    data = b"".join(extra)
    begin = 15*M
    assert not any(many[begin:begin+len(data)])
    many[begin:begin+len(data)] = data
    path = root/"batch"
    path.write_bytes(many)
    path.chmod(0o400)
    spec = dict(members=[dict(id="disk", path=str(path))], target="disk")
    initial = fingerprint(spec)
    control = Job(exe, worker, root/"control", spec, DRIVERS)
    before, _ = run(control, control.plan(*FREE, "--report-only"))
    direct, expected = run(control, control.plan(*OPTIONS))
    assert sorted(expected) == sorted(extra+[picture("old"), picture("unchanged"), record("later")])
    create = ("batch", "validation-batch", "probe", "filesystem-batch", "index-ready")
    consume = ("index-loaded", "validation-batch", "probe", "filesystem-batch",
               "validated", "published", "receipt", "done")
    for i, stage in enumerate(create+consume):
        job = Job(exe, worker, root/("stage-"+str(i)), spec, DRIVERS)
        p = job.plan(*FREE, *SAVE)
        if i < len(create):
            job.stop(p, stage)
            job.call("resume", p)
        else:
            job.call("run", p)
        same_report(job.report(p), before)
        job.call("resume", p)
        persistent = job.preserve(p)
        key = persistent[0]["summary"]["index_id"]
        q = job.plan(*OPTIONS, "--from-index", key)
        if i >= len(create):
            job.stop(q, stage)
            if stage in ("index-loaded", "validated", "published", "done"):
                detached(job, p, q)
        else:
            job.call("run", q)
        for _ in range(2):
            summary = job.call("resume", q)
            current = job.report(q)
            same_report(current, direct)
            assert job.files(q, current) == expected and summary["reused_index"] == key
            assert summary["reused_discovery_bytes"] == LENGTH
            assert job.preserve(p) == persistent
    assert fingerprint(spec) == initial
    print("FC09j exits", len(create), len(consume), len(expected), sum(map(len, expected)), flush=True)


def admission(exe, root, spec, image):
    j = Job(exe, None, root/"scope", spec, DRIVERS)
    p = j.plan(*FREE, *SAVE)
    source, _ = run(j, p)
    key = source["summary"]["index_id"]
    selected = ("--from-index", key)
    saved = j.preserve(p)
    for extra in (("--list-only",), ("--save-index",), ("--object", "12"),
                  ("--candidate", "gif-0000000000000000-0000000000000020")):
        cli(exe, "plan", "--storage", j.spec, "--work", j.work, *DRIVERS, *FREE, *selected, *extra, fail=True)

    def reject(*extra):
        q = j.plan(*selected, *extra)
        j.call("run", q, fail=True)
        assert not snapshot(j.out) and j.preserve(p) == saved

    reject()
    for flags in (("--max-record", "4096"), ("--max-expanded", "8192"), ("--max-candidates", "2"),
                  ("--include-live",), ("--read", f"1:{LENGTH-1}"), ("--gap", "512:37")):
        reject(*FREE, *flags)
    for drivers in (("--driver", "ext4"), ("--driver", "png"), DRIVERS[:4], (*DRIVERS, "--driver", "gif")):
        j.args = drivers
        reject(*(FREE if len(drivers) > 2 else ()))
    j.args = DRIVERS
    old = image.stat()
    original = image.read_bytes()
    try:
        image.chmod(0o600)
        image.write_bytes(original[:-1]+bytes([original[-1] ^ 1]))
        image.chmod(0o400)
        os.utime(image, ns=(old.st_atime_ns, old.st_mtime_ns))
        reject(*FREE)
    finally:
        image.chmod(0o600)
        image.write_bytes(original)
        image.chmod(0o400)
        os.utime(image, ns=(old.st_atime_ns, old.st_mtime_ns))
    print("FC09j admission", 4, 12, flush=True)


def records_check(exe, root, spec):
    j = Job(exe, None, root/"reopen", spec, DRIVERS)
    p = j.plan(*FREE, *SAVE)
    source, _ = run(j, p)
    q = j.plan(*FREE, "--from-index", source["summary"]["index_id"])
    accepted, files = run(j, q)
    out = snapshot(j.out)
    count = 0
    for job in (p, q):
        path = j.work/("job-"+job["id"])/"state.json"
        original = path.read_bytes()
        assert digest(encoded(json.loads(original)["body"])) == json.loads(original)["digest"]
        for what in ("position", "groups", "checked", "cursor", "scope", "owner", "driver", "seal",
                     "inventory", "version"):
            w = json.loads(original)
            b = w["body"]
            group = b["markers"]["groups"][0]
            if what == "position":
                group["headers"][0] += 1
            if what == "groups":
                b["markers"]["groups"].pop()
            if what == "checked":
                b["checked"] -= 1
            if what == "cursor":
                b["cursor"] -= 1
            if what == "scope":
                b["plan"]["request"]["read"]["length"] -= 1
            if what == "inventory":
                b["plan"]["request"]["drivers"] = ["ext4"]
            if what == "version":
                plan = b["plan"]
                plan["algorithm"] = plan["algorithm"].replace("+mixedindex/1", "+fileindex/1")
            if what == "owner":
                b["report"]["filesystems"].clear()
            if what == "driver":
                b["report"]["filesystems"][0]["driver"]["version"] = "0"
            if what == "seal":
                field = "index_id" if job is p else "reused_index"
                value = b["report"]["summary"][field]
                b["report"]["summary"][field] = value[:65]+"1"*64
            w["digest"] = digest(encoded(b))
            altered = encoded(w)
            assert altered != original
            path.write_bytes(altered)
            for flags in ((), ("--stats",)):
                cli(exe, "query", "--work", j.work, "--job", job["id"], *flags, fail=True)
            j.call("resume", q, fail=True)
            assert path.read_bytes() == altered and snapshot(j.out) == out
            path.write_bytes(original)
            count += 1
        j.call("resume", q)
        same_report(j.report(q), accepted)
    assert snapshot(j.out) == out
    print("FC09j records", count, len(files), sum(map(len, files)), flush=True)


def traced(job, plan, limits):
    with TemporaryDirectory(dir=job.root) as td:
        folder = Path(td)
        proc = trace(job.exe, folder, job.root/(plan["id"]+".json"), plan["id"], list(limits))
        assert proc.returncode == 0, proc.stderr[:190]
        report = job.report(plan)
        size, calls, detached = observed(folder, limits)
        assert report["summary"] == json.loads(proc.stdout)
        assert size == report["summary"]["read_bytes"] and calls > 0
        if detached:
            raise IncompleteTrace
        return report, job.files(plan, report)


def different_volume(j, limits, spec, index):
    original = j.spec.read_bytes()
    other = json.loads(original)
    assert other == json.loads(json.dumps(spec, default=str))
    name = other["views"][0]["lvm"]["lv"]
    other["views"][0]["lvm"]["lv"] = "prior" if name != "prior" else "later"
    j.spec.write_text(json.dumps(other))
    wrong = j.plan(*OPTIONS, "--from-index", index)
    j.spec.write_bytes(original)
    with TemporaryDirectory(dir=j.root) as td:
        folder = Path(td)
        result = trace(j.exe, folder, j.root/(wrong["id"]+".json"), wrong["id"], list(limits))
        assert result.returncode == 1, result.stderr[:164]
        summary = json.loads(result.stdout)
        assert summary["stop_code"] == "identity_mismatch" and summary["stop_phase"] == "index_scope"
        assert not summary.get("written") and not summary.get("delivered") and not summary.get("reused_index")
        total, calls, detached = observed(folder, limits)
        if detached:
            raise IncompleteTrace
        assert total == calls == 0 and not j.output(wrong).exists()
        assert j.report(wrong)["summary"] == summary


def array_case(exe, root, views, pool, blocks, level, layout, unit, name, mode, bitmap):
    tables, roots, _, disk = pool
    device = NAMES.index(name)+1
    table = tables[device]
    pos = bitmap+7 if mode == "map" else 27*M+PE+101
    _, slot, p, q, off, _ = placement(level, layout, unit, address(table, pos))
    absent = (slot,) if level == 5 else (slot, p)
    parity = p if level == 5 else q
    faults = {} if mode == "whole" else {f"leaf{parity}": [(off, 73)]}
    losses, rebuilt, zero = coverage(0, LENGTH, table, level, layout, unit, absent, faults)
    assert rebuilt and zero and losses == ([] if mode == "whole" else [(pos, pos+73)])
    spec, limits = inputs(root, blocks, len(disk), name, LENGTH, level, layout, unit, absent, faults)
    assert restrict(spec, limits, tables, table)
    before = fingerprint(spec)
    j = Job(exe, None, root/"index", spec, DRIVERS)
    source = j.plan(*FREE, *SAVE)
    r, output = traced(j, source, limits)
    assert not output and not r.get("receipts") and not j.output(source).exists()
    key = r["summary"]["index_id"]
    keep = j.preserve(source)
    different_volume(j, limits, spec, key)
    direct = j.plan(*OPTIONS)
    fresh, pieces = traced(j, direct, limits)
    cached = j.plan(*OPTIONS, "--from-index", key)
    reopened, used = traced(j, cached, limits)
    same_report(reopened, fresh)
    assert pieces == used
    for item in (r, fresh, reopened):
        proof, = item["lvm_assemblies"]
        assert proof["lv"] == name and proof["thin"]["device_root"] == roots[device]
        compare(j.root, item, views[name], losses, rebuilt=rebuilt, zero=zero)
    summary = reopened["summary"]
    assert summary["reused_index"] == key and summary["reused_discovery_bytes"] == LENGTH
    assert summary["reused_markers"] >= 4
    old, new = fresh["summary"]["read_bytes"], summary["read_bytes"]
    assert old > new > 0
    want = []
    if mode != "map":
        want.append(picture("unchanged"))
        if name == "later":
            want.append(picture("old"))
        body = record(name)
        if mode == "whole":
            want.append(body)
        else:
            gap = pos-(27*M-2)
            want.extend((body[:gap], body[gap+73:]))
    assert sorted(used) == sorted(want)
    assert j.preserve(source) == keep and fingerprint(spec) == before
    print("FC09j array", level, name, mode, len(used), sum(map(len, used)), old, new,
          summary["reused_discovery_bytes"], flush=True)


def arrays(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        views, _, bitmap, _ = fixture(root)
        pool = write_pool(root, [views[n] for n in NAMES], True)
        for level, layout, chunk in ((5, 2, 16384), (6, 3, 8192)):
            blocks = encode(pool[-1], level, layout, level-2, chunk)
            for name in NAMES:
                for mode in ("whole", "lost", "map"):
                    def run_once():
                        with TemporaryDirectory(dir=root) as folder:
                            array_case(exe, Path(folder), views, pool, blocks, level, layout,
                                       chunk, name, mode, bitmap)
                    complete_copy(run_once)


def empty(exe):
    # Even a source with no matches must recheck coverage, gaps and
    # unmatched probes, and must not invent a delivery on resume.
    with TemporaryDirectory() as td:
        root = Path(td)
        for i, gaps in enumerate(([], [{"offset": M-13, "length": 73}])):
            path = root/f"blank{i}"
            path.write_bytes(bytes(2*M))
            path.chmod(0o400)
            spec = dict(members=[dict(id="disk", path=str(path), gaps=gaps)], target="disk")
            before = fingerprint(spec)
            j = Job(exe, None, root/str(i), spec, DRIVERS)
            p = j.plan(*FREE, *SAVE)
            producer, _ = run(j, p)
            base, _ = run(j, j.plan(*FREE))
            idx = producer["summary"]["index_id"]
            plan = j.plan(*FREE, "--from-index", idx)
            current, files = run(j, plan)
            verify(base, current, idx)
            assert current["summary"].get("reused_markers", 0) == 0
            assert not current.get("candidates") and not files
            j.call("resume", plan)
            same_report(j.report(plan), current)
            assert fingerprint(spec) == before
        print("FC09j empty", 2, flush=True)


def standalone(exe, prior):
    with TemporaryDirectory() as td:
        root = Path(td)
        views, _, _, _ = fixture(root)
        image = root/"source"
        image.write_bytes(views["later"])
        image.chmod(0o400)
        spec = dict(members=[dict(id="disk", path=str(image))], target="disk")
        before = fingerprint(spec)
        complete_copy(lambda: mixed_copy(exe, prior, root, spec, image))
        records_check(exe, root, spec)
        restart(exe, root, spec)
        # Only this separate disposable copy is changed by the test.
        copy = root/"alternate"
        copy.write_bytes(views["later"])
        copy.chmod(0o400)
        other = dict(members=[dict(id="disk", path=str(copy))], target="disk")
        admission(exe, root, other, copy)
        assert image.read_bytes() == views["later"] and fingerprint(spec) == before


def mixed_copy(exe, prior, root, spec, image):
    with TemporaryDirectory(dir=root) as temp:
        flat(exe, prior, Path(temp), spec, image)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    empty(exe)
    arrays(exe)
    standalone(exe, prior)

"""FC09k. Select a delivery from sealed markers without losing context."""
import json
import os
from pathlib import Path
from struct import pack_into
import sys
from tempfile import TemporaryDirectory
from zlib import crc32

from acceptance import cli, digest, record as small
from carve_thin import DRIVERS, LENGTH, NAMES, OPTIONS, fixture, picture, record
from discovery_index import detached
from fsranges import fingerprint
from lvm import M, PE
from mixed_index import FREE, SAVE, run, traced
from parity import encode
from preview import Pair
from queryreports import BODY, GZIP, LUCENE, lines, output
from restart import Job, compare, encoded, snapshot
from samples import ALLOW, extract, sample, stats
from stack_support import inputs, placement
from thin_stack import address, restrict, write_pool
from trace_reads import complete_copy
from trimcopies import check_files
from xfsdevices import require_lab


def flags(key, ids):
    return ("--from-index", key, *(v for name in ids for v in ("--candidate", name)))


def check(exe, job, plan, report, ids, key):
    q = plan["request"]
    s = report["summary"]
    assert "+index-selection/1" in plan["algorithm"]
    assert q["candidate_ids"] == sorted(ids) and s["reused_index"] == key
    assert s["reused_discovery_bytes"] == s["scanned"]
    ref = ("--work", job.work, "--job", plan["id"])
    header, rows = lines(output(exe, "query", *ref, "--jsonl", "--limit", 128))
    counts = cli(exe, "query", *ref, "--stats")
    assert header["stats"] == counts
    excluded = len(rows)-len(ids)
    assert len(rows) == len(report["candidates"]) == s["candidates"]
    assert excluded == counts.get("selection_excluded", 0) == s.get("selection_excluded", 0)
    assert excluded == sum(d.get("selection_excluded", 0) for d in counts["by_driver"].values())
    for x, row in zip(report["candidates"], rows):
        assert x["id"] == row["candidate_id"]
        outside = x["id"] not in ids
        assert outside == x.get("selection_excluded", False) == row.get("selection_excluded", False)
        if outside:
            assert not x.get("stream") and not row["receipts"] and not row["written"]
    for group in ("receipts", "trimmed"):
        assert all(r["candidate_id"] in ids for r in report.get(group) or [])


def pure(exe, prior):
    # Identical bodies at two offsets are distinct selections.
    nested = bytearray(small())
    nested[123:123+len(BODY)] = BODY
    pack_into(">Q", nested, len(nested)-8, crc32(nested[:-8]))
    image = BODY+bytes(6000)+nested+bytes(4096)+BODY
    drivers = (*GZIP, *LUCENE)
    with TemporaryDirectory() as td:
        job = Pair(exe, Path(td), image)
        p = job.plan(*drivers, *SAVE)
        source = job.run(p)
        assert len(source["candidates"]) == 4
        key = source["summary"]["index_id"]
        gzip = sorted((x["region"]["offset"], x["id"]) for x in source["candidates"] if x["driver"] == "gzip")
        (start, left), (at, inside), (last, right) = gzip
        assert (start, at, last) == (0, len(BODY)+6123, len(image)-len(BODY))
        outer, = [x["id"] for x in source["candidates"] if x["driver"] == "lucene"]
        if prior:
            cli(prior, "plan", "--source", job.src, "--work", job.work, *drivers,
                *flags(key, [right]), "--report-only", fail=True)
        limited = ("--allow-partial", "--copy-to-limit", "--max-write", "13")
        cases = (
            ("last", [right], ("--allow-partial",), [BODY]),
            ("both", [right, left], ("--allow-partial", "--jobs", "3"), [BODY, BODY]),
            ("inside", [inside], (), [BODY]),
            ("outer", [inside], ("--outer-only",), []),
            ("pair", [inside, outer], ("--outer-only",), [bytes(nested)]),
            ("same", [left], ("--match-sha256", digest(BODY)), [BODY]),
            ("other", [right], ("--match-sha256", digest(nested)), []),
            ("limited", [right], limited, [BODY[:13]]),
            ("all", [inside, right, outer, left], (), [BODY]*3+[bytes(nested)]),
        )
        plans = {}
        for label, ids, opts, expected in cases:
            plan = job.plan(*drivers, *flags(key, ids), *opts)
            assert plan == job.plan(*drivers, *flags(key, sorted(ids)), *opts)
            r = job.run(plan)
            check(exe, job, plan, r, ids, key)
            compare(job.run(plan, "resume"), r)
            folder = job.target/("job-"+plan["id"])
            parts = [(folder/x["file"]).read_bytes() for x in r.get("receipts") or []]
            assert sorted(parts) == sorted(expected) and len(snapshot(folder)) == len(expected)
            assert [digest(b) for b in parts] == [x["sha256"] for x in r.get("receipts") or []]
            plans[label] = plan
            if label == "last":
                assert r["receipts"][0]["candidate_id"] == right
            if label == "outer":
                assert next(x for x in r["candidates"] if x["id"] == inside)["nested_report_only"]
            if label == "same":
                assert r["summary"]["digest_matches"] == 1
            if label == "other":
                assert r["summary"]["unmatched_sha256"] == [digest(nested)]
            if label == "limited":
                assert r["receipts"][0]["limited_from"] == len(BODY)
            print("FC09k pure", label, len(ids), len(parts), sum(map(len, parts)), flush=True)
        cli(exe, "query", *job.ref(plans["last"]), "--compare", plans["both"]["id"], fail=True)
        diff = cli(exe, "query", *job.ref(plans["last"]), "--compare", plans["limited"]["id"])
        assert diff["counts"]
        trim = job.plan(*drivers, *flags(key, [right]), "--trim")
        clipped = job.run(trim)
        check(exe, job, trim, clipped, [right], key)
        assert check_files(job.target/("job-"+trim["id"]), clipped) == ([BODY], [BODY.strip(bytes(1))])
        compare(job.run(trim, "resume"), clipped)
        print("FC09k trim", len(BODY), clipped["summary"]["trim_written"], flush=True)
        review = job.plan(*drivers, *flags(key, [right]), "--report-only", ALLOW, 33)
        report = job.run(review)
        check(exe, job, review, report, [right], key)
        assert report["summary"]["preview"]["bytes"] == len(BODY)
        old = stats(job, review)
        for item in (left, inside, outer):
            sample(job, review, old["snapshot"], [right+"@0:3", item+"@0:9"], fail=True)
            assert stats(job, review) == old
        assert extract(sample(job, review, old["snapshot"], [right+"@0:11"])) == [BODY[:11]]
        assert not (job.target/("job-"+review["id"])).exists()

        # Planning rejects non-canonical forms. A syntactically valid,
        # unreviewed range invalidates the whole delivery, even in a batch.
        invalid = [
            ("--candidate", right), ("--save-index", "--candidate", left),
            flags(key, [left, left]), (*flags(key, [right]), "--object", "3"),
            flags(key, [right.upper()]), flags(key, [right+"-f"]), flags(key, ["png"+right[4:]]),
            flags(key, ["gzip-0000000000000001-0000000000000001"]),
            flags(key, ["gzip-0000000000123456-000000000000000a"]),
            flags(key, ["gzip-0000000000000000-8000000000000000"]),
            flags(key, ["gzip-+000000000000001-000000000000003b"]),
            flags(key, ["gzip-0000000000000000-0000000000000001-"+"B"*64]),
        ]
        for opts in invalid:
            job.plan(*drivers, *opts, fail=True)
        old = snapshot(job.target)
        for name in ("gzip-0000000000000001-000000000000001e", right+"-"+"b"*64):
            bad = job.plan(*drivers, *flags(key, [left, name]), "--jobs", 3)
            job.run(bad, fail=True)
            assert snapshot(job.target) == old
        assert job.src.read_bytes() == image
        print("FC09k admission", len(invalid), 2, 3, 11, flush=True)


def mixed(exe, prior, root, views):
    for label, name, scope in (("live", "prior", ("--include-live",)), ("free", "prior", FREE),
                               ("deleted", "later", FREE)):
        image = root/(label+".img")
        image.write_bytes(views[name])
        image.chmod(0o400)
        spec = dict(members=[dict(id="disk", path=str(image))], target="disk")
        stamp = fingerprint(spec)
        j = Job(exe, None, root/label, spec, DRIVERS)
        p = j.plan(*scope, *SAVE)
        source, _ = run(j, p)
        seal = j.preserve(p)
        key = source["summary"]["index_id"]
        png = sorted((x["region"]["offset"], x["id"]) for x in source["candidates"] if x["driver"] == "png")
        (_, related), (_, plain) = png
        doc, = [x["id"] for x in source["candidates"] if x["driver"] == "lucene"]
        files = [x["id"] for x in source["candidates"] if x["driver"] == "ext4"]
        if label == "free":
            assert not files
        else:
            assert len(files) == 1
        if prior:
            cli(prior, "plan", "--storage", j.spec, "--work", j.work, "--output", j.out,
                *DRIVERS, *scope, *flags(key, [plain]), fail=True)
        regular, all_bytes = run(j, j.plan(*scope, "--from-index", key))
        cases = [
            ("unrelated", [plain], (), [picture("unchanged")]),
            ("scope", [plain], ("--directory", "outside"), []),
            ("shared", [related], (), []),
            ("several", [plain, doc], ("--jobs", 3), [picture("unchanged"), record(name)]),
            ("other", [plain], ("--match-sha256", digest(record(name))), []),
            ("digest", [doc], ("--match-sha256", digest(record(name))), [record(name)]),
        ]
        if files:
            cases.extend([
                ("named", files, ("--portable-names",), [picture("old")]),
                ("body", files, ("--check-stream", "png"), [picture("old")]),
                ("omit", [plain], ("--check-stream", "png"), [picture("unchanged")]),
                ("joint", [related, *files], ("--jobs", 4), [picture("old")]),
                ("folder", files, ("--directory", "outside"), []),
            ])
        for case, ids, opts, expected in cases:
            q = j.plan(*scope, *flags(key, ids), *opts)
            result, delivered = run(j, q)
            assert sorted(delivered) == sorted(expected), (label, case)
            check(exe, j, q, result, ids, key)
            if case in ("unrelated", "shared", "joint", "several", "named"):
                for x, original in zip(result["candidates"], regular["candidates"]):
                    assert {k: v for k, v in x.items() if k != "selection_excluded"} == original
            if case in ("body", "omit"):
                assert result["summary"].get("streams_checked", 0) == (case == "body")
            if case == "shared":
                hit, = [x for x in result["candidates"] if x["id"] == related]
                if label == "live":
                    assert hit["correlation"]["deliver_via"] == files[0]
                else:
                    assert hit["disposition"] == "withheld"
            if case == "joint":
                assert [x["candidate_id"] for x in result["receipts"]] == files
            j.call("resume", q)
            compare(j.report(q), result)
            assert j.preserve(p) == seal and fingerprint(spec) == stamp
            print("FC09k mixed", label, case, len(ids), len(delivered), sum(map(len, delivered)),
                  len(all_bytes), sum(map(len, all_bytes)), result["summary"]["selection_excluded"], flush=True)
        if label == "deleted":
            records(exe, j, key, plain, doc)


def records(exe, j, key, plain, doc):
    q = j.plan(*FREE, *flags(key, [plain]), "--jobs", 3)
    good, parts = run(j, q)
    assert parts == [picture("unchanged")]
    state = j.work/("job-"+q["id"])/"state.json"
    original, out = state.read_bytes(), snapshot(j.out)
    assert digest(encoded(json.loads(original)["body"])) == json.loads(original)["digest"]
    variants = ("flag", "missing", "number", "selector", "version", "owner", "offset", "receipt",
                "end", "order", "duplicate", "extra")
    for what in variants:
        record = json.loads(original)
        body = record["body"]
        r = body["report"]
        selection = body["plan"]["request"]["candidate_ids"]
        target, = [x for x in r["candidates"] if x["id"] == plain]
        other, = [x for x in r["candidates"] if x["id"] == doc]
        if what == "flag":
            target["selection_excluded"] = True
        if what == "missing":
            del other["selection_excluded"]
        if what == "number":
            r["summary"]["selection_excluded"] -= 1
        if what == "selector":
            selection[0] = doc
        if what == "version":
            body["plan"]["algorithm"] = body["plan"]["algorithm"].replace("+index-selection/1", "+selection/1")
        if what == "owner":
            target["storage_version"] = "a"*64
        if what == "offset":
            target["region"]["offset"] += 1
        if what == "receipt":
            r["receipts"][0]["candidate_id"] = doc
        if what == "end":
            target["region"]["length"] -= 1
        if what == "order":
            selection.append(doc)
        if what == "duplicate":
            other["id"] = plain
        if what == "extra":
            r["summary"]["unmatched"] = [doc]
        record["digest"] = digest(encoded(body))
        change = encoded(record)
        assert original != change
        state.write_bytes(change)
        for opt in ((), ("--stats",)):
            cli(exe, "query", "--work", j.work, "--job", q["id"], *opt, fail=True)
        j.call("resume", q, fail=True)
        assert state.read_bytes() == change and snapshot(j.out) == out
        state.write_bytes(original)
    j.call("resume", q)
    compare(j.report(q), good)
    assert snapshot(j.out) == out
    print("FC09k records", len(variants), flush=True)


def exits(exe, root, views):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    path = root/"batch"
    buf = bytearray(views["later"])
    items = b"".join(picture("batch-"+str(i)) for i in range(38))
    lo = 14*M
    assert not any(buf[lo:lo+len(items)])
    buf[lo:lo+len(items)] = items
    path.write_bytes(buf)
    path.chmod(0o400)
    spec = dict(members=[dict(id="disk", path=str(path))], target="disk")
    initial = fingerprint(spec)

    def setup(name):
        j = Job(exe, worker, root/name, spec, DRIVERS)
        p = j.plan(*FREE, *SAVE)
        source, _ = run(j, p)
        key = source["summary"]["index_id"]
        chosen = [x["id"] for x in source["candidates"] if x["driver"] in ("ext4", "lucene")
                  or x["driver"] == "png" and x["region"]["offset"] in (lo, lo+37*len(picture("batch-0")))]
        assert len(chosen) == 4
        q = j.plan(*OPTIONS, *flags(key, chosen))
        return j, p, q, chosen, key

    j, _, plan, ids, key = setup("control")
    control, parts = run(j, plan)
    assert sorted(parts) == sorted([picture("old"), record("later"), picture("batch-0"), picture("batch-37")])
    check(exe, j, plan, control, ids, key)
    stages = ("created", "index-loaded", "validation-batch", "probe", "filesystem-batch",
              "validated", "published", "receipt", "done")
    for stage in stages:
        j, p, q, chosen, key = setup(stage)
        assert chosen == ids
        source = j.preserve(p)
        j.stop(q, stage)
        if stage in ("index-loaded", "validation-batch", "validated", "published", "done"):
            detached(j, p, q)
        for _ in range(2):
            j.call("resume", q)
            r = j.report(q)
            compare(r, control)
            check(exe, j, q, r, ids, key)
            assert j.files(q, r) == parts and j.preserve(p) == source
    assert fingerprint(spec) == initial
    print("FC09k exits", len(stages), len(control["candidates"]), len(parts), sum(map(len, parts)), flush=True)


def stacks(exe, root, views):
    pool = write_pool(root, [views[n] for n in NAMES], True)
    tables, roots, _, disk = pool
    pos = 27*M+PE+101
    for level, layout, chunk in ((5, 2, 16384), (6, 3, 8192)):
        blocks = encode(disk, level, layout, level-2, chunk)
        for lost in (False, True):
            def suite():
                with TemporaryDirectory(dir=root) as d:
                    directory = Path(d)
                    runs = []
                    for device, name in enumerate(NAMES, 1):
                        folder = directory/name
                        folder.mkdir()
                        table = tables[device]
                        _, slot, p, q, off, _ = placement(level, layout, chunk, address(table, pos))
                        absent = (slot,) if level == 5 else (slot, p)
                        parity = p if level == 5 else q
                        faults = {f"leaf{parity}": [(off, 73)]} if lost else {}
                        spec, limits = inputs(folder, blocks, len(disk), name, LENGTH, level,
                                              layout, chunk, absent, faults)
                        assert restrict(spec, limits, tables, table)
                        before = fingerprint(spec)
                        j = Job(exe, None, folder/"index", spec, DRIVERS)
                        source = j.plan(*FREE, *SAVE)
                        r, output = traced(j, source, limits)
                        assert not output and r["lvm_assemblies"][0]["thin"]["device_root"] == roots[device]
                        key = r["summary"]["index_id"]
                        item, = [x for x in r["candidates"] if x["driver"] == "lucene"]
                        token = item["id"]
                        assert token.endswith("-"+item["storage_version"])
                        runs.append((name, spec, before, j, source, key, token, limits))
                    assert len({r[6].rsplit("-", 1)[0] for r in runs}) == 1
                    assert len({r[6] for r in runs}) == len(runs)
                    totals = []
                    for i, (name, spec, before, j, source, key, token, limits) in enumerate(runs):
                        seal = j.preserve(source)
                        foreign = runs[i-1][6]
                        for bad in (foreign, token.rsplit("-", 1)[0]):
                            wrong = j.plan(*OPTIONS, *flags(key, [bad]))
                            j.call("run", wrong, fail=True)
                            assert not snapshot(j.out)
                        plan = j.plan(*OPTIONS, *flags(key, [token]))
                        r, parts = traced(j, plan, limits)
                        check(exe, j, plan, r, [token], key)
                        body = record(name)
                        gap = pos-(27*M-2)
                        want = [body[:gap], body[gap+73:]] if lost else [body]
                        assert parts == want and j.preserve(source) == seal
                        assert fingerprint(spec) == before
                        totals.append((name, len(parts), sum(map(len, parts)), r["summary"]["read_bytes"]))
                    for row in totals:
                        print("FC09k stack", level, int(lost), *row, 2, flush=True)
            complete_copy(suite)

if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    pure(exe, prior)
    with TemporaryDirectory() as td:
        root = Path(td)
        views, _, _, _ = fixture(root)
        mixed(exe, prior, root, views)
        exits(exe, root, views)
        stacks(exe, root, views)

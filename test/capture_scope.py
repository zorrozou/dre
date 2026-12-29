"""IO02c. Measure refusal of a conflicting physical acquisition before reads."""
from collections import Counter
from copy import deepcopy
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from capture import authorized, proof, recorded, VERIFY
from fsranges import fingerprint
from index_volume import traced
from memberchecks import image
from restart import Job, encoded
from source_rate import fixture, SEARCH
from storage import striped
from trace_reads import complete_copy
from xfsdevices import require_lab


def wrong(job, plan, root, limits, early):
    status, summary, calls = traced(job, plan, root, limits)
    assert status == 1 and not summary["written"] and not summary["delivered"]
    assert not job.output(plan).exists() and not summary.get("reused_index")
    if not early:
        assert summary["read_bytes"] > 0 and calls > 0
        return summary["read_bytes"], calls
    assert summary["status"] == "blocked" and summary["stop_code"] == "identity_mismatch"
    assert summary["stop_phase"] == "index_scope" and not summary.get("stop_save_failed")
    assert summary["read_bytes"] == summary["scanned"] == calls == 0
    assert summary["unscanned"] == plan["request"]["read"]["length"]
    saved = job.preserve(plan)
    report = saved[0]
    for field in ("capture_matches", "verified_members", "candidates", "receipts", "filesystems",
                  "assemblies", "lvm_assemblies"):
        assert not report.get(field)
    assert cli(job.exe, "query", "--work", job.work, "--job", plan["id"], "--summary") == summary
    assert traced(job, plan, root/"again", limits, "resume") == (status, summary, calls)
    assert saved == job.preserve(plan)
    return 0, 0


def observe(exe, root, raw, args, base, expected, old):
    root.mkdir()
    limits = authorized(raw)
    marked = recorded(raw)
    job = Job(exe, None, root/"job", raw, args)
    def make(spec, *options):
        job.spec.write_text(json.dumps(spec))
        checks = (VERIFY,) if "capture" in spec["members"][0] else ()
        return job.plan(*checks, *options)

    a = make(marked, base, "--save-index")
    key = job.call("run", a)["index_id"]
    saved = job.preserve(a)
    assert saved[0]["capture_matches"] == proof(marked)
    b = make(raw, base, "--save-index")
    plain = job.call("run", b)["index_id"]
    unsigned = job.preserve(b)
    other = recorded(raw, "different")
    renamed = deepcopy(marked)
    renamed["members"][0]["capture"]["source"] = "another"
    # Extend only the physical window by one byte on the left. The
    # logical slice still points to the same payload and all digests
    # below are calculated independently on the new windows.
    wide = deepcopy(raw)
    disk = wide["members"][0]
    disk["read"]["offset"] -= 1
    disk["read"]["length"] += 1
    edge, = (v for v in wide["views"] if v["inputs"] == [disk["id"]])
    edge["offset"] += 1
    expanded = recorded(wide)
    conflicts = {}
    for tag, current, old_key in (("batch", other, key), ("source", renamed, key),
                                  ("omitted", raw, key), ("added", marked, plain),
                                  ("wider", expanded, key)):
        candidate = make(current, "--from-index", old_key)
        conflicts[tag] = wrong(job, candidate, root/tag, authorized(current), not old)
    if not old:
        # A declared digest disagreement is sufficient to block reuse
        # without asserting that either manifest matches current bytes.
        altered = deepcopy(marked)
        altered["members"][0]["capture"]["sha256"] = "0"*64
        p = make(altered, "--from-index", key)
        assert wrong(job, p, root/"digest", limits, True) == (0, 0)
    # Even when a conflict is obvious, do not make the early decision
    # on an unverified hint, another key, or a changed producer record.
    controls = {}
    stale = key[:-1]+("1" if key[-1] == "0" else "0")
    p = make(other, "--from-index", stale)
    controls["seal"] = wrong(job, p, root/"seal", limits, False)
    record = job.work/("job-"+a["id"])/"state.json"
    original = record.read_bytes()
    data = json.loads(original)
    assert data["digest"] == digest(encoded(data["body"]))
    data["body"]["source_digest"] = "b"*64
    data["digest"] = digest(encoded(data["body"]))
    try:
        record.write_bytes(encoded(data))
        p = make(recorded(raw, "fourth"), "--from-index", key)
        controls["record"] = wrong(job, p, root/"record", limits, False)
    finally:
        record.write_bytes(original)
    # Reordering input records and case of hex digits normalize to the
    # same plan. This still has to read the source, verify, and deliver.
    compatible = deepcopy(marked)
    compatible["members"].reverse()
    for member in compatible["members"]:
        row = member["capture"]
        row["sha256"] = row["sha256"].upper()
    for tag, spec, old_key in (("bound", compatible, key), ("plain", raw, plain)):
        p = make(spec, "--from-index", old_key)
        status, summary, calls = traced(job, p, root/tag, limits)
        assert status == 0 and summary["reused_index"] == old_key and calls > 0
        r = job.report(p)
        assert Counter(job.files(p, r)) == Counter(expected), (tag, summary)
        assert r.get("capture_matches") == (proof(marked) if tag == "bound" else None)
        controls[tag] = summary["read_bytes"], calls
    if args == SEARCH:
        # Explicitly refreshing markers from a different acquisition
        # remains possible. It includes a complete new fingerprint.
        listing = make(marked, base, "--save-index", "--track-batches")
        old_key = job.call("run", listing)["index_id"]
        before = job.preserve(listing)
        for mode, options in (("refresh", ()), ("combined", ("--scan-with-hash",))):
            p = make(other, "--refresh-index", old_key, *options)
            status, summary, calls = traced(job, p, root/mode, limits)
            assert status == 0 and calls > 0 and summary["index_id"] != old_key
            assert summary["index_refresh"] == dict(source_index=old_key, reused_regions=1,
                rescanned_regions=0, reused_bytes=p["request"]["read"]["length"], rescanned_bytes=0)
            assert summary["read_bytes"] >= p["request"]["read"]["length"]+sum(
                x["read"]["length"] for x in other["members"])
            r = job.report(p)
            assert r["capture_matches"] == proof(other) and Counter(job.files(p, r)) == Counter(expected)
            assert job.preserve(listing) == before
            controls[mode] = summary["read_bytes"], calls
    assert job.preserve(a) == saved and job.preserve(b) == unsigned
    assert controls["bound"][0]-controls["plain"][0] == sum(x["read"]["length"] for x in marked["members"])
    return conflicts, controls


def trial(exe, prior, mode):
    with TemporaryDirectory() as td:
        root = Path(td)
        if mode == "carving":
            raw, expected = fixture()
            args = SEARCH
        else:
            raw, body = image(root)
            expected = [body]
            args = ("--driver", "ext4")
            if mode == "mixed":
                args += ("--driver", "lucene")
        base = "--list-only" if mode == "fs" else "--report-only"
        spec = striped(root, raw, 64 << 10, 2)
        stamp = fingerprint(spec)
        latest, controls = observe(exe, root/"current", spec, args, base, expected, False)
        assert all(x == (0, 0) for x in latest.values())
        if prior:
            earlier, same = observe(prior, root/"previous", spec, args, base, expected, True)
            assert earlier.keys() == latest.keys() and same == controls, (same, controls)
            assert all(n > 0 and calls > 0 for n, calls in earlier.values())
            cost = sum(n for n, _ in earlier.values())
            calls = sum(k for _, k in earlier.values())
            print("capture-pair", mode, cost, calls, 0, 0, flush=True)
        assert fingerprint(spec) == stamp
        print("IO02c", mode, len(latest)+1, "reads", 0, "controls", len(controls),
              "files", len(expected), "bytes", sum(map(len, expected)), flush=True)


if __name__ == "__main__":
    require_lab()
    bins = [Path(path).resolve() for path in sys.argv[1:]]
    for mode in ("fs", "carving", "mixed"):
        complete_copy(lambda: trial(bins[0], bins[1] if len(bins)>1 else None, mode))

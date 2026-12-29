"""MP01g. External physical member checks before assembly on lab files."""
from collections import Counter
from copy import deepcopy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from fsranges import fingerprint
from restart import Job, compare, encoded, snapshot
from source_rate import fixture, LIMITS, observed, SEARCH, striped_inputs
from trace_files import separate
from trace_reads import audit, complete_copy, IncompleteTrace, records, trace_command
from xfsdevices import require_lab

VERIFY = "--verify-capture"


def recorded(spec, batch="trial-03"):
    out = deepcopy(spec)
    for member in out["members"]:
        path = Path(member["path"])
        w = member["read"]
        with path.open("rb") as f:
            f.seek(w["offset"])
            data = f.read(w["length"])
        assert len(data) == w["length"]
        member["capture"] = dict(source="original."+member["id"], batch=batch, sha256=digest(data))
    return out


def authorized(spec):
    result = {}
    for m in spec["members"]:
        w = m["read"]
        result[Path(m["path"])] = [(w["offset"], w["offset"]+w["length"])]
    return result


def proof(spec):
    return [dict(member=m["id"], read=m["read"], **m["capture"])
            for m in sorted(spec["members"], key=lambda m: m["id"])]


def refused(j, p, limits, order, command="run"):
    # All opened sources are ordinary private images. A failure here must
    # precede not only export but even the first read by an upper layer.
    with TemporaryDirectory(dir=j.root) as td:
        root = Path(td)
        path = j.root/(p["id"]+".json")
        proc = trace_command(root, list(limits), [j.exe, command, "--plan", path, "--approve", p["id"]])
        assert proc.returncode == 1, proc.stderr[:200]
        by, detached = separate(records(root), list(limits))
        if detached:
            raise IncompleteTrace
        for src, windows in limits.items():
            group = by[src]
            if src.name not in order:
                assert not group
            else:
                size = sum(b-a for a, b in windows)
                audit(group, windows, size, 1)
        if command == "run":
            assert not j.output(p).exists()
            assert not (j.work/("job-"+p["id"])/"state.json").exists()


def plans(j, spec, cost, limits):
    errors = []
    def negative(graph, *opts):
        j.spec.write_text(json.dumps(graph))
        cmd = [j.exe, "plan", "--storage", j.spec, "--work", j.work, "--output", j.out, *j.args, *opts]
        with TemporaryDirectory(dir=j.root) as td:
            root = Path(td)
            result = trace_command(root, list(limits), list(map(str, cmd)))
            assert result.returncode != 0 and not result.stdout
            by, detached = separate(records(root), list(limits))
            if detached:
                raise IncompleteTrace
            assert not any(by.values())
        errors.append(True)
    negative(spec)
    negative(spec, VERIFY, "--gap", "37:1")
    negative(spec, VERIFY, "--max-read", cost-1)
    for i in range(12):
        updated = deepcopy(spec)
        a, b = updated["members"]
        pin = a["capture"]
        if i == 0:
            del b["capture"]
        elif i == 1:
            del a["capture"]
            del b["capture"]
        elif i == 2:
            pin["source"] = b["capture"]["source"]
        elif i == 3:
            pin["batch"] = "trial-04"
        elif i == 4:
            pin["sha256"] = "1"*63
        elif i == 5:
            pin["sha256"] = "z"*64
        elif i == 6:
            pin["source"] = ""
        elif i == 7:
            pin["batch"] = "b"*65
        elif i == 8:
            pin["batch"] = b["capture"]["batch"] = "two words"
        elif i == 9:
            a["gaps"] = [dict(offset=a["read"]["offset"], length=1)]
        elif i == 10:
            del b["read"]
        else:
            b["read"]["length"] = 0
        negative(updated, VERIFY)
    j.spec.write_text(json.dumps(spec))
    assert len(errors) == 15 and not snapshot(j.work) and not snapshot(j.out)
    print("MP01g refused", len(errors), "plans no reads", flush=True)


def example(exe, prior):
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, bodies = fixture()
        basic, limits, rates = striped_inputs(root, raw)
        stamp = fingerprint(basic)
        spec = recorded(basic)
        windows = authorized(spec)
        cost = sum(row["read"]["length"] for row in proof(spec))
        plain = Job(exe, None, root/"plain", basic, SEARCH)
        base = plain.plan()
        original, content, observed_plain = observed(plain, base, limits, {})
        assert Counter(content) == Counter(bodies) and "capture_matches" not in original
        if prior:
            assert cli(prior, "plan", "--storage", plain.spec, "--work", plain.work,
                       "--output", plain.out, *SEARCH) == base
        job = Job(exe, None, root/"current", spec, SEARCH)
        plans(job, spec, cost, windows)
        p = job.plan(VERIFY, *LIMITS)
        altered = deepcopy(spec)
        altered["members"].reverse()
        for m in altered["members"]:
            m["capture"]["sha256"] = m["capture"]["sha256"].upper()
        job.spec.write_text(json.dumps(altered))
        assert job.plan(*LIMITS, VERIFY) == p
        job.spec.write_text(json.dumps(spec))
        assert "+capture/1" in p["algorithm"] and p["request"]["verify_capture"]
        report, files, calls = observed(job, p, windows, rates)
        assert content == files and report["capture_matches"] == proof(spec)
        assert report["summary"]["read_bytes"]-original["summary"]["read_bytes"] == cost
        for src, counted in calls.items():
            added = counted-observed_plain[src]
            assert counted == observed_plain[src]+added
            assert sum(k[2]*n for k, n in added.items()) == windows[src][0][1]-windows[src][0][0]
        saved = job.preserve(p)
        for i in range(2):
            bad = deepcopy(spec)
            members = sorted(bad["members"], key=lambda m: m["id"])
            members[i]["capture"]["sha256"] = "a"*64
            job.spec.write_text(json.dumps(bad))
            wrong = job.plan(VERIFY)
            assert wrong["id"] != p["id"]
            refused(job, wrong, windows, [m["id"] for m in members[:i+1]])
            assert job.preserve(p) == saved
        job.spec.write_text(json.dumps(spec))
        assert fingerprint(basic) == stamp
        print("MP01g physical", cost, len(files), sum(map(len, files)), "two mismatches stopped", flush=True)


def saved_record(job, plan):
    root = job.work/("job-"+plan["id"])
    state = root/"state.json"
    original = state.read_bytes()
    body = json.loads(original)["body"]
    good = body["report"]["capture_matches"]
    assert len(good) == 2
    out = snapshot(job.out)
    count = 0
    try:
        for label in ("missing", "empty", "order", "member", "source", "batch", "sha256",
                      "offset", "length", "budget", "plan", "method"):
            document = json.loads(original)
            inner = document["body"]
            report = inner["report"]
            matches = report["capture_matches"]
            if label == "missing":
                del report["capture_matches"]
            elif label == "empty":
                report["capture_matches"] = []
            elif label == "order":
                matches.reverse()
            elif label in ("member", "source", "batch", "sha256"):
                matches[0][label] = "f"*64
            elif label in ("offset", "length"):
                matches[0]["read"][label] += 1
            elif label == "budget":
                report["summary"]["read_bytes"] = sum(m["read"]["length"] for m in good)-1
            elif label == "plan":
                # Both copies agree, but no longer match the authorized plan.
                req = inner["plan"]["request"]
                for row in req["storage"]["members"]:
                    row["capture"]["batch"] = "different"
                for row in matches:
                    row["batch"] = "different"
            elif label == "method":
                inner["plan"]["algorithm"] = inner["plan"]["algorithm"].replace("+capture/1", "")
            assert inner != body
            document["digest"] = digest(encoded(inner))
            state.write_bytes(encoded(document))
            for extra in ((), ("--stats",)):
                cli(job.exe, "query", "--work", job.work, "--job", plan["id"], *extra, fail=True)
            job.call("resume", plan, fail=True)
            assert snapshot(job.out) == out
            count += 1
    finally:
        state.write_bytes(original)
    assert job.report(plan)["capture_matches"] == good
    print("MP01g reports", count, count*3, "rejected", flush=True)


def indexed(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, bodies = fixture()
        basic, auxiliary, _ = striped_inputs(root, raw)
        spec = recorded(basic)
        stamp = fingerprint(spec)
        windows = authorized(spec)
        cost = sum(m["read"]["length"] for m in proof(spec))
        j = Job(exe, None, root/"versions", spec, SEARCH)
        opts = (VERIFY, "--member-sha256", "data="+digest(raw))
        p = j.plan(*opts, "--report-only", "--save-index")
        key = j.call("run", p)["index_id"]
        saved = j.preserve(p)
        assert saved[0]["capture_matches"] == proof(spec)
        assert saved[0]["verified_members"] == [dict(id="data", bytes=len(raw), sha256=digest(raw))]
        reuse = j.plan(*opts, "--from-index", key)
        summary = j.call("run", reuse)
        assert summary["reused_index"] == key
        delivered = j.report(reuse)
        assert Counter(j.files(reuse, delivered)) == Counter(bodies)
        assert delivered["capture_matches"] == proof(spec)
        saved_record(j, reuse)
        # Use the same bytes and the same selected volume. An altered
        # acquisition or removing the physical pins invalidates this index.
        for graph, flags in ((recorded(basic, "trial-04"), opts), (basic, opts[1:])):
            j.spec.write_text(json.dumps(graph))
            other = j.plan(*flags, "--from-index", key)
            j.call("run", other, fail=True)
            assert not j.output(other).exists() and j.preserve(p) == saved
        j.spec.write_text(json.dumps(spec))
        # The first in-window physical byte is not part of the logical
        # stripe. Keep the synthetic image size and mtime unchanged.
        checkpoint = j.preserve(reuse)
        member = root/"disk-0"
        at = windows[member][0][0]
        assert at < auxiliary[member][0][0]
        st = member.stat()
        original = member.read_bytes()
        def install(data):
            member.chmod(0o600)
            member.write_bytes(data)
            member.chmod(0o400)
            os.utime(member, ns=(st.st_atime_ns, st.st_mtime_ns))
        changed = bytearray(original)
        changed[at] ^= 1
        try:
            install(changed)
            # Linux retains a separate change timestamp. A stale plan
            # therefore fails before a content read, even at equal mtime.
            assert j.plan(*opts, "--from-index", key)["id"] != reuse["id"]
            refused(j, reuse, windows, [], "resume")
            assert j.preserve(reuse) == checkpoint
            newer = j.plan(*opts, "--from-index", key, "--jobs", 2)
            refused(j, newer, windows, ["disk-0"])
            assert j.preserve(p) == saved
        finally:
            install(original)
        refused(j, reuse, windows, [], "resume")
        assert j.preserve(p) == saved and j.preserve(reuse) == checkpoint
        restored = fingerprint(spec)
        assert restored["disk-1"] == stamp["disk-1"]
        assert restored["disk-0"][:-1] == stamp["disk-0"][:-1] and restored != stamp
        fresh = j.plan(*opts)
        j.call("run", fresh)
        assert j.files(fresh, j.report(fresh)) == j.files(reuse, delivered)
        print("MP01g index 2 mismatched scopes 2 stale resumes 1 changed window 1 fresh", flush=True)
        cap = j.plan(VERIFY, "--max-read", cost)
        refused(j, cap, windows, ["disk-0", "disk-1"])
        print("MP01g exact budget", cost, "no output", flush=True)


def stops(exe):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    with TemporaryDirectory() as td:
        root = Path(td)
        raw, bodies = fixture()
        spec = recorded(striped_inputs(root, raw)[0])
        cost = sum(row["read"]["length"] for row in proof(spec))
        before = fingerprint(spec)
        stages = ("batch", "validated", "batch-reserved", "batch-ready", "published", "receipt", "done")
        opts = (VERIFY, "--jobs", 4)
        normal = Job(exe, worker, root/"base", spec, SEARCH)
        p = normal.plan(*opts)
        normal.call("run", p)
        control = normal.report(p)
        assert Counter(normal.files(p, control)) == Counter(bodies)
        for stage in stages:
            j = Job(exe, worker, root/stage, spec, SEARCH)
            p = j.plan(*opts)
            state = j.stop(p, stage)
            for _ in range(2):
                assert state["capture_matches"] == proof(spec)
                old = state["summary"]["read_bytes"]
                j.call("resume", p)
                state = j.report(p)
                compare(state, control)
                assert state["capture_matches"] == proof(spec)
                assert state["summary"]["read_bytes"] >= old+cost
                assert Counter(j.files(p, state)) == Counter(bodies)
        assert fingerprint(spec) == before
        print("MP01g exits", len(stages), 2*len(stages), len(bodies), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    complete_copy(lambda: example(exe, prior))
    complete_copy(lambda: indexed(exe))
    stops(exe)

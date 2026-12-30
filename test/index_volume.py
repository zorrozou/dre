"""IO02a. Reuse and reject file-backed LVM indexes on the same physical files."""
import argparse
from copy import deepcopy
import json
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from classic_scope import fixture
from fsranges import fingerprint
from lvm import PE
from lvmread import graph
from restart import Job, encoded, snapshot
from thin_scope import image, observed
from trace_files import containers
from trace_reads import complete_copy, IncompleteTrace, trace_command
from xfsdevices import require_lab


def traced(job, plan, root, limits, command="run"):
    root.mkdir()
    path = job.root/(plan["id"]+".json")
    result = trace_command(root, list(limits), [job.exe, command, "--plan", path, "--approve", plan["id"]])
    total, calls, detached = observed(root, limits)
    if detached:
        raise IncompleteTrace
    assert result.stdout, result.stderr[:160]
    summary = json.loads(result.stdout)
    assert summary == job.report(plan)["summary"] and summary["read_bytes"] == total
    return result.returncode, summary, calls


def reject(job, plan, folder, limits, early, *, label="IO02a"):
    code, summary, calls = traced(job, plan, folder, limits)
    assert code == 1 and not summary["delivered"] and not summary["written"]
    assert not summary.get("reused_index") and not snapshot(job.output(plan))
    if early:
        assert summary["status"] == "blocked" and summary["stop_code"] == "identity_mismatch"
        assert summary["stop_phase"] == "index_scope"
        assert summary["read_bytes"] == calls == summary["scanned"] == 0
        assert summary["unscanned"] == plan["request"]["read"]["length"] and not summary.get("stop_save_failed")
        print(label, "bound", folder.name, summary["unscanned"], flush=True)
        saved = job.preserve(plan)
        view = cli(job.exe, "query", "--work", job.work, "--job", plan["id"], "--summary")
        assert view == summary
        assert traced(job, plan, folder/"second", limits, "resume") == (code, summary, calls)
        assert job.preserve(plan) == saved
    else:
        assert summary["stop_phase"] == "filesystem" and summary["read_bytes"] > 0 and calls > 0
    return summary["read_bytes"], calls


def run(exe, root, spec, limits, expected, previous):
    job = Job(exe, None, root/"job", spec)
    base = job.plan("--save-index", "--list-only")
    key = job.call("run", base)["index_id"]
    saved = job.preserve(base)
    proof, = saved[0]["lvm_assemblies"]
    before = fingerprint(spec)
    assert proof["lv"] == spec["views"][0]["lvm"]["lv"]
    trials = {}

    def select(tag, obj, *, index=key, early=True):
        job.spec.write_text(json.dumps(obj))
        p = job.plan("--from-index", index, "--directory", "docs")
        assert p["id"] not in {old["id"] for old in trials.values()}
        trials[tag] = p
        return reject(job, p, root/tag, limits, early and not previous)

    measurements = {}
    parent = deepcopy(spec)
    parent["views"][0]["lvm"]["lv"] = "base" if proof.get("snapshot") else "home"
    measurements["parent"] = select("parent", parent)
    sibling = deepcopy(spec)
    sibling["views"][0]["lvm"]["lv"] = "later"
    measurements["sibling"] = select("sibling", sibling)
    # A saved plan for a name alone is distinct from one with an
    # additional version constraint, even on the exact same snapshot.
    constrained = deepcopy(spec)
    constrained["views"][0]["lvm"]["sequence"] = proof["group"]["sequence"]
    measurements["sequence"] = select("sequence", constrained)

    # Same selected LVM parameters, different surrounding graph. The
    # shortcut cannot authorize the job or suppress full source checking.
    changed = deepcopy(spec)
    changed["target"] = changed["views"][0]["id"] = "renamed"
    measurements["renamed"] = select("renamed", changed, early=False)
    # A stale index seal is also left to the ordinary validation path.
    invalid = key[:-1]+("0" if key[-1] != "0" else "1")
    measurements["stale"] = select("stale", parent, index=invalid, early=False)
    assert job.preserve(base) == saved

    record = job.work/("job-"+base["id"])/"state.json"
    original = record.read_bytes()
    data = json.loads(original)
    assert data["digest"] == digest(encoded(data["body"]))
    # Preserve the outer checksum but change the indexed source digest.
    # A different name in a prefix is insufficient to claim a valid index.
    data["body"]["source_digest"] = "3"*64
    data["digest"] = digest(encoded(data["body"]))
    try:
        record.write_bytes(encoded(data))
        different = deepcopy(sibling)
        different["views"][0]["lvm"]["sequence"] = proof["group"]["sequence"]
        measurements["record"] = select("record", different, early=False)
    finally:
        record.write_bytes(original)
    assert job.preserve(base) == saved and not snapshot(job.out)
    job.spec.write_text(json.dumps(spec))
    ok = job.plan("--from-index", key, "--directory", "docs")
    code, report, calls = traced(job, ok, root/"allowed", limits)
    assert code == 0 and report["reused_index"] == key and report["read_bytes"] > 0 and calls > 0
    assert job.files(ok, job.report(ok)) == expected
    assert job.preserve(base) == saved and fingerprint(spec) == before
    measurements["allowed"] = report["read_bytes"], calls
    return measurements


def exercise(exe, root, family, previous):
    if family == "thin":
        paths, _, bodies, *_ = image(root)
        name, expected = "earlier", [bodies[1]]
    else:
        paths, files, *_ = fixture(root, PE if family == "large" else 4096)
        name, expected = "prior", [files["prior"][1]]*2
    spec, limits = containers(root, graph(paths, name, length=0 if family == "small" else 32*(1 << 20)), {})
    current = run(exe, root/"new", spec, limits, expected, False)
    if previous:
        old = run(previous, root/"previous", spec, limits, expected, True)
        assert old.keys() == current.keys()
        for label, value in old.items():
            if label in ("sibling", "parent", "sequence"):
                assert current[label] == (0, 0) and min(value) > 0
            else:
                assert value == current[label]
            print("IO02a pair", family, label, *value, *current[label], flush=True)
    for label, value in current.items():
        print("IO02a control", family, label, *value, flush=True)


def main(exe, previous):
    for family in ("small", "large", "thin"):
        def attempt():
            with TemporaryDirectory() as folder:
                exercise(exe, Path(folder), family, previous)
        complete_copy(attempt)


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    args = parser.parse_args()
    main(args.exe.resolve(strict=True), args.previous)

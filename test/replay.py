"""Repeat the BA02 experiments on locked synthetic images.
Never inherit executable paths, commands or environment from stored reports.
Only the counts and object-level decisions in public.json are publishable.
"""
import argparse
import copy
import hashlib
import json
import os
from pathlib import Path
import stat
import tempfile

from acceptance import digest
from baseline import cases, save, MIB

# Fingerprint the two private catalogs by content, independent of their paths.
APPROVED = ["d2b9c30534ae2fcddaa9c63e80e5a91db4effe1b8fe0389f58ea2d545ac99bec","424d7aec265f4e8ae00cb6e7aee2f172e7c5dcb95ee92d12c0eebc82b26a593f"]
LABELS = ("ext-unlink", "ext-retained", "xfs-share", "xfs-lucene", "envelope", "compound")
TOOLS = ("ext4recover", "xfsrecover", "xfsrecover-go", "file_carver")
RUNS = [(label, "dre") for label in LABELS]+[("xfs-share", "dre-default")]


def catalog(root):
    return [root/"tools.json", root/"score.json",
            *(root/label/"truth.json" for label in LABELS),
            *(root/label/run/"report.json" for label, run in RUNS)]


def archive_id(root):
    h = hashlib.sha256()
    for p in catalog(root):
        assert p.is_file() and not p.is_symlink() and p.resolve().is_relative_to(root)
        item = p.read_bytes()
        h.update(len(item).to_bytes(8, "big"))
        h.update(item)
    return h.hexdigest()


def read(path):
    return json.loads(path.read_bytes())


def check_tools(opts):
    hashes = read(opts.reference/"tools.json")
    actual = {name: digest((opts.tools/name).read_bytes()) for name in TOOLS}
    assert all(hashes[k] == v for k, v in actual.items()), "legacy executable differs"
    actual["dre"] = digest(opts.dre.read_bytes())
    return actual


def restore(reference, label, truth):
    assert label in LABELS
    d = reference/label
    manifest = read(d/"truth.json")
    assert manifest["truth"] == {k: {"length": len(v), "digest": digest(v)} for k, v in truth.items()}
    file = d/"image"
    assert file.is_file() and not file.is_symlink() and file.resolve().is_relative_to(reference)
    assert stat.S_IMODE(file.stat().st_mode) == 0o400 and file.stat().st_size == manifest["bytes"]
    body = file.read_bytes()
    assert digest(body) == manifest["image"], label
    return body


def intervals(row):
    # Keep physical position as well as logical offset. A second object
    # sharing a byte-identical block is not an interchangeable source.
    return [(z["offset"], z["length"], z["state"], z.get("source_id"), z.get("physical"))
            for z in row.get("content") or ()]


def stable(row):
    file = row.get("file", {})
    return {k: row[k] for k in ("driver", "version", "region", "grade", "disposition")} | {
        "identity": file.get("key"), "status": file.get("status"), "size": file.get("size"),
        "source": intervals(row),
    }


def targets(label, row, receipt, truth):
    logical = receipt["logical"]
    names = [k for k, v in truth.items() if v["digest"] == receipt["sha256"] and v["length"] == logical["length"]]
    if not names:
        # Non-targets here are independently checked nested records of
        # the compound fixture, never a substitute for the whole object.
        assert label == "compound" and row["driver"] == "lucene"
        span = row["region"]
        assert span["offset"] > 16384 and span["offset"]+span["length"] <= 16384+4272
        return None
    name, = names
    assert logical["offset"] == (2*MIB if name == "last" else 0)
    if label in ("envelope", "compound"):
        assert row["driver"] == name and row["grade"] == "verified"
        assert row["region"]["offset"] == (4096 if name == "gzip" else 16384)
        assert row["provenance"] == "unknown"
    else:
        file = row["file"]
        assert row["driver"] == ("xfs" if label.startswith("xfs-") else "ext4")
        assert file["status"] == "deleted" and row["region"]["offset"] == 0
        assert file["size"] == row["region"]["length"]
        if label == "ext-retained":
            assert row["version"] == "unknown"
        else:
            assert row["version"].startswith("xlog-" if row["driver"] == "xfs" else "jbd2-")
        if name in ("first", "last"):
            assert file["size"] == 3*MIB and row["grade"] == "partial"
            assert row["disposition"] == "fragments"
            assert [(o, n, kind) for o, n, kind, _, _ in intervals(row)] == [
                (0, MIB, "data"), (MIB, MIB, "missing"), (2*MIB, MIB, "data")]
        else:
            assert row["grade"] == "mapped" and file["size"] == logical["length"]
    return name


def audit(label, report, truth, image):
    rows = {row["id"]: row for row in report["candidates"]}
    assert len(rows) == len(report["candidates"]) == report["summary"]["candidates"]
    # These fixtures consist of directly sourced extents and one known
    # conflict. Never read a source span labelled missing.
    decisions, nested, used, written = {}, {}, set(), 0
    for receipt in report.get("receipts") or ():
        row = rows[receipt["candidate_id"]]
        assert receipt["verified"] and row["disposition"] != "withheld"
        key = receipt["file"]
        assert key not in used
        used.add(key)
        logical = receipt["logical"]
        offset, size = logical["offset"], logical["length"]
        assert 0 <= offset <= offset+size <= row["region"]["length"]
        written += size
        copied = 0
        h = hashlib.sha256()
        for start, n, state, source, physical in intervals(row):
            a, b = max(start, offset), min(start+n, offset+size)
            if a >= b:
                continue
            assert state == "data" and source == "src-0"
            assert physical >= 0 and physical+n <= len(image) and a == offset+copied
            h.update(image[physical+(a-start):physical+(b-start)])
            copied += b-a
        assert copied == size and h.hexdigest() == receipt["sha256"]
        name = targets(label, row, receipt, truth)
        decision = (stable(row), offset, size, receipt["sha256"])
        if name is None:
            at = row["region"]["offset"]
            assert at not in nested
            nested[at] = decision
        else:
            assert name not in decisions
            decisions[name] = decision
    assert written == report["summary"]["written"]
    assert len(nested) == (24 if label == "compound" else 0)
    if label == "ext-retained":
        candidate, = [x for x in rows.values() if x.get("file", {}).get("size") == 0]
        assert candidate["grade"] == "unverified" and candidate["disposition"] == "withheld"
        assert "empty" not in decisions
    if label == "xfs-lucene":
        assert len(rows) == 2 and len(used) == 1
        owner, = [x for x in rows.values() if x["driver"] == "xfs"]
        for x in rows.values():
            link = x["correlation"]
            peer = rows[link["other_id"]]
            assert peer["driver"] != x["driver"] and link["result"] == "passed"
            assert link["deliver_via"] == owner["id"] and intervals(x) == intervals(peer)
    if label == "xfs-share" and "first" in decisions:
        assert decisions["first"][0] == decisions["last"][0]
    return decisions, nested


def controls(label, report, truth, image, expected):
    # Mutate only the report under test. The old files and all input
    # bytes stay intact. A changed verdict or rejection detects each fault.
    def reject(change):
        copy_report = copy.deepcopy(report)
        change(copy_report)
        try:
            result = audit(label, copy_report, truth, image)
        except (AssertionError, KeyError, ValueError):
            return 1
        assert result != expected, (label, "undetected control")
        return 1

    def owner(r):
        rid = r["receipts"][0]["candidate_id"]
        return next(x for x in r["candidates"] if x["id"] == rid)

    count = reject(lambda r: owner(r).update(version="test-only"))
    count += reject(lambda r: r["receipts"][0].update(sha256="0"*64))
    count += reject(lambda r: r["receipts"][0].update(verified=False))
    count += reject(lambda r: r["receipts"].append(r["receipts"][0]))
    if label.startswith(("ext-", "xfs-")):
        count += reject(lambda r: owner(r)["file"]["key"].update(object="test-only"))
        count += reject(lambda r: owner(r)["file"]["key"].update(generation="test-only"))
    if label == "xfs-share":
        def partial(r):
            return next(x for x in r["candidates"] if x["grade"] == "partial")
        count += reject(lambda r: partial(r)["content"][1].update(state="data"))
        count += reject(lambda r: partial(r)["content"][0].update(physical=0))
        count += reject(lambda r: next(x for x in r["receipts"] if x["logical"]["offset"] == 2*MIB)["logical"].update(offset=MIB))
    if label == "xfs-lucene":
        count += reject(lambda r: owner(r)["correlation"].update(result="unverified"))
    return count


def compare(opts, dest):
    reference = opts.reference
    before = {x["case"]: x for x in read(reference/"score.json")}
    after = {x["case"]: x for x in read(dest/"score.json")}
    assert set(before) == set(after) == set(LABELS)
    public = []
    rejected = 0
    for label, run in RUNS:
        prev, now = before[label], after[label]
        assert prev["targets"] == now["targets"] and not now["missing_previous"]
        assert prev["previous_union"] == now["previous_union"]
        runs = {x["tool"]: x for x in now["runs"]}
        assert len(runs) == len(now["runs"]) == len(prev["runs"])
        assert all(r["exit"] == 0 for r in runs.values())
        for old in prev["runs"]:
            assert runs[old["tool"]]["matched"] == old["matched"], (label, old["tool"])
        assert read(dest/label/"truth.json") == read(reference/label/"truth.json")
        truth = read(dest/label/"truth.json")
        data = (dest/label/"image").read_bytes()
        assert digest(data) == truth["image"]
        prior = audit(label, read(reference/label/run/"report.json"), truth["truth"], data)
        report = read(dest/label/run/"report.json")
        result = audit(label, report, truth["truth"], data)
        assert prior == result, (label, run, "source, version, extent or grade changed")
        delivered, children = result
        assert sorted(delivered) == runs[run]["matched"]
        if run == "dre":
            rejected += controls(label, report, truth["truth"], data, result)
        # Publish only fixed case/object labels, decisions, lengths and counts.
        output = {"case": label, "run": run, "nested": len(children), "objects": []}
        for key in now["targets"]:
            row = {"object": key, "old_union": key in now["previous_union"],
                   "delivered": key in delivered, "bytes": truth["truth"][key]["length"]}
            if key in delivered:
                identity, offset, _, _ = delivered[key]
                row.update(offset=offset, grade=identity["grade"])
            output["objects"].append(row)
        public.append(output)
        print("CP03a", label, run, len(delivered), "objects", len(children), "nested",
              "verified against source and frozen report", flush=True)
    assert archive_id(reference) in APPROVED
    save(dest/"public.json", {"runs": public, "negative_controls": rejected})
    result = (dest/"public.json").read_bytes()
    assert result == (Path(__file__).resolve().parents[1]/"docs/verification/CP03-score.json").read_bytes()
    print("CP03a controls", rejected, "summary", digest(result), flush=True)


def main():
    if (not __debug__ or os.getuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1"
            or os.getenv("DRE_PRIVATE_MOUNT") != "1"):
        raise SystemExit("Run unprivileged on the isolated lab")
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in ("reference", "tools", "dre", "evidence", "ext-runner"):
        parser.add_argument("--"+arg, type=lambda s: Path(s).resolve(strict=True), required=True)
    opts = parser.parse_args()
    assert archive_id(opts.reference) in APPROVED, "unrecognized reference set"
    assert not opts.evidence.is_relative_to(opts.reference)
    opts.fixture = opts.reference/"compound"/"originals"/"lucene"
    assert opts.fixture.is_file() and not opts.fixture.is_symlink()
    assert opts.fixture.resolve().is_relative_to(opts.reference)
    assert digest(opts.fixture.read_bytes()) == read(opts.reference/"compound"/"truth.json")["truth"]["lucene"]["digest"]
    hashes = check_tools(opts)
    os.umask(0o077)
    dest = Path(tempfile.mkdtemp(prefix="replay-", dir=opts.evidence))
    print("private evidence", dest, flush=True)
    save(dest/"tools.json", hashes)
    cases(opts, dest, reference=lambda label, truth: restore(opts.reference, label, truth), sparse=True)
    assert hashes == check_tools(opts)
    compare(opts, dest)


if __name__ == "__main__":
    main()

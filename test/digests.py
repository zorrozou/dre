"""Whole-file digest selection. Inputs are original bytes, independent of DRE."""
import gzip
import os
from pathlib import Path
import sys
import tempfile

from acceptance import record, digest
from ext4 import kernel_image
from historical import make, original
from selectfiles import Job
from squashfs import make as squash
from btrfsset import index

MATCH = "--match-sha256"


def check(job, requested, expected, *args, missing=()):
    opts = sum(([MATCH, h] for h in requested), [])
    report, bodies = job.run(*opts, *args)
    s = report["summary"]
    assert sorted(bodies) == sorted(expected), (s, [len(b) for b in bodies])
    assert s["written"] == sum(len(b) for b in expected)
    assert s.get("unmatched_sha256", []) == sorted(missing), s
    if missing:
        assert s["status"] == "partial"
    wanted = {h.lower() for h in requested}
    checked = [a for a in report["candidates"] or [] if "checked_sha256" in a]
    matches = [a for a in checked if a["checked_sha256"] in wanted]
    assert s.get("digest_checks", 0) == len(checked)
    assert s.get("digest_matches", 0) == len(matches)
    expected_hashes = {a["id"]: a["checked_sha256"] for a in matches}
    for rec, b in zip(report["receipts"] or [], bodies, strict=True):
        assert rec["verified"] and rec["logical"] == dict(offset=0, length=len(b))
        assert rec["sha256"] == expected_hashes[rec["candidate_id"]] == digest(b)
    for a in report["candidates"] or []:
        assert (a["disposition"] != "withheld") == (a["id"] in expected_hashes)
    return report


def streams(exe, root):
    first = b"report"*97
    tail = b"noteworthy"*104
    contents = {"docs/body": first, "docs/version": tail, "old/body": first, "empty": b""}
    raw = squash(contents)
    job = Job(exe, root, "squashfs", raw)
    x, y, z = digest(first), digest(tail), digest(b"")
    args = ["--include-live"]
    for bad in ["", "abc", "x"*64, "0"*63, "0"*65, x[1:]+" "]:
        job.plan(MATCH, bad, *args, fail=True)
    job.plan(MATCH, x, "--list-only", *args, fail=True)
    assert job.plan(MATCH, x, MATCH, y, *args) == job.plan(MATCH, y, MATCH, x.upper(), MATCH, x, *args)
    normal, bodies = job.run(*args)
    assert sorted(bodies) == sorted(contents.values())
    assert "digest_matches" not in normal["summary"]
    all_files = check(job, [x.upper(), y, z], list(contents.values()), *args)
    assert normal["summary"]["read_bytes"] == all_files["summary"]["read_bytes"]
    only = check(job, [x], [first, first], *args, "--save-index")
    assert only["summary"]["digest_matches"] == 2
    assert len({a["id"] for a in only["candidates"] if a.get("checked_sha256")==x}) == 2
    other = check(job, [y], [tail], *args, "--from-index", only["summary"]["index_id"])
    assert other["summary"]["digest_matches"] == 1
    restricted = check(job, [x, z], [first], *args, "--directory", "docs", missing=[z])
    assert "checked_sha256" not in index(restricted)["old/body"]
    denied = check(job, [x], [], *args, "--directory", "unknown", missing=[x])
    assert not denied["summary"].get("digest_checks")
    print("ET04 digest SquashFS zero extra source reads", normal["summary"]["read_bytes"],
          "4 comparisons, duplicates, empty, directory and index reuse passed")


def ext(exe, root):
    raw, _, _ = make("small")
    body = original("small")
    target = digest(body)
    j = Job(exe, root, "ext4", raw)
    opts = ["--method", "journal"]
    normal, _ = j.run(*opts)
    chosen = check(j, [target], [body], *opts)
    assert normal["summary"]["read_bytes"] == chosen["summary"]["read_bytes"]
    assert chosen["candidates"][0]["file"]["key"]["snapshot"].startswith("jbd2-")
    wrong = digest(body+b"!")
    excluded = check(j, [wrong], [], *opts, missing=[wrong])
    assert excluded["summary"]["digest_checks"] == 1
    assert normal["summary"]["read_bytes"] - excluded["summary"]["read_bytes"] == 16*4096+2048+133
    off = raw.index(body[7*4096:8*4096])
    partial = check(j, [target], [], *opts, "--gap", f"{off+5}:1",
                    "--allow-partial", missing=[target])
    assert partial["candidates"][0]["grade"] == "partial"
    assert "checked_sha256" not in partial["candidates"][0]
    print("ET04 digest historical", len(body), "bytes, read delta 0, omitted",
          normal["summary"]["read_bytes"] - excluded["summary"]["read_bytes"],
          "source bytes on mismatch, partial withheld")


def joint(exe, root):
    raw = kernel_image("xfs-join")
    body = record()
    j = Job(exe, root, "xfs", raw+b"*"*73+body)
    opts = ["--driver", "lucene"]
    before, originals = j.run(*opts)
    assert originals == [body, body]
    good = check(j, [digest(body)], originals, *opts)
    s = good["summary"]
    assert s["digest_matches"] == 3 and s["coalesced_deliveries"] == 1
    assert s["read_bytes"] == before["summary"]["read_bytes"]
    bad = digest(body[1:])
    check(j, [bad], [], *opts, missing=[bad])
    print("ET04 digest XFS and Lucene 3 matches, 2 independent deliveries, read delta 0")


def carved(exe, root):
    a = gzip.compress(b"first"*100)
    b = gzip.compress(b"second"*200)
    j = Job(exe, root, "gzip", b"prefix"+a+b"middle"+b)
    good = check(j, [digest(b)], [b])
    assert good["summary"]["digest_checks"] == 2
    # Compare the container as exported, never its expanded contents.
    wrong = digest(b"second"*200)
    check(j, [wrong], [], missing=[wrong])
    print("ET04 digest gzip two offset containers selected by stored bytes")


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("requires isolated kernel lab")
    binary = Path(sys.argv[1]).resolve()
    for case in (carved, streams, ext, joint):
        with tempfile.TemporaryDirectory() as tmp:
            case(binary, Path(tmp).resolve())

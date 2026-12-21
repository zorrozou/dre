"""Independent file-system/format comparison against the same kernel deletion."""
from pathlib import Path
import os
import sys
import tempfile

from acceptance import digest, record, run_job
from ext4 import kernel_image


def exercise(exe, image, drivers, *extra, expected):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        flags = [part for d in drivers for part in ("--driver", d)]
        s, c, r = run_job(exe, root, image, [*flags, *extra])
        bodies = [(root / "out" / ("job-" + s["job_id"]) / rec["file"]).read_bytes() for rec in r]
        assert sorted(bodies) == sorted(expected), (s, [(x["driver"], x["grade"]) for x in c])
        return s, c, r


def joint(exe):
    image = kernel_image("xfs-join")
    body = record()
    at = image.index(body)
    assert image.count(body) == 1
    original = {}
    for driver in ["xfs", "lucene"]:
        s, c, r = exercise(exe, image, [driver], expected=[body])
        assert len(c) == 1 and s["delivered"] == 1 and "correlation" not in c[0]
        assert c[0]["content"][0]["physical"] == at
        assert r[0]["sha256"] == digest(body)
        original[driver] = c[0]
    both = ["lucene", "xfs"]
    s, c, r = exercise(exe, image, both, "--max-write", len(body), expected=[body])
    assert s["status"] == "completed" and s["candidates"] == 2
    assert s["correlated_pairs"] == s["coalesced_deliveries"] == s["delivered"] == 1
    assert s["written"] == s["avoided_duplicate_bytes"] == len(body)
    assert r[0]["candidate_id"] == original["xfs"]["id"]
    for item in c:
        pair = item.pop("correlation")
        assert item == original[item["driver"]]
        assert pair["other_id"] == original["xfs" if item["driver"] == "lucene" else "lucene"]["id"]
        assert pair["result"] == "passed" and pair["format"] == "lucene" and pair["deliver_via"] == r[0]["candidate_id"]
    s, c, r = exercise(exe, image, both, "--directory", "project", expected=[])
    assert s["correlated_pairs"] == 1 and s["withheld"] == 2 and not r
    assert all("deliver_via" not in item["correlation"] for item in c)
    # A second copy in a different physical location has no filesystem proof.
    s, c, r = exercise(exe, image + b"!"*67 + body, both, expected=[body, body])
    assert s["delivered"] == 2 and s["coalesced_deliveries"] == 1
    independent = [item for item in c if "correlation" not in item]
    assert len(independent) == 1 and independent[0]["region"]["offset"] == len(image)+67
    # A checksum failure must never upgrade the metadata result. A declaration
    # of mapped bytes remains distinct from a content-authenticated recovery.
    damaged = bytearray(image)
    damaged[at+2111] ^= 1
    s, c, r = exercise(exe, damaged, both, expected=[damaged[at:at+len(body)]])
    assert all(item["correlation"]["result"] == "failed" and "deliver_via" not in item["correlation"] for item in c)
    assert s["status"] == "partial" and s["format_conflicts"] == 1 and not s.get("coalesced_deliveries")
    assert {item["driver"]: item["grade"] for item in c} == {"lucene": "invalid", "xfs": "mapped"}
    s, c, r = exercise(exe, image, both, "--gap", f"{at+1510}:512", expected=[])
    assert not r and not s.get("correlated_pairs")
    assert len(c) == 2 and all(item["grade"] == "partial" for item in c)
    print("IT01 XFS and Lucene shared proof, 4272 bytes saved, restrictions and damage passed", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("Requires the isolated kernel lab")
    joint(Path(sys.argv[1]).resolve())

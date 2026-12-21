"""Remote XFS kernel unlink, reflink and broken metadata exercise."""
import os
from pathlib import Path
import sys
import tempfile

from acceptance import digest, run_job, cli
from ext4 import kernel_image

MIB = 1 << 20
REPORT = b"DRE-kernel-data\n" * 8192 + b"EndOfRecord"
LOST = [REPORT, b"", b"abc"]
FRAGMENTS = [b"S" * MIB, b"E" * MIB]


def check(binary, source, expected, *extra, partial=True):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        s, candidates, receipts = run_job(binary, root, source, ["--driver", "xfs", *extra])
        assert all(x["driver"] == "xfs" for x in candidates)
        got = [(root / "out" / ("job-" + s["job_id"]) / r["file"]).read_bytes() for r in receipts]
        if sorted(got) != sorted(expected):
            print("expected lengths", list(map(len, expected)), "received", list(map(len, got)))
            print([(x["file"]["key"], x["grade"], x["readable"]) for x in candidates][:20])
            print(cli(binary, "query", "--work", root / "work", "--job", s["job_id"])["filesystems"])
            raise AssertionError("wrong bytes or extra output")
        assert (s["status"] == "partial") == partial, s
        return candidates, receipts


def check_history(binary, data):
    candidates, _ = check(binary, data, LOST)
    assert len(candidates) == 4
    assert all(x["version"].startswith("xlog-") and x["file"]["status"] == "deleted"
               for x in candidates)
    report = next(x for x in candidates if x["readable"] == len(REPORT))
    assert {x["path"] for x in report["file"]["links"]} == {
        "project/report.txt", "project/report-link", "project/renamed"}
    assert not any(x["proven"] for x in report["file"]["links"])
    shared = next(x for x in candidates if x["grade"] == "partial")
    assert shared["readable"] == 2 * MIB and shared["disposition"] == "withheld"
    assert [(x["offset"], x["length"], x["state"]) for x in shared["content"]] == [
        (0, MIB, "data"), (MIB, MIB, "missing"), (2 * MIB, MIB, "data")]
    _, rec = check(binary, data, LOST + FRAGMENTS, "--allow-partial")
    assert sorted((r["logical"]["offset"], r["sha256"]) for r in rec
                  if r["candidate_id"] == shared["id"]) == [
                      (0, digest(FRAGMENTS[0])), (2 * MIB, digest(FRAGMENTS[1]))]
    # Directory-only export must not promote unproven historical names.
    check(binary, data, [b"live", b"M" * MIB], "--include-live", "--directory", "project",
          "--allow-partial")
    shifted = b"!" * 137 + data + b"_" * 291
    matches, _ = check(binary, shifted, LOST, "--read", f"137:{len(data)}")
    other = next(x for x in matches if x["readable"] == len(REPORT))
    assert other["id"] == report["id"]
    assert other["content"][0]["physical"] == 137 + data.index(REPORT)
    print("XFS unlink, hard links and reflink", [digest(b)[:12] for b in LOST + FRAGMENTS],
          flush=True)


def check_damage(binary, data):
    # Derive the internal log from the superblock independently.
    bsize, bpag = (int.from_bytes(data[i:i+4], "big") for i in (4, 84))
    log = int.from_bytes(data[48:56], "big")
    ag, rel = divmod(log, 1 << data[124])
    at = (ag * bpag + rel) * bsize
    n = int.from_bytes(data[96:100], "big") * bsize
    bad = bytearray(data)
    for off in range(at, at+n, 512):
        if data[off:off+4] == bytes.fromhex("feedbabe"):
            bad[off+32] ^= 1
    assert bad != data
    check(binary, bad, [b"live", b"M" * MIB], "--include-live")
    # An unreadable free-space index must not make mapped blocks exportable.
    bad = bytearray(data)
    for ag in range(int.from_bytes(data[88:92], "big")):
        start = ag * bpag * bsize + int.from_bytes(data[102:104], "big")
        assert data[start:start+4] == b"XAGF"
        bad[start+216] ^= 1
    check(binary, bad, [b""], "--allow-partial")
    bad = bytearray(data)
    bad[224] ^= 1
    check(binary, bad, [])
    print("XFS log, AGF and superblock corruption passed", flush=True)


def check_tree(binary):
    data = kernel_image("xfs-tree")
    expected = b"".join(bytes([65 + i]) * 4096 + (bytes(4096) if i != 40 else b"")
                        for i in range(41))
    c, r = check(binary, data, [expected], "--include-live", "--directory", "medium", partial=False)
    assert len(c) == len(r) == 1
    aliases = {link["path"] for link in c[0]["file"]["links"] if link["proven"]}
    predicted = {"sparse"} | {d + "/" + str(i).zfill(4) + "-" + "n"*47
                              for d, n in (("medium", 20), ("wide", 151)) for i in range(n)}
    assert aliases == predicted
    assert len(c[0]["content"]) == 81
    print("XFS live sparse tree, aliases", len(aliases), digest(expected)[:12], flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("Requires the isolated kernel lab")
    exe = Path(sys.argv[1]).resolve()
    image = kernel_image("xfs")
    check_history(exe, image)
    check_damage(exe, image)
    del image
    check_tree(exe)

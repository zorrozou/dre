"""Validate detached extents by logical position, without assuming a final length."""
import hashlib
import os
from pathlib import Path
import sys
import tempfile

from acceptance import cli, run_job
from baseline import COMMON, manual_deletion
from ext4 import check, tool
from extmeta import put16, put32, u32
from historical import BLOCK, CASES, journal_leaves, make, original

OPTIONS = ["--driver", "ext4", "--method", "aggressive"]
PARTS = ["--allow-partial"]
ALL = ["--method", "journal", "--method", "normal", "--method", "orphan"]


def ask(exe, raw, *args):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        s, items, receipts = run_job(exe, root, raw, [*OPTIONS, *args])
        r = cli(exe, "query", "--work", root/"work", "--job", s["job_id"])
        parts = {}
        for rec in receipts:
            contents = (root/"out"/("job-"+s["job_id"])/rec["file"]).read_bytes()
            pos = rec["logical"]["offset"]
            assert pos not in parts, "overlapping outputs"
            if rec["file"].endswith(".part"):
                assert rec["file"].endswith(f".at-{pos:016x}.part")
            parts[pos] = contents
        return s, r["filesystems"][0], items, parts


def expected_parts(case, raw):
    result = {}
    # Locate known blocks from their original payload, independently of all
    # filesystem parsers. EOF slack is checked as raw bytes only.
    for i in range(CASES[case]):
        n = BLOCK if i+1 < CASES[case] else BLOCK//2+133
        data = hashlib.shake_256(f"former-{i}".encode()).digest(n)
        pos = raw.index(data)
        assert pos % BLOCK == 0
        result[(2*i+7)*BLOCK] = raw[pos:pos+BLOCK]
    return result


def verify(exe, case, raw, number):
    expected = expected_parts(case, raw)
    count = 1 if case == "small" else 2
    s, _, items, parts = ask(exe, raw)
    assert s["status"] == "partial" and len(items) == count and not parts
    assert all(x["grade"] == "partial" and x["disposition"] == "withheld" for x in items)
    s, _, items, parts = ask(exe, raw, *PARTS)
    assert len(items) == count and parts == expected and s["status"] == "partial"
    for x in items:
        assert x["file"]["fragment"]["offset"] in expected
        assert x["grade"] == "partial" and x["disposition"] == "fragments"
        assert not x["file"].get("links") and x["file"]["status"] == "historical"
        assert all(r["state"] in ("data", "missing") for r in x["file"]["runs"])
        assert any(e["check"] == "extent checksum" and e["result"] == "unknown" for e in x["evidence"])
    s, progress, items, parts = ask(exe, raw, *PARTS, *ALL, "--max-candidates", 1)
    assert parts == {0: original(case)} and s["status"] == "completed"
    assert progress["suppressed_fragments"] == count and len(items) == 1
    assert progress["suppressed_bytes"] == len(expected)*BLOCK
    print("ET03 detached", case, "segments", len(expected), "aligned bytes", len(expected)*BLOCK,
          "duplicates suppressed", count, flush=True)
    if case != "small":
        return
    _, _, _, parts = ask(exe, raw, *PARTS, "--directory", "unproven")
    assert not parts
    (leaf,) = journal_leaves(raw, number)
    base = leaf*BLOCK
    _, _, _, parts = ask(exe, raw, *PARTS, "--gap", f"{base+4}:1")
    assert not parts
    # Erase the journal superblock. Structural candidates survive with
    # history unknown. There must be no invented EOF or original name.
    buf = bytearray(raw)
    log = raw.index(bytes.fromhex("c03b399800000004"))
    buf[log+252] ^= 1
    _, _, items, parts = ask(exe, bytes(buf), *PARTS)
    assert parts == expected
    assert any(x["check"] == "fragment history" and x["result"] == "unknown" for x in items[0]["evidence"])
    for offset, n, value in [(0, 2, 0), (2, 2, 341), (4, 2, 339), (6, 2, 1),
                             (16, 2, 0), (20, 4, leaf), (20, 4, len(raw)//BLOCK),
                             (24, 4, 7), (32, 4, u32(raw, base+20))]:
        buf = bytearray(raw)
        (put16 if n == 2 else put32)(buf, base+offset, value)
        _, _, _, parts = ask(exe, bytes(buf), *PARTS)
        assert not parts, (offset, n, value)
    # A surviving initialized mapping is the only basis for data. Both
    # unwritten and reallocated blocks are withheld, with neighbors intact.
    omitted = dict(expected)
    del omitted[7*BLOCK]
    buf = bytearray(raw)
    put16(buf, base+16, 32769)
    _, _, _, parts = ask(exe, bytes(buf), *PARTS)
    assert parts == omitted
    with tempfile.TemporaryDirectory() as tmp:
        image = Path(tmp)/"ext.img"
        image.write_bytes(raw)
        tool("debugfs", "-w", "-R", f"setb {u32(raw, base+20)}", image)
        _, _, _, parts = ask(exe, image.read_bytes(), *PARTS)
        assert parts == omitted
    pos = raw.index(expected[7*BLOCK])
    _, _, _, parts = ask(exe, raw, *PARTS, "--gap", f"{pos+19}:73")
    omitted[7*BLOCK] = expected[7*BLOCK][:19]
    omitted[7*BLOCK+92] = expected[7*BLOCK][92:]
    assert omitted == parts
    print("ET03 no ledger, invalid leaves, permissions, reallocation, unwritten and 73-byte gap passed", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("isolated kernel lab required")
    exe = Path(sys.argv[1]).resolve()
    with tempfile.TemporaryDirectory() as tmp:
        data = manual_deletion(Path(tmp))
        for args in ([], PARTS, [*ALL, *PARTS]):
            items = check(exe, data, [COMMON["report"], COMMON["short"]],
                          "--method", "aggressive", *args, partial=len(args) > 1)
            assert sorted(a["readable"] for a in items if a["readable"]) == [3, 131083]
        print("ET03 retained extent mappings, independent and combined, no guessed empty file passed", flush=True)
    for case in ("small", "multi"):
        raw, number, _ = make(case)
        verify(exe, case, raw, number)

"""ET08m. Decode detached inode bytes without granting a source path."""
from collections import Counter
from hashlib import sha256
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from extmeta import inode, u16, u32, put16, put32, fix_super, fix_inode
from inode_details import check_fields
from inode_map import ATTR, MAP, LIVE, compare, on_disk
from inode_pointers import CASES, expected, snapshot
from inodes import Inspect, make, numbers, reference
from xfsdevices import require_lab


def digest(data):
    return sha256(data).hexdigest()


def sample(raw, n):
    at, size = inode(raw, n), u16(raw, 1112)
    return raw[1024:2048]+raw[at:at+size]


def decode(exe, data, n, *opts, fail=False):
    # The working directory is empty. The CLI receives no path.
    with TemporaryDirectory() as td:
        p = subprocess.run([exe, "ext4-record", "--inode", str(n), *opts],
                           input=data, cwd=td, capture_output=True, timeout=15)
        assert not list(Path(td).iterdir())
    if fail:
        assert p.returncode and p.stderr and not p.stdout, (opts, p.stdout[:80])
        return
    assert p.returncode == 0 and not p.stderr, (opts, p.stderr[:128])
    return json.loads(p.stdout)


def check(exe, data, v, g):
    number = v["number"]
    checked = v["record_check"] == "passed"
    extra = () if checked else ("--allow-unchecked",)
    opts = (LIVE, "--sample-sha256", digest(data), *extra)
    observed = decode(exe, data, number, *opts, ATTR, MAP)
    assert set(observed) == {"format", "driver", "volume", "number", "block_size", "inode_size",
                             "superblock_sha256", "record_sha256", "superblock_check", "record_check",
                             "record_check_bits", "location", "allocation", "fields"}
    assert observed["format"] == "ext4-record/1" and observed["number"] == number
    assert observed["fields"] == v["fields"]
    assert observed["volume"] == data[104:120].hex()
    assert observed["superblock_sha256"] == digest(data[:1024])
    assert observed["record_sha256"] == digest(data[1024:])
    assert observed["location"] == "unverified" and observed["allocation"] == "unknown"
    assert observed["block_size"] == g["block_size"] and observed["inode_size"] == g["inode_size"]
    assert observed["record_check"] == v["record_check"] == observed["superblock_check"]
    bits = 32 if len(data) >= 1156 and u16(data, 1152) >= 4 else 16
    assert observed["record_check_bits"] == (bits if checked else 0)
    if not checked:
        decode(exe, data, number, LIVE, fail=True)
    small = decode(exe, data, number, *opts)
    assert small["fields"] == {k: x for k, x in observed["fields"].items() if k not in ("details", "map")}
    return observed


def inspect(exe, raw, ids):
    expected_data = digest(raw)
    with TemporaryDirectory() as td:
        job = Inspect(exe, Path(td), raw)
        report, _ = job.run(job.plan(*numbers(ids), LIVE, ATTR, MAP))
        info = report["geometry"]
        assert report["status"] == "completed"
        samples = []
        for v in report["observations"]:
            n = v["number"]
            assert v["record"]["offset"] == inode(raw, n)
            check_fields(raw, v)
            if v["fields"]["map"]["state"] != "root":
                reference(job.path, n, v, info)
            m = v["fields"]["map"]
            if m["state"] == "root":
                compare(job, raw, v, info)
            if m["state"] == "pointers":
                assert list(expected(raw, n, info["block_size"])) == m["pointers"]
            samples.append((sample(raw, n), v))
        assert digest(job.path.read_bytes()) == expected_data
    # The original volume and the work tree have been removed.
    counts = Counter()
    for data, v in samples:
        got = check(exe, data, v, info)
        if os.getenv("DRE_INODE_REFERENCE"):
            print("detached reference", got["inode_size"], got["record_check"], flush=True)
        counts[got["fields"]["map"]["state"]] += 1
        counts["checked-"+str(got["record_check_bits"])] += 1
        counts["bytes"] += len(data)-1024
        counts["all"] += 1
    return counts


def controls(exe, raw, n):
    b = sample(raw, n)
    assert u32(b, 100) & 0x400
    assert decode(exe, b, '0'+str(n), LIVE, '--sample-sha256', digest(b).upper())['number'] == n
    valid = (LIVE, ATTR, MAP)
    decode(exe, b, n, *valid)
    attempts = [(b, n, ()), (b, n, (LIVE, "--output", "unused")),
                (b, n, (LIVE, "--sample-sha256=")), (b, n, (LIVE, "--inode", str(n))),
                (b, n, (LIVE, "--sample-sha256", digest(b), "--sample-sha256", digest(b))),
                (b, n, (LIVE, "--source", "unused")), (b, n, (LIVE, "--include-live=false")),
                (b, n, (LIVE, "--sample-sha256", "0"*64)), (b, n, (LIVE, "--sample-sha256", "invalid")),
                (b, n+1, valid), (b, 0, valid), (b, 8, valid), (b, 1 << 32, valid),
                (b, u32(b, 0)+1, valid)]
    for data in (b"", b[:1023], b[:1151], b[:-1], b+b"\0", b+b[1024:], bytes(1024+65537)):
        attempts.append((data, n, valid))
    for pos in (0, 56, 104, 1023, 1024, 1064, 1124, 1148, 1154, len(b)-1):
        tampered = bytearray(b)
        tampered[pos] ^= 1
        attempts.append((tampered, n, (*valid, "--allow-unchecked")))
    for off, value in ((72, 2), (90, 1)):
        image = bytearray(raw)
        put16(image, 1024+off, value)
        fix_super(image)
        attempts.append((sample(image, n), n, valid))
    for off, value in ((0, 0xa1ff), (32, 0x200000), (32, 0x800), (108, 1 << 31)):
        image = bytearray(raw)
        (put16 if off == 0 else put32)(image, inode(image, n)+off, value)
        fix_inode(image, n)
        attempts.append((sample(image, n), n, valid))
    for item, number, opts in attempts:
        decode(exe, item, number, *opts, fail=True)
    print("ET08m controls", len(attempts), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    if len(sys.argv) > 2:
        old = Path(sys.argv[2]).resolve(strict=True)
        p = subprocess.run([old, "ext4-record", LIVE, "--inode", "27"],
                           input=b"", capture_output=True, timeout=10)
        assert p.returncode and b"unknown command" in p.stderr and not p.stdout
        print("detached prior entry unavailable", flush=True)
    for kind in ("small", "legacy", "inline", "inline-old", "inline-large"):
        totals = Counter()
        for size in (1024, 2048, 4096):
            raw, truth = (make if kind.startswith("inline") else on_disk)(size, kind)
            ids = sorted({int(i) for i, _, _ in truth} | {2})
            totals.update(inspect(exe, raw, ids))
            if kind == "inline" and size == 4096:
                controls(exe, raw, ids[-1])
        print("ET08m records", kind, *[totals[k] for k in ("all", "bytes", "root", "inline",
              "checked-0", "checked-16", "checked-32")], flush=True)
    totals = Counter()
    for kind in CASES:
        raw, ids = snapshot(kind+"-linked")
        for image in (raw[:64 << 20], raw[64 << 20:]):
            totals.update(inspect(exe, image, [ids["large"]]))
    print("ET08m classic", totals["all"], 15*totals["pointers"], totals["bytes"],
          *[totals[k] for k in ("checked-0", "checked-16", "checked-32")], flush=True)

"""Independent CLI oracle using only the Python standard library. Remote lab only."""
import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import struct
import subprocess
import tempfile
import zlib


def digest(data):
    return hashlib.sha256(data).hexdigest()


def record():
    codec = b"Lucene90CompoundData"
    prefix = struct.pack(">IB", 0x3FD76C17, len(codec)) + codec
    prefix += struct.pack(">I", 0) + bytes(range(16)) + bytes(1)
    body = prefix + bytes((i * 7 + 3) % 251 for i in range(4272 - 16 - len(prefix)))
    body += struct.pack(">II", 0xC02893E8, 0)
    return body + struct.pack(">Q", zlib.crc32(body))


def cli(binary, *args, fail=False):
    proc = subprocess.run([binary, *map(str, args)], capture_output=True, timeout=45)
    if (proc.returncode == 0) == fail:
        raise RuntimeError((args, proc.returncode, proc.stderr.decode()[-512:]))
    if not fail:
        return json.loads(proc.stdout)


def run_job(binary, base, image, extra):
    work, out, source, plan = (base / name for name in ("work", "out", "source", "plan"))
    work.mkdir()
    out.mkdir()
    source.write_bytes(image)
    source.chmod(0o400)
    p = cli(binary, "plan", "--source", source, "--work", work, "--output", out, *extra)
    plan.write_text(json.dumps(p))
    job = p["id"]
    cli(binary, "run", "--plan", plan, fail=True)
    cli(binary, "run", "--plan", plan, "--approve", job + "0", fail=True)
    assert not list(work.iterdir()) and not list(out.iterdir())
    auth = ("--plan", plan, "--approve", job)
    ref = ("--work", work, "--job", job)
    summary = cli(binary, "run", *auth)
    report = cli(binary, "query", *ref)
    assert summary == report["summary"] == cli(binary, "query", *ref, "--summary")
    assert summary["unscanned"] == 0 and summary["job_id"] == job
    candidates = report["candidates"] or []
    receipts = report["receipts"] or []
    assert len({i["id"] for i in candidates}) == len(candidates) == summary["candidates"]
    if candidates:
        assert cli(binary, "explain", *ref, "--candidate", candidates[0]["id"]) == candidates[0]
    cli(binary, "explain", *ref, "--candidate", "nonexistent", fail=True)
    cli(binary, "resume", *auth)
    after = cli(binary, "query", *ref)
    assert after.get("allocation") == report.get("allocation")
    assert after["receipts"] == report["receipts"]
    assert after["candidates"] == report["candidates"]
    assert source.read_bytes() == image
    files = list(out.rglob("*"))
    assert all(not f.is_symlink() for f in files)
    expected = {out / ("job-" + job) / r["file"] for r in receipts}
    assert {f for f in files if not f.is_dir()} == expected
    assert len(expected) == len(receipts) == summary["delivered"]
    assert sum(f.stat().st_size for f in expected) == summary["written"]
    for r in receipts:
        data = (out / ("job-" + job) / r["file"]).read_bytes()
        assert len(data) == r["logical"]["length"]
        assert r["verified"] and digest(data) == r["sha256"]
    return summary, candidates, receipts


def exercise(binary, original, real, variant, offset, window):
    b = bytearray(original)
    args = ["--window", window]
    if variant == "B":
        b[2100] ^= 1
    if variant == "C":
        args += ["--gap", f"{offset + 2048}:1024", "--allow-partial"]
    if variant == "E":
        args += ["--directory", "reports"]
    data = b"!" * offset + b
    starts = [offset]
    if variant == "D":
        data += b"_" * 95
        starts.append(len(data))
        data += b
    data += b"Z" * 41
    with tempfile.TemporaryDirectory() as tmp:
        s, candidates, receipts = run_job(binary, Path(tmp).resolve(), data, args)
    assert s["scanned"] == len(data)
    assert s["status"] == ("partial" if variant == "C" else "completed")
    index = {x["id"]: x for x in candidates}
    for r in receipts:
        x = index[r["candidate_id"]]
        start = x["region"]["offset"] + r["logical"]["offset"]
        end = start + r["logical"]["length"]
        assert digest(data[start:end]) == r["sha256"]
        if variant == "C":
            assert end <= offset + 2048 or start >= offset + 3072
    if variant == "E":
        assert not receipts
    if not real:
        assert len(candidates) == len(starts)
    for at in starts:
        group = [x for x in candidates if x["region"]["offset"] == at]
        assert group and all(x["provenance"] == "unknown" for x in group)
        delivered = [r for r in receipts if index[r["candidate_id"]] in group]
        if variant == "B":
            assert not delivered
            assert any(e["result"] == "failed" for x in group for e in x["evidence"])
            continue
        hits = [x for x in group if x["region"]["length"] == len(original)]
        assert len(hits) == 1, (variant, at, len(hits))
        x = hits[0]
        if variant == "C":
            assert x["grade"] in ("ambiguous", "partial")
            assert x["readable"] == 3248
            assert s["gaps"] == [{"offset": at + 2048, "length": 1024}]
            assert [(e["offset"], e["length"]) for e in x["content"]] == [(0, 2048), (2048, 1024), (3072, 1200)]
            if x["grade"] == "ambiguous":
                assert not delivered
            else:
                assert [r["logical"]["offset"] for r in delivered] == [0, 3072]
                assert sum(r["logical"]["length"] for r in delivered) == 3248
        else:
            assert x["grade"] == "verified" and x["readable"] == len(original)
            if variant != "E":
                assert len(delivered) == 1 and delivered[0]["sha256"] == digest(original)
    return (len(candidates), len(receipts), sum(r["candidate_id"] in
            {x["id"] for x in candidates if x["region"]["offset"] in starts} for r in receipts))


def suite(binary, data, real=False):
    assert len(data) == 4272 and struct.unpack(">Q", data[-8:])[0] == zlib.crc32(data[:-8])
    print("compound" if real else "envelope", digest(data), flush=True)
    # Header crosses 4 KiB at 4095. The footer starts at 8191 for offset 3935.
    for case in "ABCDE":
        results = {exercise(binary, data, real, case, at, window)
                   for at, window in ((0, 4096), (3935, 4096), (4095, 1), (4095, 3),
                                      (4095, 257), (4095, 4096), (4095, 8192))}
        assert len(results) == 1, results
        print(case, "7 runs, candidates/receipts/outer-receipts", results.pop(), flush=True)


def gzip_suite(binary):
    a = gzip.compress(bytes(range(256)) * 11, mtime=0)
    b = gzip.compress(b"", mtime=0)
    bad = a[:-8] + bytes([a[-8] ^ 1]) + a[-7:]
    start = 4095
    prefix = b"?" * start
    for label, blob, args, wanted in [
        ("adjacent", a + b + bytes(4096), [], [a, b]),
        ("crc", bad, [], []),
        ("truncated", a[:-1], [], []),
        ("gap", a, ["--gap", f"{start + 12}:3", "--allow-partial"], []),
        ("expanded-limit", a, ["--max-expanded", 17], []),
        ("directory", a, ["--directory", "archive"], []),
        ("range", a + b, ["--read", f"{start + len(a)}:{len(b)}"], [b]),
        ("single-driver", record() + a, [], [a]),
    ]:
        for window in (1, 3, 4096):
            with tempfile.TemporaryDirectory() as tmp:
                _, candidates, delivered = run_job(binary, Path(tmp).resolve(), prefix + blob,
                    ["--driver", "gzip", "--window", window, *args])
            assert candidates and all(x["driver"] == "gzip" for x in candidates)
            assert [x["sha256"] for x in delivered] == [digest(x) for x in wanted], label
    print("gzip 8 cases x 3 windows", flush=True)


def nested(binary, real=None):
    if real is None:
        inner = gzip.compress(b"inner" * 64, mtime=0)
        buf = bytearray(record())
        buf[123:123+len(inner)] = inner
        struct.pack_into(">Q", buf, len(buf)-8, zlib.crc32(buf[:-8]))
        outer = bytes(buf)
        n, saved = 1, len(inner)
    else:
        outer, n, saved = real, 24, 4138
    for window in (3, 65536):
        for mode in ("all", "outer", "restricted"):
            with tempfile.TemporaryDirectory() as tmp:
                options = ["--window", window]
                if mode != "all":
                    options += ["--outer-only", "--max-write", len(outer)]
                if mode == "restricted":
                    options += ["--directory", "reports"]
                s, c, r = run_job(binary, Path(tmp), outer, options)
                ids = {x["id"] for x in c}
                parent = next(x for x in c if x["region"] == {"offset": 0, "length": len(outer)})
                assert s["nested_verified_ranges"] == n and s["outer_verified_ranges"] == 1
                assert sum(x.get("contained_by") == parent["id"] for x in c) == n
                assert all(x.get("contained_by") in ids for x in c if x.get("contained_by"))
                assert s.get("nested_report_only", 0) == (n if mode == "outer" else 0)
                assert s.get("nested_bytes_not_written", 0) == (saved if mode == "outer" else 0)
                if mode == "restricted":
                    assert not r
                else:
                    assert len(r) == (1 if mode == "outer" else n+1)
                    assert sum(x["sha256"] == digest(outer) for x in r) == 1
    if real is None:
        broken = bytearray(outer)
        broken[-1] ^= 1
        with tempfile.TemporaryDirectory() as tmp:
            s, c, r = run_job(binary, Path(tmp), broken, ["--outer-only"])
            assert len(r) == 1 and r[0]["sha256"] == digest(inner)
            assert not any(x.get("contained_by") for x in c)
    print("nested cases, inside ranges and optional bytes avoided", n, saved, flush=True)


def main():
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Use the remote lab with Python assertions enabled")
    parser = argparse.ArgumentParser()
    parser.add_argument("binary", type=Path)
    parser.add_argument("--fixture", type=Path)
    opts = parser.parse_args()
    binary = opts.binary.resolve()
    assert "regular-file" in cli(binary, "capabilities")["sources"]
    gzip_suite(binary)
    nested(binary)
    suite(binary, record())
    if opts.fixture:
        data = opts.fixture.read_bytes()
        assert digest(data) == "c9e482b09f8ffb9bacc154233f5f7a76ea50492573a395aacb8ab91e6a83f0a3"
        suite(binary, data, True)
        nested(binary, data)


if __name__ == "__main__":
    main()

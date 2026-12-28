"""Independent reconstruction of the block stream, legacy index and coverage map."""
from collections import Counter
import copy
import gzip
import json
import os
from pathlib import Path
from random import Random
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from restart import Job, snapshot
from storage import striped

PREFIX = "RAW_FRAGMENTS."
OPT = "--carve-raw-fragments"


def oracle(data, bs, lo=0, hi=None, gaps=(), partial=False):
    hi = len(data) if hi is None else hi
    assert all(lo <= a < a+n <= hi for a, n in gaps)
    files = {k: bytearray() for k in ("bin", "idx", "part", "map")}
    rows = []
    amounts = Counter()
    stats = Counter()

    def append(start, stop, kind):
        assert start < stop
        offset = -1
        if kind in ("data", "part"):
            buf = files["bin" if kind == "data" else "part"]
            offset = len(buf)
            buf.extend(data[start:stop])
        amounts[kind] += stop-start
        if rows:
            assert rows[-1][2] == start
            if rows[-1][0] == kind:
                rows[-1][2] = stop
                return
        rows.append([kind, start, stop, offset])

    for block in range(lo//bs, (hi-1)//bs+1):
        a, b = max(lo, block*bs), min(hi, (block+1)*bs)
        holes = [(max(a, p), min(b, p+n)) for p, n in gaps if p < b and p+n > a]
        stats["blocks"] += 1
        if not holes:
            if any(data[a:b]):
                stats["stored_blocks"] += 1
                files["idx"].extend(f"{block} {len(files['bin'])}\n".encode())
                append(a, b, "data")
            else:
                stats["zero_blocks"] += 1
                append(a, b, "zero")
            continue
        stats["incomplete_blocks"] += 1
        pos = a
        for x, y in holes+[(b, b)]:
            if x != pos:
                kind = ("part" if partial else "withheld") if any(data[pos:x]) else "zero"
                append(pos, x, kind)
            if x < y:
                append(x, y, "gap")
            pos = y
    assert rows[0][1] == lo and rows[-1][2] == hi and sum(amounts.values()) == hi-lo
    for kind, a, b, pos in rows:
        files["map"].extend(f"{kind} {a} {b-a} {pos}\n".encode())
    if not files["part"]:
        del files["part"]
    for key in ("blocks", "stored_blocks", "zero_blocks", "incomplete_blocks"):
        stats[key] += 0
    for key, kind in (("zero", "zero"), ("data", "data"), ("partial", "part"),
                      ("missing", "gap"), ("withheld", "withheld")):
        stats[key+"_bytes"] = amounts[kind]
    stats.update(index_bytes=len(files["idx"]), map_bytes=len(files["map"]))
    return {PREFIX+k: bytes(v) for k, v in files.items()}, dict(stats)


def audit(folder, report, data, bs, *, lo=0, hi=None, gaps=(), partial=False, artifacts=()):
    hi = len(data) if hi is None else hi
    want, counts = oracle(data, bs, lo, hi, gaps, partial)
    r, s = report["raw_fragments"], report["summary"]
    assert r["view_id"] and r["block_size"] == bs and r["region"] == {"offset": lo, "length": hi-lo}
    assert {k: r[k] for k in counts} == counts, (r, counts)
    assert len(want) == s["raw_files"] == len(r["receipts"])
    assert s["raw_written"] == sum(map(len, want.values()))
    assert s["written"] == s["raw_written"]+sum(map(len, artifacts))
    assert s["delivered"] == len(artifacts) and s["unscanned"] == 0 and s["scanned"] == hi-lo
    assert s["status"] == ("partial" if gaps else "completed"), s
    for receipt in r["receipts"]:
        name = receipt["file"]
        assert receipt["verified"] and receipt["candidate_id"].startswith("raw-")
        assert receipt["logical"] == dict(offset=0, length=len(want[name]))
        file = folder/name
        assert file.is_file() and not file.is_symlink()
        assert file.read_bytes() == want[name] and digest(want[name]) == receipt["sha256"]
    extra = report.get("receipts") or []
    assert sorted((folder/x["file"]).read_bytes() for x in extra) == sorted(artifacts)
    assert sorted(snapshot(folder)) == sorted([*want, *(x["file"] for x in extra)])
    # Independently traverse the two-column index backwards from EOF.
    end = len(want[PREFIX+"bin"])
    rows = (folder/(PREFIX+"idx")).read_text().splitlines()
    assert len(rows) == counts["stored_blocks"]
    for row in reversed(rows):
        block, at = map(int, row.split())
        a, b = max(lo, block*bs), min(hi, (block+1)*bs)
        assert end-at == b-a > 0 and any(data[a:b])
        assert want[PREFIX+"bin"][at:end] == data[a:b]
        end = at
    assert end == 0
    return want


def direct(exe, data, bs, *, lo=0, hi=None, gaps=(), partial=False, window=4093,
           extra=(), artifacts=(), fail=False, partition=0, default=False):
    hi = len(data) if hi is None else hi
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        src, work, out = [root/k for k in ("src", "work", "out")]
        src.write_bytes(data)
        src.chmod(0o400)
        work.mkdir()
        out.mkdir()
        flags = [OPT, "--window", window, *extra]
        if not default:
            flags += ["--blocksize", bs]
        if partial:
            flags.append("--allow-partial")
        if partition:
            flags += ["--partition", partition]
        else:
            flags += ["--read", f"{lo}:{hi-lo}"]
        for x, n in gaps:
            flags += ["--gap", f"{x}:{n}"]
        p = cli(exe, "plan", "--work", work, "--output", out, "--source", src, *flags)
        assert p["request"]["raw_block_size"] == bs and "+raw-blocks/1" in p["algorithm"]
        plan = root/"plan.json"
        args = ("--plan", plan, "--approve", p["id"])
        bad = copy.deepcopy(p)
        bad["request"]["raw_block_size"] = 1024 if bs == 512 else 512
        plan.write_text(json.dumps(bad))
        cli(exe, "run", *args, fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())
        plan.write_text(json.dumps(p))
        s = cli(exe, "run", *args, fail=fail)
        assert src.read_bytes() == data and src.stat().st_mode & 0o777 == 0o400
        if fail:
            assert not snapshot(out), "no partial output under insufficient write grant"
            return
        args_query = ("--job", p["id"], "--work", work)
        report = cli(exe, "query", *args_query)
        assert report["summary"] == s
        folder = out/("job-"+p["id"])
        files = audit(folder, report, data, bs, lo=lo, hi=hi, gaps=gaps, partial=partial, artifacts=artifacts)
        if "--max-read" not in flags:
            before = snapshot(folder)
            cli(exe, "resume", *args)
            again = cli(exe, "query", *args_query)
            for field in ("raw_fragments", "candidates", "receipts"):
                assert again.get(field) == report.get(field)
            assert before == snapshot(folder)
        return files, s


def previous(old, data, bs):
    with TemporaryDirectory() as tmp:
        src, out = Path(tmp)/"input", Path(tmp)/"out"
        src.write_bytes(data)
        src.chmod(0o400)
        proc = subprocess.run([old, src, "--recover", out, "--json", "--blocksize", str(bs), OPT],
                              capture_output=True, timeout=60)
        assert proc.returncode == 0 and src.read_bytes() == data
        assert src.stat().st_mode & 0o777 == 0o400
        result = {}
        for suffix in ("idx", "bin"):
            file = out/(PREFIX+suffix)
            assert file.is_file() and not file.is_symlink()
            result[file.name] = file.read_bytes()
        return result


def baselines(exe, old):
    zipped = gzip.compress(Random(45).randbytes(153109), mtime=0)
    for bs in (512, 1024, 2048, 4096, 65536):
        data = (bytes(bs)+zipped+bytes(-len(zipped) % bs)+bytes(bs*3)+b"\x07"
                + bytes(bs-1)+bytes(3*bs-1)+b"\xa1"+bytes(bs))
        expected, s = direct(exe, data, bs, extra=["--driver", "gzip"], artifacts=[zipped])
        files, raw = direct(exe, data, bs)
        assert files == expected and raw["read_bytes"] == len(data)+len(files[PREFIX+"bin"])
        assert s["delivered"] == 1 and not raw["delivered"]
        tail = b"x"+bytes(290)+b"y"
        longer, stats = direct(exe, data+tail, bs)
        assert longer[PREFIX+"bin"] == expected[PREFIX+"bin"]+tail
        if old:
            full = previous(old, data, bs)
            truncated = previous(old, data+tail, bs)
            # The frozen tool skipped the sector with the gzip header
            # and stopped before an incomplete tail. Compare every byte
            # it delivered at its original location, including successors.
            assert full == truncated
            def original_blocks(files):
                rows = [tuple(map(int, s.split())) for s in files[PREFIX+"idx"].splitlines()]
                assert [p for _, p in rows] == list(range(0, len(files[PREFIX+"bin"]), bs))
                assert len({i for i, _ in rows}) == len(rows)
                return {i: files[PREFIX+"bin"][p:p+bs] for i, p in rows}
            old_blocks, new_blocks = original_blocks(full), original_blocks(expected)
            assert set(new_blocks)-set(old_blocks) == {1}
            assert new_blocks[1] == zipped[:bs]
            assert all(new_blocks[i] == b == data[i*bs:(i+1)*bs] for i, b in old_blocks.items())
            # Aligned data with no file header has the same legacy layout.
            plain = bytes(bs)+bytes([0xab])*bs+bytes(bs)+bytes(bs-1)+b"Y"+bytes(bs)
            actual, _ = direct(exe, plain, bs)
            for name, content in previous(old, plain, bs).items():
                assert content == actual[name], (bs, name)
        print("FC08 aligned", bs, len(data), len(files[PREFIX+"bin"]),
              len(files[PREFIX+"idx"].splitlines()), "rows, raw and gzip, tail", len(tail), flush=True)


def boundaries(exe):
    direct(exe, b"\0", 512)
    direct(exe, b"x", 512)
    direct(exe, bytes(5279), 4096, default=True)
    direct(exe, bytes(4544), 1024, gaps=[(0, 4544)], partial=True)
    data = Random(388).randbytes(6359)
    lo, hi = 27, len(data)-3
    gaps = [(lo, 2), (201, 87), (512, 513), (1440, 2), (1459, 87), (2400, 2900), (hi-1, 1)]
    for allow in (True, False):
        for bs in (512, 4096, 65536):
            direct(exe, data, bs, lo=lo, hi=hi, gaps=gaps, partial=allow, window=127)
    direct(exe, data, 1024, lo=lo, hi=hi, window=1)
    raw, stats = direct(exe, data, 512)
    size = stats["written"]
    direct(exe, data, 512, extra=["--max-write", size])
    direct(exe, data, 512, extra=["--max-write", size-1], fail=True)
    direct(exe, data, 512, extra=["--max-read", len(data)-1], fail=True)
    direct(exe, data, 512, extra=["--max-read", len(data)*2])
    print("FC08 short and all-zero, all missing, seven gaps, windows, exact and insufficient budgets", flush=True)


def restrictions(exe):
    tests = [[OPT, "--blocksize", v] for v in (0, -512, 256, 513, 70000)]
    tests.extend([["--blocksize", 512], [OPT, "--driver", "ext4"], [OPT, "--driver", "ntfs"],
                  [OPT, "--list-only"], [OPT, "--directory", "docs"], [OPT, "--match-sha256", "a"*64],
                  [OPT, "--include-live"], [OPT, "--driver", "jpeg", "--outer-only"],
                  [OPT, "--layout"], [OPT, "--inspect-md"], [OPT, "--inspect-lvm"],
                  [OPT, "--find-volumes"], [OPT, "--save-index"]])
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        source, work, output = [root/name for name in ("source", "work", "output")]
        source.write_bytes(b"T"*65536)
        source.chmod(0o400)
        work.mkdir()
        output.mkdir()
        for flags in tests:
            cli(exe, "plan", "--source", source, "--work", work, "--output", output, *flags, fail=True)
            assert not any(work.iterdir()) and not any(output.iterdir())
    print("FC08 rejected", len(tests), "unrelated grants and invalid sizes", flush=True)



def partitions(exe):
    from partitions import make_table, MIB
    for scheme, key in (("dos", "83"), ("gpt", "linux")):
        disk, _ = make_table(512, scheme, f"start=2048,size=4096,type={key}\n"
                             f"start=8192,size=4096,type={key}\n", size=8*MIB)
        disk[MIB:MIB+1501] = b"A"*1501
        disk[3*MIB-33:3*MIB] = b"B"*33
        disk[4*MIB:4*MIB+1501] = b"C"*1501
        direct(exe, bytes(disk), 1024, lo=MIB, hi=3*MIB, partition=1)
    print("FC08 MBR and GPT selected partition only", flush=True)


def resume(exe, worker):
    raw = Random(201).randbytes(256*1024)
    data = raw[:65536]+bytes(65536)+raw[131072:]
    losses = [(3219, 38), (6117, 25)]
    flags = [OPT, "--blocksize", 4096, "--window", 901, "--allow-partial"]
    for start, size in losses:
        flags.extend(["--gap", f"{start}:{size}"])
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root, data, 512, 4)
        sources = {Path(m["path"]): digest(Path(m["path"]).read_bytes()) for m in spec["members"]}
        expected = None
        n = 0
        trials = [("run", False), ("created", False), ("validated", False)]
        trials += [(stage, second) for stage in ("reserved", "writing", "intent", "published", "receipt")
                   for second in (False, True)]
        trials.append(("done", False))
        for i, (stage, second) in enumerate(trials):
            job = Job(exe, worker, root/f"j{i}", spec, flags)
            p = job.plan()
            if stage == "run":
                job.call("run", p)
            else:
                job.stop(p, stage, second=second)
                job.call("resume", p)
                n += 1
            report = job.report(p)
            files = audit(job.output(p), report, data, 4096, gaps=losses, partial=True)
            if expected is None:
                expected = report["raw_fragments"]
            assert report["raw_fragments"] == expected
            assert len(files) == 4 and files[PREFIX+"part"]
            before = snapshot(job.output(p))
            job.call("resume", p)
            assert before == snapshot(job.output(p))
            assert job.report(p)["raw_fragments"] == expected
        # Original and index are independently verified on every resume.
        for suffix in ("bin", "idx", "map", "part"):
            job = Job(exe, worker, root/("changed-"+suffix), spec, flags)
            p = job.plan()
            job.call("run", p)
            file = job.output(p)/(PREFIX+suffix)
            content = file.read_bytes()
            file.write_bytes(bytes([content[0] ^ 1])+content[1:])
            before = snapshot(job.output(p))
            job.call("resume", p, fail=True)
            assert snapshot(job.output(p)) == before
        for kind in ("existing", "link"):
            job = Job(exe, worker, root/kind, spec, flags)
            p = job.plan()
            job.stop(p, "intent")
            name = job.output(p)/(PREFIX+"bin")
            if kind == "link":
                name.symlink_to(next(iter(sources)))
            else:
                name.write_bytes(b"prior")
            job.call("resume", p, fail=True)
            assert name.is_symlink() if kind == "link" else name.read_bytes() == b"prior"
        assert all(digest(src.read_bytes()) == h for src, h in sources.items())
        print("FC08 four sources", n, "process exits, four changed outputs and two name conflicts", flush=True)


def large(exe):
    # More than 2**18 alternations force a compact block bitmap. Count
    # the reads to distinguish a sequential data pass from either repeated scans or random reads.
    row = b"x"*512+bytes(512)
    data = row*((1 << 17)+3)
    files, s = direct(exe, data, 512, window=32768)
    assert s["read_bytes"] == 2*len(data), s
    assert files[PREFIX+"bin"] == b"x"*(len(data)//2)
    print("FC08 alternating", len(data)//512, "blocks", len(data), "bytes, bitmap read", s["read_bytes"], flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Use the designated lab with assertions enabled")
    exe = sys.argv[1]
    baselines(exe, sys.argv[2] if len(sys.argv) > 2 else None)
    boundaries(exe)
    restrictions(exe)
    if os.getenv("DRE_RAW_LARGE") == "1":
        partitions(exe)
        large(exe)
    if worker := os.environ.get("DRE_RESTART_TEST"):
        resume(exe, Path(worker))

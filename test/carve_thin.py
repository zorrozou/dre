"""IT03d. Classify carved objects against the selected snapshot's allocation map."""
import argparse
from hashlib import sha256, shake_256
import json
import os
from pathlib import Path
import re
from struct import pack
from tempfile import TemporaryDirectory
from zlib import compress, crc32

from classic_scope import NAMES
from ext4 import tool
from fsranges import fingerprint
from lvm import M, PE
from mdten import compare
from parity import encode
from pictures import chunk as png_chunk
from restart import Job, compare as same_report
from stack_support import inputs, placement
from thin_scope import observed
from thin_stack import address, check_part, coverage, restrict, write_pool
from trace_reads import IncompleteTrace, complete_copy, trace
from xfsdevices import require_lab

DRIVERS = ("--driver", "ext4", "--driver", "lucene", "--driver", "png")
OPTIONS = ("--free-carves-only", "--allow-partial", "--join-fragments", "--jobs", "4")
LENGTH = 32*M


def picture(name):
    pixels = shake_256(name.encode()).digest(384*384)
    data = b"".join(b"\x00"+pixels[j:j+384] for j in range(0, len(pixels), 384))
    header = pack(">IIBBBBB", 384, 384, 8, 0, 0, 0, 0)
    return (b"\x89PNG\r\n\x1a\n"+png_chunk(b"IHDR", header)
            +png_chunk(b"IDAT", compress(data, 0))+png_chunk(b"IEND", b""))


def record(name):
    codec = b"Lucene90CompoundData"
    data = pack(">IB", 0x3FD76C17, len(codec))+codec+pack(">I", 0)+bytes(range(16))+bytes(1)
    data += shake_256(name.encode()).digest(2*PE+531)
    data += pack(">II", 0xC02893E8, 0)
    return data+pack(">Q", crc32(data))


def fixture(root):
    disk = root/"ext4"
    with disk.open("xb") as f:
        f.truncate(LENGTH)
    tool("mkfs.ext4", "-q", "-F", "-b", "4096", disk)
    target = root/"frame"
    views = {}
    expected = {}
    first = None
    for name in ("prior", "later", "base"):
        frame = picture("new" if name == "base" else "old")
        if name == "later":
            tool("debugfs", "-w", "-R", "rm /frame", disk)
        else:
            target.write_bytes(frame)
            tool("debugfs", "-w", "-R", f"write {target} /frame", disk)
        image = bytearray(disk.read_bytes())
        assert image.count(frame) == 1
        pos = image.index(frame)
        if first is None:
            first = pos
        assert pos == first and pos%4096 == 0
        info = tool("dumpe2fs", disk).decode()
        bitmap = int(re.search(r"Block bitmap at (\d+)", info)[1])*4096
        ranges = re.search(r"^  Free blocks: (.*)$", info, re.M)[1]
        free = set()
        for a, b in re.findall(r"(\d+)(?:-(\d+))?", ranges):
            free.update(range(int(a), int(b or a)+1))
        space = "free" if name == "later" else "used"
        # The second picture and the Lucene record are injected into
        # known free space only on unmounted copies of the three views.
        objects = {
            pos: ("png", frame, space),
            23*M-5: ("png", picture("unchanged"), "free"),
            27*M-2: ("lucene", record(name), "free"),
        }
        for off, (_, body, status) in objects.items():
            assert all((j in free) == (status == "free")
                       for j in range(off//4096, (off+len(body)+4095)//4096))
            if off != pos:
                assert not any(image[off:off+len(body)])
                image[off:off+len(body)] = body
        views[name] = bytes(image)
        expected[name] = objects
    return views, expected, bitmap, first


def signature(report):
    return [(x["driver"], x["region"], x["grade"], x["provenance"], x["readable"],
             x["disposition"], x.get("carve_space", {}).get("state"))
            for x in report["candidates"]]


def base_case(exe, root, image, losses):
    path = root/"flat"
    if not path.exists():
        path.write_bytes(image)
        path.chmod(0o400)
    gaps = [dict(offset=a, length=b-a) for a, b in losses]
    spec = dict(members=[dict(id="plain", path=str(path), gaps=gaps)], target="plain")
    with TemporaryDirectory(dir=root) as td:
        job = Job(exe, None, Path(td), spec, DRIVERS)
        plan = job.plan(*OPTIONS)
        job.call("run", plan)
        ref = job.report(plan)
        assert path.read_bytes() == image
        return signature(ref), job.files(plan, ref), ref["summary"]["status"]


def validate(report, parts, expected, name, first, losses, mode, context):
    items = report["candidates"]
    assert len(items) == 3+(name == "later")
    fs = [x for x in items if x["driver"] == "ext4"]
    carved = {x["region"]["offset"]: x for x in items if x["driver"] != "ext4"}
    assert carved.keys() == expected.keys() and len(fs) == (name == "later")
    receipts = {x["id"]: [] for x in items}
    assert len(receipts) == len(items)
    for r, payload in zip(report.get("receipts") or [], parts, strict=True):
        assert r["verified"] and sha256(payload).hexdigest() == r["sha256"]
        assert r["logical"]["length"] == len(payload)
        receipts[r["candidate_id"]].append((r["logical"]["offset"], payload))
    used = set()
    for item in items:
        file = item["driver"] == "ext4"
        pos = first if file else item["region"]["offset"]
        fmt, body, allocation = expected[pos]
        assert item["storage_version"] == report["lvm_assemblies"][0]["storage_version"]
        assert item["region"]["length"] == len(body)
        state = ""
        if file:
            assert item["file"]["status"] == "deleted" and item["file"]["size"] == len(body)
            assert not item.get("carve_space")
            if mode == "map":
                assert item["readable"] == 0 and item["grade"] == "partial"
                assert item["disposition"] == "withheld" and not receipts[item["id"]]
                unknown, = item["content"]
                assert unknown["state"] == "missing" and unknown["length"] == len(body)
                assert not unknown.get("mapping") and not unknown.get("source_id")
                continue
        else:
            assert item["driver"] == fmt
            state = "unknown" if mode == "map" else "claimed" if fs and pos == first else allocation
            actual = item["carve_space"]
            assert actual["driver"]["name"] == "ext4" and actual["state"] == state
            if state != "free":
                assert actual["blocker"]["length"] > 0
        holes = [(a-pos, b-pos) for a, b in losses if pos <= a < b <= pos+len(body)]
        cursor = 0
        gaps = []
        for part in item["content"]:
            assert cursor == part["offset"] and part["length"] > 0
            used.update(check_part(part, pos, *context))
            end = cursor+part["length"]
            if part["state"] == "missing":
                if gaps and gaps[-1][1] == cursor:
                    gaps[-1] = gaps[-1][0], end
                else:
                    gaps.append((cursor, end))
            cursor = end
        assert cursor == len(body) and gaps == holes
        assert item["readable"] == len(body)-sum(b-a for a, b in holes)
        assert item["grade"] == ("partial" if holes else "mapped" if file else "verified")
        outputs = []
        if not file and state != "free":
            assert item["disposition"] == "withheld"
        elif holes:
            assert item["disposition"] == "fragments"
            (a, b), = holes
            outputs = [(0, body[:a]), (b, body[b:])]
        else:
            assert item["disposition"] == ("mapped" if file else "complete")
            outputs = [(0, body)]
        assert receipts[item["id"]] == outputs
    if fs:
        hit, = fs
        other = carved[first]
        for a, b in ((hit, other), (other, hit)):
            if mode in ("map", "frame"):
                assert not a.get("correlation")
            else:
                link = a["correlation"]
                assert link["result"] == "passed" and link["format"] == "png" and link["other_id"] == b["id"]
    return used


def select(exe, root, spec, name, expected, first, parts):
    job = Job(exe, None, root/"select", spec, DRIVERS)
    preview = job.plan("--report-only", *OPTIONS[:2])
    info = job.call("run", preview)
    assert info["report_only"] and info["preview"]["bytes"] == sum(map(len, parts))
    assert info["preview"]["files"] == len(parts)
    assert not job.output(preview).exists() and not job.report(preview).get("receipts")

    def selected(body, *extra):
        flags = (*OPTIONS[:1], "--match-sha256", sha256(body).hexdigest(), *extra)
        plan = job.plan(*flags)
        job.call("run", plan)
        return job.files(plan, job.report(plan))

    for view in NAMES:
        body = record(view)
        assert selected(body) == ([body] if view == name else [])
    frame = expected[first][1]
    assert selected(frame) == ([frame] if name == "later" else [])
    assert not selected(record(name), "--directory", "elsewhere")
    print("IT03d select", name, len(parts), info["preview"]["bytes"], 5, flush=True)


def resume(exe, root, spec, report, parts):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    stages = ("created", "probe", "validated", "published", "receipt", "done")
    for stage in stages:
        job = Job(exe, worker, root/stage, spec, DRIVERS)
        plan = job.plan(*OPTIONS)
        job.stop(plan, stage)
        for _ in range(2):
            job.call("resume", plan)
            current = job.report(plan)
            same_report(current, report)
            assert job.files(plan, current) == parts
    print("IT03d exits", len(stages), len(parts), sum(map(len, parts)), flush=True)


def exercise(exe, root, image, expected, bitmap, first, name, pool, blocks, level, layout, chunk, mode, reference, cache):
    tables, roots, positions, disk = pool
    device = NAMES.index(name)+1
    table = tables[device]
    logical = 27*M+PE+101
    if mode == "frame":
        logical = first+PE+101
    if mode == "png":
        logical = 23*M+PE+101
    if mode == "map":
        logical = bitmap+7
    if mode == "other":
        sibling = tables[device%3+1]
        assert table[logical//PE] != sibling[logical//PE]
        physical = address(sibling, logical)
    else:
        physical = address(table, logical)
    _, slot, p, q, off, data = placement(level, layout, chunk, physical)
    assert physical%chunk+73 <= chunk
    absent = (slot,) if level == 5 else (slot, p)
    if mode == "both":
        assert level == 6
        absent = tuple(data)
    parity = p if level == 5 else q
    faults = {} if mode in ("whole", "both") else {f"leaf{parity}": [(off, 73)]}
    losses, rebuilt, zero = coverage(0, len(image), table, level, layout, chunk, absent, faults)
    assert rebuilt and zero and losses == ([] if mode in ("whole", "other", "both") else [(logical, logical+73)])
    spec, limits = inputs(root, blocks, len(disk), name, len(image), level, layout, chunk, absent, faults)
    dropped = restrict(spec, limits, tables, table)
    before = fingerprint(spec)
    job = Job(exe, None, root/"job", spec, DRIVERS)
    plan = job.plan(*OPTIONS)
    result = trace(exe, root, job.root/(plan["id"]+".json"), plan["id"], list(limits))
    assert result.returncode == 0, result.stderr[:200]
    total, calls, detached = observed(root, limits)
    report = job.report(plan)
    summary = report["summary"]
    parts = job.files(plan, report)
    assert summary == json.loads(result.stdout) and total == summary["read_bytes"] and calls
    proof, = report["lvm_assemblies"]
    info = proof["thin"]
    assert proof["lv"] == name and info["device_id"] == device
    assert info.get("origin", "") == ("" if name == "base" else "base")
    assert info["device_root"] == roots[device] and info["chunk"] == PE
    assert info["observed_mappings"] == info["declared_mappings"] == len(table)
    assert info["unknown_logical_blocks"] == info["unverified_allocations"] == 0
    assert len(report["assemblies"]) == 1
    compare(job.root, report, image, losses, rebuilt=rebuilt, zero=zero)
    if tuple(losses) not in cache:
        cache[tuple(losses)] = base_case(exe, reference, image, losses)
    flat, original, status = cache[tuple(losses)]
    assert signature(report) == flat and parts == original and summary["status"] == status
    context = spec, table, positions[device], level, layout, chunk, absent, faults
    methods = validate(report, parts, expected, name, first, losses, mode, context)
    assert (bool(losses) and mode != "map") == ("parity-unavailable" in methods)
    if mode == "both":
        assert "raid-pq" in methods
    if level == 6 and layout == 3 and mode == "whole":
        select(exe, root, spec, name, expected, first, parts)
    if level == 6 and layout == 3 and mode == "frame" and name == "later":
        resume(exe, root, spec, report, parts)
    assert fingerprint(spec) == before
    if detached:
        raise IncompleteTrace
    print("IT03d complete", level, layout, name, mode, len(parts), summary["written"], rebuilt, zero,
          sum(b-a for a, b in losses), dropped, total, calls, ",".join(sorted(methods)), flush=True)


def main(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        views, expected, bitmap, first = fixture(root)
        pool = write_pool(root, [views[n] for n in NAMES], True)
        for name in ("prior", "later", "base"):
            reference = root/name
            reference.mkdir()
            cache = {}
            for level, layout, chunk in ((5, 0, 8192), (5, 2, 16384), (6, 1, 32768), (6, 3, 8192)):
                blocks = encode(pool[-1], level, layout, level-2, chunk)
                modes = ["whole", "frame", "png", "lucene", "map", "other"]
                if level == 6:
                    modes.append("both")
                for mode in modes:
                    def run():
                        with TemporaryDirectory(dir=root) as folder:
                            exercise(exe, Path(folder), views[name], expected[name], bitmap, first,
                                     name, pool, blocks,
                                     level, layout, chunk, mode, reference, cache)
                    complete_copy(run)
            print("IT03d image", name, len(cache), first, bitmap, flush=True)
            (reference/"flat").unlink()


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    main(parser.parse_args().exe.resolve(strict=True))

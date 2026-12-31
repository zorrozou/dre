"""NT03d. Resident $I30 labels are hints, never directory authority."""
from collections import Counter
from hashlib import sha256, shake_256
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from ext4 import kernel_image
from ntfs import layout
from ntlist import job, raw_attrs
from nttable import active, bit, fix, physical
from preview import Pair
from restart import Job, compare
from trace_reads import CALL, audit, complete_copy, records, trace
from xfsphases import require_lab

LIVE = ("--driver", "ntfs", "--include-live")
NAMES = {0: {"analysis", "copy"}, 1: {"résumé"}, 2: {"文件"}}


def payload(group, i):
    return shake_256(f"{group}-{i}".encode()).digest(12447 if i == 0 else 97+i)


def field(raw, pos, n=2):
    return int.from_bytes(raw[pos:pos+n], "little")


def rewrite(raw, pos, record):
    raw[pos:pos+len(record)] = fix(record)


def obscure(source, ids, group, numbers):
    out = bytearray(source)
    for i in numbers:
        pos, record, attrs = raw_attrs(source, ids[f"{group}-{i}"])
        removed = set()
        for off, a in attrs:
            if field(a, 0, 4) != 0x30:
                continue
            at = off+field(a, 20)
            n = record[at+64]*2
            removed.add(record[at+66:at+66+n].decode("utf-16le"))
            # Damage only the length and actual filename bytes. Leave
            # the parent reference and both allocation records intact.
            record[at+64] = 0
            record[at+66:at+66+n] = bytes(n)
        assert removed == NAMES[i], removed
        rewrite(out, pos, record)
    return bytes(out)


def read_root(source, ids, group):
    pos, record, attrs = raw_attrs(source, ids[group])
    off, index = [(at, a) for at, a in attrs if field(a, 0, 4) == 0x90][0]
    value = off+field(index, 20)
    at = value+16+field(record, value+16, 4)
    entries = {}
    while not field(record, at+12) & 2:
        n = field(record, at+8)
        assert n >= 88 and at+n <= len(record)
        size = 2*record[at+80]
        label = record[at+82:at+82+size].decode("utf-16le")
        assert label not in entries
        entries[label] = at
        at += n
    return pos, record, off, value, entries, at


def validate(report, ids, positions, before=False):
    by_id = {int(x["file"]["key"]["object"]): x for x in report["candidates"]}
    total = 0
    assert len(by_id) == len(report["candidates"])
    for i, expected in NAMES.items():
        x = by_id[ids[f"small-{i}"]]
        f = x["file"]
        assert f["status"] == "live" and f["size"] == len(payload("small", i))
        assert x["provenance"] == "unknown"
        links = f.get("links", [])
        if before:
            assert not links
            continue
        assert {l["path"] for l in links} == {"small/"+s for s in expected}
        assert len(links) == len(expected)
        for link in links:
            assert not link["proven"] and link["visibility"] == "unknown"
            name = link["path"].split("/")[1]
            assert link["reason"].startswith(f"resident $I30 entry at FILE offset {positions[name]},")
            assert link["parent"].split("-")[0] == str(ids["small"])
            total += 1
    return total


def observations(exe, raw, ids, positions, before):
    pos = raw.index(payload("small", 0))
    end = pos+len(payload("small", 0))
    assert raw.count(payload("small", 0)) == 1
    with TemporaryDirectory() as td:
        p = Pair(exe, Path(td), raw)
        plan = p.plan(*LIVE, "--list-only")
        request = p.root/"inspect.json"
        request.write_text(json.dumps(plan))
        result = trace(exe, p.root, request, plan["id"], [p.src])
        assert result.returncode == 0, result.stderr[:120]
        report = cli(exe, "query", *p.ref(plan))
        assert json.loads(result.stdout) == report["summary"]
        assert not report.get("receipts")
        validate(report, ids, positions, before)
        lines = list(records(p.root))
        total, calls = audit(lines, [(0, pos), (end, len(raw))], report["summary"]["read_bytes"], 0)
        assert p.src.read_bytes() == raw
        return total, calls, Counter(CALL.fullmatch(line).groups() for line in lines)


def indexed(exe, raw, ids, worker, group, options, verify, total, label):
    key = str(ids[group+"-0"])
    target = payload(group, 0)
    with TemporaryDirectory() as td:
        root = Path(td)
        path = root/"image"
        path.write_bytes(raw)
        path.chmod(0o400)
        spec = dict(members=[dict(id="disk", path=str(path))], target="disk")
        j = Job(exe, worker, root/"lookup", spec, (*LIVE, *options))
        src = j.plan("--list-only", "--save-index")
        data = j.call("run", src)
        saved = j.preserve(src)
        assert verify(saved[0]) == total
        args = ("--from-index", data["index_id"])
        extra = ("--object", key, "--directory", "small") if options else ("--directory", "small")
        if options:
            j.args = LIVE
            refused = j.plan(*args, "--object", key)
            j.call("run", refused, fail=True)
            assert not j.output(refused).exists() and j.preserve(src) == saved
            j.args = (*LIVE, *options)
        for filt in (extra, ("--object", key, "--directory", group),
                     ("--object", key, "--directory", group, "--match-sha256", sha256(target).hexdigest()),
                     ("--object", key), ("--object", key, "--match-sha256", sha256(target).hexdigest())):
            plan = j.plan(*args, *filt)
            assert j.call("run", plan)["reused_index"] == data["index_id"]
            result = j.report(plan)
            assert j.files(plan, result) == ([] if "--directory" in filt else [target])
            if "--directory" not in filt:
                hit, = result["candidates"]
                assert len(hit["file"]["links"]) == 2 and hit["provenance"] == "unknown"
                assert all(not l["proven"] for l in hit["file"]["links"])
            assert j.preserve(src) == saved
        if worker:
            stages = ("created", "index-loaded", "validated", "published", "receipt", "done")
            control = None
            for stage in ("run", *stages):
                run = Job(exe, worker, root/stage, spec, (*LIVE, *options))
                source = run.plan("--list-only", "--save-index")
                index = run.call("run", source)["index_id"]
                earlier = run.preserve(source)
                plan = run.plan("--from-index", index, "--object", key)
                if stage == "run":
                    run.call("run", plan)
                    control = run.report(plan)
                else:
                    run.stop(plan, stage)
                for _ in range(2):
                    run.call("resume", plan)
                    current = run.report(plan)
                    compare(current, control)
                    assert run.files(plan, current) == [target]
                    assert run.preserve(source) == earlier
            print(label, "exits", len(stages), len(target), flush=True)
        assert path.read_bytes() == raw


def boundaries(exe, raw, ids):
    pos, record, off, root, entries, last = read_root(raw, ids, "small")
    target = entries["résumé"]
    key = str(ids["small-1"])
    assert field(record, target, 6) == int(key)
    # No malformed directory or change to the binding may authorize
    # delivery. An unrelated, independently identified file stays usable.
    def check(source, *extra):
        r, parts = job(exe, source, "--object", key, *extra)
        assert parts == [payload("small", 1)]
        hit, = r["candidates"]
        assert hit["provenance"] == "unknown" and not hit["file"].get("links"), hit.get("file")
        assert r["receipts"][0]["verified"]

    mutants = [off+24, root, root+4, root+8, root+12, root+13, root+16,
               root+20, root+24, root+28, target, target+6, target+8, target+10,
               target+12, target+14, target+16, target+22, target+80, target+81,
               last, last+8, last+10, last+12, last+14]
    for at in mutants:
        image = bytearray(raw)
        b = bytearray(record)
        b[at] ^= 0x80 if at == target+81 else 1
        rewrite(image, pos, b)
        check(bytes(image))
    image = bytearray(raw)
    image[68] = 0
    check(bytes(image))
    check(raw, "--gap", f"{pos+511}:1")
    opened, child, attrs = raw_attrs(raw, ids["small-1"])
    leaf, = [off+field(a, 20) for off, a in attrs if field(a, 0, 4) == 0x30]
    for at in (leaf, leaf+6):
        image = bytearray(raw)
        copy = bytearray(child)
        copy[at] ^= 1
        rewrite(image, opened, copy)
        check(bytes(image))

    # The missing range must stay missing regardless of a recovered
    # filename. Verify both sides against the original nonresident data.
    key = str(ids["small-0"])
    body = payload("small", 0)
    at = raw.index(body)
    gap = ("--gap", f"{at+503}:73")
    assert not job(exe, raw, "--object", key, *gap)[1]
    r, parts = job(exe, raw, "--object", key, *gap, "--allow-partial", "--join-fragments")
    hit, = r["candidates"]
    assert hit["grade"] == "partial" and len(hit["file"]["links"]) == 2
    assert not any(l["proven"] for l in hit["file"]["links"])
    assert [r["logical"]["offset"] for r in r["receipts"]] == [0, 576]
    assert parts == [body[:503], body[576:]]
    assert not job(exe, raw, "--object", key, *gap, "--allow-partial", "--directory", "small")[1]
    print("NT03d controls", len(mutants)+4, len(parts), sum(map(len, parts)), flush=True)


def detached(exe, source, ids, cluster, group="small", options=(), label="NT03d"):
    # A separate, synthetic interrupted update. Only the record bitmap
    # and flags for two in-record payloads change. Keep the live index
    # as evidence of the inconsistency, never as an authorization.
    _, _, attrs = raw_attrs(source, 0)
    bitmap, = [a for _, a in attrs if field(a, 0, 4) == 0xb0]
    start, _ = physical(bitmap)
    start *= cluster
    changed = bytearray(source)
    for i in (1, 2):
        no = ids[f"{group}-{i}"]
        pos, rec, attrs = raw_attrs(source, no)
        data, = [a for _, a in attrs if field(a, 0, 4) == 0x80]
        assert data[8] == 0 and field(rec, 22) == 1 and active(source, start, no)
        rec[22] = 0
        rec[18:20] = bytes(2)
        rewrite(changed, pos, rec)
        bit(changed, start, no, 0)
    lost = bytes(changed)
    result, values = job(exe, lost, *options, live=False)
    assert sorted(values) == sorted(payload(group, i) for i in (1, 2))
    assert len(result["candidates"]) == 2
    for hit in result["candidates"]:
        f = hit["file"]
        assert f["status"] == "deleted" and hit["provenance"] == "unknown"
        i, = [n for n in (1, 2) if ids[f"{group}-{n}"] == int(f["key"]["object"])]
        hint, = f["links"]
        assert not hint["proven"] and hint["visibility"] == "unknown"
        prefix = "" if group == "root" else group+"/"
        assert hint["path"] == prefix+next(iter(NAMES[i]))
    assert not job(exe, lost, *options, "--directory", group, live=False)[1]
    # Sequence mismatch on either side of the association hides that
    # hint. The content itself still has a complete resident mapping.
    for i in (1, 2):
        no = ids[f"{group}-{i}"]
        pos, rec, _ = raw_attrs(lost, no)
        rec[16] ^= 0x40
        one = bytearray(lost)
        rewrite(one, pos, rec)
        other, got = job(exe, bytes(one), *options, "--object", str(no), live=False)
        assert got == [payload(group, i)]
        hit, = other["candidates"]
        assert not hit["file"].get("links")
    print(label, "detached", cluster, len(values), sum(map(len, values)), flush=True)


def exercise(exe, cluster, prior):
    ids = {}
    raw = kernel_image("ntfs-names-"+str(cluster), ids)
    assert len(raw) == 64 << 20 and layout(raw)[1] == cluster
    expected = [payload("small", i) for i in NAMES]
    wide = [payload("wide", i) for i in range(144)]
    _, _, _, _, positions, _ = read_root(raw, ids, "small")
    assert set(positions) == set().union(*NAMES.values())
    clean, full = job(exe, raw)
    assert len(clean["candidates"]) == len(full) == 147 and sorted(full) == sorted(expected+wide)
    live, values = job(exe, raw, "--directory", "small")
    assert sorted(values) == sorted(expected)
    assert sum(l["proven"] for x in live["candidates"] for l in x["file"].get("links", [])
               if l["path"].startswith("small/")) == 4
    altered = obscure(raw, ids, "small", NAMES)
    report, got = job(exe, altered)
    assert sorted(got) == sorted(full)
    assert report["receipts"] == clean["receipts"]
    hints = validate(report, ids, positions)
    assert job(exe, altered, "--directory", "small")[1] == []
    assert job(exe, altered, "--list-only", "--directory", "small")[0]["summary"]["delivered"] == 0
    if prior:
        old, delivered = job(prior, altered)
        assert sorted(delivered) == sorted(full)
        assert validate(old, ids, positions, before=True) == 0
        print("NT03d prior", cluster, len(got), 0, hints, flush=True)
    def observe(command, before):
        return complete_copy(lambda: observations(command, altered, ids, positions, before))
    actual = observe(exe, False)
    if prior:
        assert observe(prior, True) == actual
    print("NT03d read", cluster, actual[0], actual[1], int(bool(prior)), flush=True)
    worker = os.getenv("DRE_RESTART_TEST") if cluster == 4096 else None
    indexed(exe, altered, ids, worker, "small", (), lambda r: validate(r, ids, positions), 4, "NT03d")
    boundaries(exe, altered, ids)
    detached(exe, altered, ids, cluster)
    if prior and cluster == 4096:
        from ntboot import versions
        versions(exe, prior, altered, full, worker, previous_version="11")
    print("NT03d matched", cluster, len(got), sum(map(len, got)), hints, len(expected), sum(map(len, expected)), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3 else None
    for cluster in (512, 1024, 2048, 4096):
        exercise(exe, cluster, prior)

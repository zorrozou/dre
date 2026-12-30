"""IT03g. A journal gap behind two parity layouts and three thin views."""
import json
import os
import sys
from copy import deepcopy
from hashlib import sha256, shake_256
from pathlib import Path
from tempfile import TemporaryDirectory

from capture import authorized
from capture_scope import wrong
from classic_scope import NAMES
from fsranges import fingerprint
from heldmodes import originals
from journal_gaps import verify
from lvm import M, PE
from mdten import compare
from opened_data import versions
from opened_leaf import CHECK, layout as extent_leaf
from orphans import snapshot
from parity import encode
from releasedmodes import JOURNAL, be, physical_pages
from restart import Job, compare as same_report
from stack import signature
from stack_support import inputs, placement
from thin_scope import observed
from thin_stack import address, check_part, coverage, restrict, write_pool
from trace_reads import IncompleteTrace, complete_copy, trace
from xfsdevices import require_lab


def fixture(k):
    kind = f"leaf-append{k}k"
    raw, ids = snapshot(kind+"-trio")
    assert len(raw) == 192*M
    initial, opened, closed = raw[:64*M], raw[64*M:128*M], raw[128*M:]
    assert initial[1128:1144] == opened[1128:1144] == closed[1128:1144]
    b = k*1024
    truth = originals(kind, b)
    original = truth["large"]
    body = shake_256(b"write\x02").digest(161201+2*(b+111))
    truth["large"] = body
    stages = versions(closed, ids, b)
    _, spans, records, revoke = extent_leaf(closed, stages, b, ids["large"])
    for raw in (opened, closed):
        assert b"".join(raw[p:p+n] for _, p, n in spans) == body
    assert b"".join(initial[p:p+n] for _, p, n in spans)[:len(original)] == original
    pages = physical_pages(closed)
    head = be(closed, pages[0]*b+88)
    first = pages.index(records[0][1][2]//b)
    last = pages.index(records[-1][1][2]//b)
    clear = pages.index(revoke[1]//b)
    assert 1 < first < last < clear < head-1 < len(pages)//2
    known = {str(ids[name]): data for name, data in truth.items()}
    return [closed, initial, opened], known, str(ids["large"]), original, spans, pages, b, head, first, last, clear


def indexed(exe, root, spec, mode, large, current, previous, control, parts, limits):
    job = Job(exe, None, root/"index", spec, JOURNAL)
    p = job.plan("--list-only", "--save-index", "--allow-partial")
    index = job.call("run", p)["index_id"]
    saved = job.preserve(p)
    assert not saved[2] and not list(job.out.iterdir())
    opts = ("--from-index", index, "--allow-partial")
    for digest in (current, previous):
        q = job.plan(*opts, "--object", large, "--match-sha256", sha256(digest).hexdigest())
        assert job.call("run", q)["reused_index"] == index
        files = job.files(q, job.report(q))
        assert files == ([current] if digest == current and mode == "head" else [])
        assert job.preserve(p) == saved
    # Neither a different view nor a different gap map may consume the index.
    for name in ("prior", "later", "without_gap"):
        other = deepcopy(spec)
        if name == "without_gap":
            assert sum(len(v.get("gaps", [])) for v in other["members"]) == 1
            for member in other["members"]:
                member.pop("gaps", None)
        else:
            other["views"][0]["lvm"]["lv"] = name
        job.spec.write_text(json.dumps(other))
        q = job.plan(*opts)
        assert wrong(job, q, root/name, limits, True) == (0, 0)
        assert job.preserve(p) == saved
        if name == "without_gap" and len(sys.argv) > 2:
            old = Job(Path(sys.argv[2]).resolve(strict=True), None, root/"old", spec, JOURNAL)
            src = old.plan("--list-only", "--save-index", "--allow-partial")
            key = old.call("run", src)["index_id"]
            untouched = old.preserve(src)
            old.spec.write_text(json.dumps(other))
            alt = old.plan("--from-index", key, "--allow-partial")
            n, calls = wrong(old, alt, root/"earlier", authorized(other), False)
            assert old.preserve(src) == untouched
            print("journal-gap-pair", mode, n, calls, 0, 0, flush=True)
    print("IT03g indexed", mode, 2, 3, 0, flush=True)
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    for point in ("filesystem-batch", "index-loaded", "published", "receipt"):
        j = Job(exe, worker, root/point, spec, JOURNAL)
        p = j.plan("--list-only", "--save-index", "--allow-partial")
        index = j.call("run", p)["index_id"]
        saved = j.preserve(p)
        flags = () if point == "filesystem-batch" else ("--from-index", index)
        q = j.plan(*flags, "--allow-partial", "--join-fragments")
        j.stop(q, point)
        for _ in range(2):
            summary = j.call("resume", q)
            assert not flags or summary["reused_index"] == index
            report = j.report(q)
            same_report(report, control)
            assert j.files(q, report) == parts and j.preserve(p) == saved
    print("IT03g exits", mode, 4, 8, len(parts), sum(map(len, parts)), flush=True)


def reference(exe, root, image, gaps, opts):
    with TemporaryDirectory(dir=root) as folder:
        path = Path(folder)/"flat"
        path.write_bytes(image)
        path.chmod(0o400)
        member = dict(id="data", path=str(path), gaps=[dict(offset=a, length=b-a) for a, b in gaps])
        job = Job(exe, None, Path(folder)/"job", dict(members=[member], target="data"), opts)
        p = job.plan()
        job.call("run", p)
        r = job.report(p)
        assert path.read_bytes() == image
        return signature(r), job.files(p, r), r["filesystems"], r["summary"]["status"]


def content(report, parts, known, large, spans, mode, name, body, context):
    by_id = {c["id"]: c for c in report["candidates"]}
    got = [(by_id[x["candidate_id"]]["file"]["key"]["object"], x["logical"]["offset"], part)
           for x, part in zip(report.get("receipts") or [], parts, strict=True)]
    expected = [(key, 0, data) for key, data in known.items() if key != large] if name == "base" else []
    lo = spans[2][0]+57
    if mode == "body":
        expected.extend([(large, 0, body[:lo]), (large, lo+73, body[lo+73:])])
    elif mode not in ("first", "last", "revoke", "commit"):
        expected.append((large, 0, body))
    elif mode != "first":
        expected = []
    wanted = sorted(expected)
    assert sorted(got) == wanted, (name, mode, [(o, a, len(p)) for o, a, p in got])
    methods = set()
    if any(o == large for o, _, _ in got):
        c, = [c for c in by_id.values() if c["file"]["key"]["object"] == large]
        assert c["storage_version"] == report["lvm_assemblies"][0]["storage_version"]
        file = c["file"]
        assert file["size"] == len(body) and file["status"] == ("live" if name == "prior" else "deleted")
        if name == "prior":
            assert any(a["path"] == "large" and a["proven"] for a in file["links"])
        else:
            assert not file.get("links")
        if name == "base":
            assert any(x["check"] == CHECK and x["result"] == "matched" for x in c["evidence"])
        assert c["grade"] == ("partial" if mode == "body" else "mapped")
        missing = []
        pos = 0
        for piece in c["content"]:
            assert pos == piece["offset"] and piece["length"] > 0
            logical, at, count = next(span for span in spans if span[0] <= pos < span[0]+span[2])
            assert pos+piece["length"] <= logical+count
            methods.update(check_part(piece, at-logical, *context))
            if piece["state"] == "missing":
                missing.append((pos, piece["length"]))
            pos += piece["length"]
        assert pos == len(body) and c["readable"] == pos-(73 if mode == "body" else 0)
        assert missing == ([(lo, 73)] if mode == "body" else [])
    return methods, got, wanted


def exercise(exe, root, name, mode, views, pool, blocks, level, layout, chunk, cache):
    images, known, large, original, spans, pages, b, head, first, last, clear = views
    device = NAMES.index(name)+1
    image = images[device-1]
    tables, roots, positions, disk = pool
    table = tables[device]
    body = original if name == "prior" else known[large]
    slot_for = {"head": head, "first": first, "last": last, "revoke": clear, "commit": head-1}
    logical = pages[slot_for[mode]]*b+21 if mode in slot_for else spans[2][1]+57
    selected = table
    if mode == "other":
        selected = tables[1 if device == 2 else 2]
        assert table[logical//PE] != selected[logical//PE]
    at = address(selected, logical)
    _, slot, p, q, off, members = placement(level, layout, chunk, at)
    absent = (slot,) if level == 5 else (slot, p)
    if mode == "both":
        assert level == 6
        absent = tuple(members)
    size = 1 if mode in slot_for else 73
    assert at%chunk+size <= chunk
    parity = p if level == 5 else q
    faults = {} if mode in ("whole", "both") else {f"leaf{parity}": [(off, size)]}
    gaps, rebuilt, zero = coverage(0, len(image), table, level, layout, chunk, absent, faults)
    assert rebuilt and zero and gaps == ([(logical, logical+size)] if faults and mode != "other" else [])
    spec, limits = inputs(root, blocks, len(disk), name, len(image), level, layout, chunk, absent, faults)
    assert restrict(spec, limits, tables, table)
    before = fingerprint(spec)
    opts = dict(base=JOURNAL,
                prior=("--driver", "ext4", "--method", "normal", "--include-live", "--object", large),
                later=("--driver", "ext4", "--method", "orphan", "--object", large))[name]
    opts = (*opts, "--allow-partial", "--join-fragments")
    job = Job(exe, None, root/"job", spec, opts)
    plan = job.plan()
    result = trace(exe, root, job.root/(plan["id"]+".json"), plan["id"], list(limits))
    assert result.returncode == 0, result.stderr[:180]
    total, calls, detached = observed(root, limits)
    if detached:
        raise IncompleteTrace
    r = job.report(plan)
    summary = r["summary"]
    assert summary == json.loads(result.stdout) and total == summary["read_bytes"] and calls
    proof, = r["lvm_assemblies"]
    info = proof["thin"]
    assert proof["lv"] == name and info["device_id"] == device
    assert info.get("origin", "") == ("" if device == 1 else "base")
    assert info["device_root"] == roots[device] and info["chunk"] == PE
    assert info["observed_mappings"] == info["declared_mappings"] == len(table)
    assert info["unknown_logical_blocks"] == info["unverified_allocations"] == 0
    assert len(r["assemblies"]) == 1
    compare(job.root, r, image, gaps, rebuilt=rebuilt, zero=zero)
    parts = job.files(plan, r)
    key = (name, tuple(gaps))
    if key not in cache:
        cache[key] = reference(exe, root, image, gaps, opts)
    expect, raw, drivers, status = cache[key]
    assert signature(r) == expect and parts == raw and summary["status"] == status
    assert [v["status"] for v in r["filesystems"]] == [v["status"] for v in drivers]
    context = spec, table, positions[device], level, layout, chunk, absent, faults
    methods, got, wanted = content(r, parts, known, large, spans, mode, name, body, context)
    if mode in slot_for:
        anchor = head if mode in ("head", "first", "last") else 0
        verify(r, got, wanted, anchor, 1, slot_for[mode])
    assert ("parity-unavailable" in methods) == (mode == "body")
    if mode == "both":
        assert "raid-pq" in methods
    if mode in ("whole", "body"):
        assert ("raid-p" if level == 5 else "raid-q") in methods
    if b == 2048 and level == 6 and mode in ("head", "first"):
        indexed(exe, root, spec, mode, large, body, original, r, parts, limits)
    assert before == fingerprint(spec)
    print("IT03g-trace", b, level, name, mode, len(parts), summary["written"], rebuilt, total, calls,
          ",".join(sorted(methods)), flush=True)
    return len(parts), summary["written"], sum(b-a for a, b in gaps)


def run(exe, k):
    views = fixture(k)
    images, known, large, original, spans, pages, b, head, first, last, clear = views
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        pool = write_pool(root, images, True)
        cache, totals = {}, []
        for level, layout, chunk in ((5, 2, 16384), (6, 3, 8192)):
            blocks = encode(pool[-1], level, layout, level-2, chunk)
            for name in NAMES:
                modes = ["whole", "other", "body"]
                if name == "base":
                    modes += ["head", "first", "last", "revoke", "commit"]
                if level == 6:
                    modes.append("both")
                for mode in modes:
                    def copy():
                        with TemporaryDirectory(dir=root) as td:
                            return exercise(exe, Path(td), name, mode, views, pool, blocks,
                                            level, layout, chunk, cache)
                    totals.append(complete_copy(copy))
        receipts, written, gaps = map(sum, zip(*totals, strict=True))
        full = sum(map(len, known.values()))
        expected = 9*full+2*(full-len(known[large]))+7*(len(original)+len(known[large]))-6*73
        assert len(totals) == 31 and len(cache) == 11
        assert (receipts, written, gaps) == (62, expected, 6*73+10)
        print("IT03g stack", b, len(totals), len(cache), receipts, written, gaps, flush=True)


if __name__ == "__main__":
    require_lab()
    binary = Path(sys.argv[1]).resolve(strict=True)
    for k in (1, 2, 4):
        run(binary, k)

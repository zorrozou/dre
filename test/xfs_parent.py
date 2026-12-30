"""XF07m. XFS live forward entries and private parent references."""
from contextlib import contextmanager
from hashlib import sha256, shake_256
import json
import os
from pathlib import Path
import sys

from fsranges import fingerprint
from restart import Job, snapshot
from xfsbackup import field
from xfsdevices import create, listing, require_lab, retained_case, spec, trial, write_at
from xfs_exchange import ARGS, JOBS, gaps, upgrade
from xfsrefcount import read_at, reseal

GRANTS = ("left", "right", "left/sub")
SOURCES = {
    "left/invoice": ("left/invoice", 23657),
    "left/second": ("left/invoice", 23657),
    "right/invoice": ("left/invoice", 23657),
    "left/sub/readme": ("left/sub/draft", 35481),
    "left/sub/moved": ("right/move", 6791),
    "left/direct": ("left/direct", 9021),
    "right/keep": ("right/keep", 16495),
    "root": ("root", 513),
}
SHARED = {n for n, (src, _) in SOURCES.items() if src == "left/invoice"}


def expected(root):
    rows = list(map(json.loads, (root/"parents").read_text().splitlines()))
    refs = {v["path"]: v["ino"] for v in rows}
    assert len(rows) == len(refs) == 12
    assert set(refs) == set(SOURCES) | {".", *GRANTS}
    truth = {}
    for row in rows:
        name, n = row["path"], str(row["ino"])
        if name not in SOURCES:
            assert not row["sha256"]
            continue
        src, size = SOURCES[name]
        data = shake_256(src.encode()).digest(size)
        assert row["links"] == (3 if name in SHARED else 1)
        assert row["sha256"] == sha256(data).hexdigest()
        entry = truth.setdefault(n, (data, set()))
        assert entry[0] == data
        entry[1].add(name)
    assert len(truth) == 6 and truth[str(refs["left/second"])][1] == SHARED
    return refs, truth


def verify(report, data, truth, skipped=frozenset()):
    index = {c["file"]["key"]["object"]: c for c in report["candidates"]}
    assert set(index) == set(truth) and len(index) == len(report["candidates"]) == len(data)
    by_id = {c["id"]: n for n, c in index.items()}
    for rec, body in zip(report["receipts"], data, strict=True):
        n = by_id.pop(rec["candidate_id"])
        c = index[n]
        obj = c["file"]
        payload, paths = truth[n]
        assert body == payload and c["readable"] == len(body) == obj["size"]
        assert c["grade"] == "mapped" and obj["status"] == "live" and not obj["key"].get("stream")
        assert rec["verified"] and rec["sha256"] == sha256(payload).hexdigest()
        assert rec["logical"] == dict(offset=0, length=len(payload))
        links = obj["links"]
        assert {l["path"] for l in links} == paths and len(links) == len(paths)
        for link in links:
            assert link["visibility"] == "visible"
            assert link["proven"] == (link["path"] not in skipped), (n, link, skipped)
            assert "parent pointer" in link["reason"]
        item, = [e for e in obj["evidence"] if e["check"] == "XFS parent pointers"]
        assert item["result"] == ("incomplete" if paths & skipped else "corroborated")
        assert any(e["check"] == "XFS reverse mapping" and e["result"] == "corroborated"
                   for e in obj["evidence"])
    assert not by_id and sum(map(len, data)) == 91958
    if skipped:
        assert report["summary"]["status"] == "partial"
    return index


def selected(exe, root, doc, truth, skipped=frozenset(), indexed=False):
    j = Job(exe, None, root, doc, JOBS)
    args = ()
    if indexed:
        src = j.plan("--list-only", "--save-index")
        idx = j.call("run", src)["index_id"]
        saved = j.preserve(src)
        assert not saved[2] and not list(j.out.iterdir())
        assert all(c["grade"] == "listed" and c["readable"] == 0 for c in saved[0]["candidates"])
        args = ("--from-index", idx)
    for directory in GRANTS:
        p = j.plan(*args, "--directory", directory)
        result = j.call("run", p)
        wanted = [body for body, paths in truth.values()
                  if any(path.startswith(directory + "/") for path in paths - skipped)]
        assert sorted(j.files(p, j.report(p))) == sorted(wanted), (directory, skipped)
        if indexed:
            assert result["reused_index"] == idx and saved == j.preserve(src)
    if skipped:
        n, (payload, paths) = next((k, v) for k, v in truth.items() if v[1] & skipped)
        path = sorted(paths & skipped)[0]
        parent = path.rpartition("/")[0]
        query = ("--object", n, "--match-sha256", sha256(payload).hexdigest())
        for suffix in ((), ("--directory", parent)):
            p = j.plan(*args, *query, *suffix)
            j.call("run", p)
            allowed = not suffix or any(k.startswith(parent + "/") for k in paths - skipped)
            assert j.files(p, j.report(p)) == ([payload] if allowed else [])
    if indexed:
        assert saved == j.preserve(src)


def inode(image, sb, n):
    group, local = divmod(n, 1 << (sb[123] + sb[124]))
    size = field(sb, 104, 2)
    at = group * field(sb, 84) * field(sb, 4) + local * size
    b = read_at(image, at, size)
    assert b[:2] == b"IN" and field(b, 152, 8) == n
    return at, b


def parents(b):
    off = 176 + b[82] * 8
    assert b[82] and b[83] == 1
    at = off + 4
    refs = {}
    for _ in range(b[off+2]):
        length, size, flags = b[at:at+3]
        name = b[at+3:at+3+length].decode()
        value = at + 3 + length
        if flags == 8:
            assert size == 12
            pair = (field(b, value, 8), name)
            assert pair not in refs
            refs[pair] = (at, value)
        at = value + size
    assert at == off + field(b, off, 2)
    return refs


@contextmanager
def change(image, offset, original, position, mask, checksum=100):
    raw = bytearray(original)
    raw[position] ^= mask
    reseal(raw, checksum)
    try:
        write_at(image, offset, raw)
        yield
    finally:
        write_at(image, offset, original)


def faults(exe, root, doc, refs, truth, sb):
    image = root/"image"
    attempts = 0
    for name in ("left", "left/sub", "left/sub/readme", "right/invoice", "left/second"):
        num = refs[name]
        start, raw = inode(image, sb, num)
        upper, _, leaf = name.rpartition("/")
        parent = refs[upper or "."]
        record, value = parents(raw)[parent, leaf]
        bad = {name} if name in SOURCES else {k for k in SOURCES if k.startswith(name+"/")}
        all_bad = SHARED if name in SHARED else bad
        for pos, mask, missing in ((record+3, 1, bad), (value+11, 1, bad), (value+7, 0x40, bad),
                                   (record+2, 8, all_bad), (record+1, 1, all_bad)):
            with change(image, start, raw, pos, mask):
                report, bodies = trial(exe, root, doc, *ARGS)
                verify(report, bodies, truth, missing)
                if pos == value+11:
                    for reuse in (False, True):
                        target = root/("fault-%d-%d" % (attempts, reuse))
                        selected(exe, target, doc, truth, missing, reuse)
            attempts += 1
    assert attempts == 25
    print("XF07m changed", attempts, 5, 10, flush=True)


def boundaries(exe, root, doc, refs, truth, sb, report):
    image = root/"image"
    denied = 0

    def refuse(variant, *options):
        nonlocal denied
        s = listing(exe, root, variant, *options)
        assert not s.get("candidates") and not s.get("receipts")
        denied += 1

    listing(exe, root, doc, "--method", "current", invalid=True)
    for options in (("--include-live",), ("--include-live", "--method", "no-log"),
                    ("--include-live", "--method", "before-truncate"), ("--method", "journal")):
        refuse(doc, *options)
    for pos, mask in ((219, 16), (218, 1), (219, 1), (215, 4), (215, 2), (215, 16),
                      (223, 1), (126, 1), (32, 1)):
        with change(image, 0, sb, pos, mask, 224):
            refuse(doc, *ARGS)
    sector = len(sb)
    stride = field(sb, 84) * field(sb, 4)
    assert field(sb, 88) == 4
    other = read_at(image, stride, sector)
    with change(image, stride, other, 219, 128, 224):
        refuse(doc, *ARGS)
    good = gaps(doc, stride+224)
    r, data = trial(exe, root, good, *ARGS)
    verify(r, data, truth)
    good["members"][0]["gaps"].append(dict(offset=2*stride+224, length=1))
    refuse(good, *ARGS)
    assert denied == 15
    target = str(refs["left/direct"])
    obj, = [c for c in report["candidates"] if c["file"]["key"]["object"] == target]
    variant = gaps(doc, obj["content"][0]["physical"] + 73)
    _, full = trial(exe, root, variant, *ARGS)
    assert sorted(full) == sorted(v[0] for n, v in truth.items() if n != target)
    r, slices = trial(exe, root, variant, *ARGS, "--object", target, "--allow-partial")
    payload = truth[target][0]
    assert slices == [payload[:73], payload[74:]]
    assert [h["logical"]["offset"] for h in r["receipts"]] == [0, 74]
    print("XF07m boundaries", denied, len(full), sum(map(len, slices)), flush=True)


def reopen(exe, root, doc, truth, current):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    for stage in ("created", "index-loaded", "validated", "published", "receipt", "done"):
        j = Job(exe, worker, root/stage, doc, JOBS)
        src = j.plan("--list-only", "--save-index")
        idx = j.call("run", src)["index_id"]
        saved = j.preserve(src)
        p = j.plan("--from-index", idx)
        j.stop(p, stage)
        old = None
        for _ in range(2):
            assert j.call("resume", p)["reused_index"] == idx
            r = j.report(p)
            verify(r, j.files(p, r), truth)
            assert r["candidates"] == current["candidates"] and j.preserve(src) == saved
            new = snapshot(j.output(p))
            assert old is None or old == new
            old = new
    print("XF07m exits", 6, 12, 91958, flush=True)


def run(exe, old, root, mode):
    create(root, mode)
    refs, truth = expected(root)
    doc = spec(root, None)
    src = root/"image"
    sb = read_at(src, 0, field(read_at(src, 0, 512), 102, 2))
    assert sb[219] & 128 and bool(sb[219] & 64) == (mode == "xparent4k")
    before = fingerprint(doc)
    if old:
        previous, data = trial(old, root, doc, *ARGS)
        assert not previous.get("candidates") and not data
        assert previous["filesystems"][0]["status"] == "unsupported"
        print("old parent", mode, 0, flush=True)
    report, data = trial(exe, root, doc, *ARGS)
    verify(report, data, truth)
    selected(exe, root/"direct", doc, truth)
    selected(exe, root/"reuse", doc, truth, indexed=True)
    if mode == "xparent":
        reopen(exe, root, doc, truth, report)
        if old:
            upgrade(exe, old, root, doc, "44", "parents")
    assert fingerprint(doc) == before
    print("XF07m live", mode, field(sb, 4), len(sb), len(data), len(SOURCES), sum(map(len, data)), flush=True)
    boundaries(exe, root, doc, refs, truth, sb, report)
    faults(exe, root, doc, refs, truth, sb)
    assert [row[:4] for row in fingerprint(doc).values()] == [row[:4] for row in before.values()]


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    old = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    for mode in ("xparent", "xparent1k", "xparent4k"):
        with retained_case(mode) as root:
            run(exe, old, root, mode)

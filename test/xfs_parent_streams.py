"""XF07o. Parent-qualified user streams and literal symlink target bytes."""
from hashlib import sha256, shake_256
import json
import os
from pathlib import Path
import sys

from fsranges import fingerprint
from restart import Job, snapshot
from xfs_parent import SHARED, change, expected, field, gaps, inode, parents, read_at
from xfs_parent_tree import layout
from xfsdevices import create, listing, require_lab, retained_case, spec, trial
from xfs_exchange import upgrade

LINK = "link-target"
XATTR = "user-xattr"
SHORT = b"../left/direct"
LONG = b"../" + b"deep/"*195 + b"tail-\xff"
TARGETS = {"right/symlink": SHORT, "left/sub/long": LONG, "right/remote": LONG}


def arguments(method):
    return ("--method", method, "--include-live")


def originals(root, refs, inline):
    result = {}
    def add(path, suffix, data):
        n = str(refs[path])
        result[n, "xattr.user." + suffix] = (data, SHARED if path in SHARED else {path})
    add("left/invoice", "invoice", b"x"*12)
    if inline:
        return {XATTR: result}
    for name, count in (("left/invoice", 66), ("left/sub/readme", 2)):
        for n in range(count):
            suffix = f"key{n:03}"
            add(name, suffix, shake_256((name+"user."+suffix).encode()).digest(190))
        add(name, "payload", shake_256((name+"payload").encode()).digest(7683))
    assert len(result) == 71 and sum(len(x[0]) for x in result.values()) == 28298
    targets = {}
    snapshots = list(map(json.loads, (root/"targets").read_text().splitlines()))
    assert {r["path"] for r in snapshots} == set(TARGETS)
    for r in snapshots:
        n, path = str(r["ino"]), r["path"]
        data = TARGETS[path]
        assert r["sha256"] == sha256(data).hexdigest() and r["links"] == (1 if data == SHORT else 2)
        refs[path] = int(n)
        entry = targets.setdefault((n, "symlink.target"), (data, set()))
        assert entry[0] == data
        entry[1].add(path)
    assert len(targets) == 2 and sum(len(v[0]) for v in targets.values()) == 998
    return {XATTR: result, LINK: targets}


def verify(report, data, truth, hidden=frozenset()):
    rows, ids = {}, {}
    for c in report.get("candidates") or ():
        obj = c["file"]
        key = obj["key"]
        pair = (key["object"], key["stream"])
        expected_body, names = truth[pair]
        assert pair not in rows and key["generation"]
        assert obj["size"] == c["readable"] == len(expected_body)
        assert obj["status"] == "live" and c["grade"] == "mapped"
        assert {l["path"] for l in obj["links"]} == names and len(obj["links"]) == len(names)
        assert all(l["visibility"] == "visible" and "parent pointer" in l["reason"] for l in obj["links"])
        assert all(l["proven"] == (l["path"] not in hidden) for l in obj["links"])
        item, = [a for a in obj["evidence"] if a["check"] == "XFS parent pointers"]
        assert item["result"] == ("incomplete" if hidden & names else "corroborated")
        rows[pair], ids[c["id"]] = c, pair
    assert set(rows) == set(truth) and len(ids) == len(truth)
    for r, payload in zip(report.get("receipts") or (), data, strict=True):
        pair = ids.pop(r["candidate_id"])
        assert r["verified"] and r["sha256"] == sha256(payload).hexdigest()
        assert payload == truth[pair][0] and r["logical"] == dict(offset=0, length=len(payload))
    assert not ids
    if hidden:
        assert report["summary"]["status"] == "partial"
    return rows


def select(exe, root, doc, method, truth, hidden=frozenset()):
    j = Job(exe, None, root, doc, ("--driver", "xfs", *arguments(method)))
    p = j.plan("--list-only", "--save-index")
    idx = j.call("run", p)["index_id"]
    saved = j.preserve(p)
    assert not saved[2] and not list(j.out.iterdir())
    assert all(c["grade"] == "listed" and c["readable"] == 0 for c in saved[0]["candidates"])
    for path in ("left", "right", "left/sub"):
        wanted = sorted(d for d, links in truth.values() if any(n.startswith(path + "/") for n in links-hidden))
        for prefix in ((), ("--from-index", idx)):
            q = j.plan(*prefix, "--directory", path)
            summary = j.call("run", q)
            if prefix:
                assert summary["reused_index"] == idx
            assert sorted(j.files(q, j.report(q))) == wanted
            assert j.preserve(p) == saved
    if hidden:
        pair, (payload, names) = next((p, v) for p, v in truth.items() if v[1] & hidden)
        denied = sorted(hidden & names)[0].rpartition("/")[0]
        assert not any(k.startswith(denied + "/") for k in names-hidden)
        c, = [v for v in saved[0]["candidates"]
              if (v["file"]["key"]["object"], v["file"]["key"]["stream"]) == pair]
        selector = ("--candidate", c["id"], "--match-sha256", sha256(payload).hexdigest())
        for prefix in ((), ("--from-index", idx)):
            q = j.plan(*prefix, *selector, "--directory", denied)
            j.call("run", q)
            assert not j.files(q, j.report(q))
    j.args = ("--driver", "xfs", *arguments(LINK if method == XATTR else XATTR))
    wrong = j.plan("--from-index", idx)
    j.call("run", wrong, fail=True)
    assert not snapshot(j.output(wrong)) and j.preserve(p) == saved


def check_resume(exe, root, doc, method, truth):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    for point in ("index-loaded", "published", "receipt"):
        j = Job(exe, worker, root/point, doc, ("--driver", "xfs", *arguments(method)))
        p = j.plan("--list-only", "--save-index")
        key = j.call("run", p)["index_id"]
        saved = j.preserve(p)
        q = j.plan("--from-index", key)
        j.stop(q, point)
        prior = None
        for _ in range(2):
            assert j.call("resume", q)["reused_index"] == key
            r = j.report(q)
            verify(r, j.files(q, r), truth)
            current = snapshot(j.output(q))
            assert prior is None or prior == current
            prior = current
            assert j.preserve(p) == saved
    print("XF07o exits", method, 3, 6, len(truth), flush=True)


def broken_links(exe, root, doc, sb, refs, truth, items):
    path = root/"image"
    long = refs["left/sub/long"]
    pos, raw = inode(path, sb, long)
    _, v = parents(raw)[refs["right"], "remote"]
    hidden = {"right/remote"}
    with change(path, pos, raw, v+11, 1):
        report, data = trial(exe, root, doc, *arguments(LINK))
        verify(report, data, truth, hidden)
        select(exe, root/"link-bad", doc, LINK, truth, hidden)
    page = items[str(long), "symlink.target"]["content"][0]["physical"] - 56
    assert read_at(path, page, 4) == b"XSLM"
    report, data = trial(exe, root, gaps(doc, page+56), *arguments(LINK))
    assert data == [SHORT] and len(report["candidates"]) == 2
    short, = [r for r in report["candidates"] if r["file"]["size"] == len(SHORT)]
    assert report["receipts"][0]["candidate_id"] == short["id"]
    assert report["receipts"][0]["verified"]
    assert report["receipts"][0]["sha256"] == sha256(SHORT).hexdigest()
    print("XF07o target gaps", 1, len(data), len(data[0]), flush=True)


def broken_attributes(exe, root, doc, sb, refs, truth, items):
    path = root/"image"
    key = (str(refs["left/invoice"]), "xattr.user.payload")
    unit = field(sb, 4)
    want = {(refs[k.rpartition("/")[0]], k.rpartition("/")[2]) for k in SHARED}
    records, _, _, _, _ = layout(path, int(key[0]), unit, want)
    loc, page, _, _, v = records[refs["right"], "invoice"]
    hidden = {"right/invoice"}
    with change(path, loc, page, v+11, 1, 12):
        report, data = trial(exe, root, doc, *arguments(XATTR))
        verify(report, data, truth, hidden)
        select(exe, root/"attr-bad", doc, XATTR, truth, hidden)
    body = truth[key][0]
    chunks = items[key]["content"]
    assert len(chunks) >= 2 and chunks[0]["physical"] > 0
    lost = chunks[0]["length"]
    variant = gaps(doc, chunks[0]["physical"])
    flags = (*arguments(XATTR), "--candidate", items[key]["id"])
    _, none = trial(exe, root, variant, *flags)
    assert not none
    r, recovered = trial(exe, root, variant, *flags, "--allow-partial")
    obj, = r["candidates"]
    assert obj["readable"] == len(body) - lost and obj["grade"] == "partial"
    cursor = lost
    for rec, segment in zip(r["receipts"], recovered, strict=True):
        assert rec["logical"]["offset"] == cursor and segment == body[cursor:cursor+len(segment)]
        cursor += len(segment)
    assert cursor == len(body) and recovered
    assert all(r["candidate_id"] == obj["id"] and r["verified"] and r["sha256"] == sha256(b).hexdigest()
               for r, b in zip(r["receipts"], recovered, strict=True))
    _, refused = trial(exe, root, variant, *flags, "--allow-partial", "--match-sha256", sha256(body).hexdigest())
    assert not refused
    print("XF07o attribute gaps", lost, cursor-lost, flush=True)


def inline_private(exe, root, doc, sb, refs):
    path = root/"image"
    pos, raw = inode(path, sb, refs["left/invoice"])
    rows = parents(raw)
    assert len(rows) == 3
    for record, _ in rows.values():
        with change(path, pos, raw, record+2, 8):
            report, parts = trial(exe, root, doc, *arguments(XATTR))
            assert not report.get("candidates") and not parts
            assert report["summary"]["status"] == "partial"
    print("XF07o inline namespace", len(rows), flush=True)


def run(exe, old, root, mode):
    create(root, mode)
    refs, _ = expected(root)
    doc = spec(root, None)
    sb = read_at(root/"image", 0, 512)
    before = fingerprint(doc)
    inline = mode == "xparent"
    cases = originals(root, refs, inline)
    rows = {}
    for method, truth in cases.items():
        if old:
            report, data = trial(old, root, doc, *arguments(method))
            assert not report.get("candidates") and not data
            assert report["filesystems"][0]["status"] == "unsupported"
            print("old streams", mode, method, 0, flush=True)
        listing(exe, root, doc, "--method", method, invalid=True)
        report, data = trial(exe, root, doc, *arguments(method))
        rows[method] = verify(report, data, truth)
        if mode in ("xparent", "xparenttreeextra"):
            select(exe, root/method, doc, method, truth)
        if mode == "xparenttreeextra":
            check_resume(exe, root/(method+"-resume"), doc, method, truth)
            if old:
                upgrade(exe, old, root/method, doc, "46", "stream-"+method,
                        ("--driver", "xfs", *arguments(method)))
        paths = set().union(*(v[1] for v in truth.values()))
        print("XF07o live", mode, method, len(paths), len(data), sum(map(len, data)), flush=True)
    assert before == fingerprint(doc)
    if inline:
        inline_private(exe, root, doc, sb, refs)
    if mode == "xparenttreeextra":
        broken_links(exe, root, doc, sb, refs, cases[LINK], rows[LINK])
        broken_attributes(exe, root, doc, sb, refs, cases[XATTR], rows[XATTR])
    assert fingerprint(doc)["main"][:4] == before["main"][:4]


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    old = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    for mode in ("xparent", "xparenttreeextra", "xparenttreeextra1k", "xparenttreeextra4k"):
        with retained_case(mode) as root:
            run(exe, old, root, mode)

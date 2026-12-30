"""Choose exact commits on private Linux ext4 images. Never modify a source."""
import json
import struct
from pathlib import Path
import sys
import tempfile

from acceptance import cli, digest
from active import METHOD, Origin, be, crc, inode, put, u16, u32
from active_names import Events
from selectfiles import Job
from xfsdevices import require_lab

ORDER = ("stream", "escape", "empty-tail")


def at(sequence, method="replay-journal"):
    return "--method", method, "--replay-at", str(sequence)


def tags(src):
    # Only the known, unwrapped and checksum-v3 lab fixture.
    for i in range(1, src.head):
        page = src.pages[i]
        if be(page, 0) != 0xc03b3998 or be(page, 4) != 1:
            continue
        pos = 12
        data = i
        while True:
            assert pos + 16 <= src.bs - 4 and be(page, pos+8) == 0
            data += 1
            yield i, pos, be(page, pos), data
            flags = be(page, pos+4)
            if flags & 8:
                break
            pos += 16 if flags & 2 else 32


def deletions(src):
    # Find the first released inode image for each known object in the
    # original kernel log. Do not assume consecutive transaction numbers.
    result = {}
    for i, _, block, data in tags(src):
        for name in ORDER:
            pos = inode(src.original, src.ids[name])
            if pos//src.bs != block:
                continue
            raw = src.pages[data]
            off = pos % src.bs
            if (u32(raw, off+100) == u32(src.original, pos+100)
                    and u16(raw, off+26) == 0 and u32(raw, off+20)):
                result.setdefault(name, be(src.pages[i], 8))
    points = [result[name] for name in ORDER]
    assert src.sequence < points[0] < points[1] < points[2], points
    return [points[0]-1, *points]


def verify(src, point, count, r, data, image=None):
    if image is None:
        image = src.image
    expected = [src.want[name] for name in ORDER[:count]]
    assert sorted(data) == sorted(expected), (point, count, list(map(len, data)), r["filesystems"])
    rows = {c["id"]:c for c in r.get("candidates") or []}
    assert len(rows) == count
    for rec, body in zip(r.get("receipts") or [], data, strict=True):
        c = rows[rec["candidate_id"]]
        assert rec["verified"] and rec["sha256"] == digest(body)
        assert c["version"].startswith(f"replay-at-{point:08x}-")
        assert c["file"]["key"]["snapshot"] == c["version"] and not c["file"].get("links")
        key = ORDER[expected.index(body)]
        assert int(c["file"]["key"]["object"]) == src.ids[key]
        checks = [x["reason"] for x in c["evidence"] if x["check"] == "ext4 read-only replay"]
        assert len(checks) == 1 and f"selected transaction {point} inclusive" in checks[0]
        assert "journal payloads only" in checks[0]
        seen = 0
        for row in c["file"]["runs"]:
            off, n = row["offset"], row["length"]
            assert off == seen
            seen += n
            if row["state"] == "known_zero":
                assert key == "empty-tail" and body[off:off+n] == bytes(n)
                continue
            pos = row["physical"]
            assert row["state"] == "data" and pos-pos%src.bs in src.slots
            assert image[pos:pos+n] == body[off:off+n]
        assert seen == len(body)


def branches(exe, src, before):
    points = deletions(src)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe, root, "ext4", src.image)
        results = []
        for count, point in enumerate(points):
            p = j.plan(*at(point))
            assert p["request"]["replay_at"] == str(point) and "+replay-point/1" in p["algorithm"]
            r, data = j.run(*at(point))
            verify(src, point, count, r, data)
            results.append({c["id"] for c in r.get("candidates") or []})
        assert len(set().union(*results)) == 6
        r, data = j.run(*METHOD)
        assert sorted(data) == sorted(src.want.values())
        assert not (results[-1] & {c["id"] for c in r["candidates"]})
        if before:
            prior = root/"prior"
            prior.mkdir()
            old = Job(before, prior, "ext4", src.image)
            old.plan(*at(points[-1]), fail=True)
            r, data = old.run(*METHOD)
            assert sorted(data) == sorted(src.want.values())
            assert (prior/"source").read_bytes() == src.image
        # Narrow by an independent digest after the same point was selected.
        for index in (0, 1, 3):
            r, data = j.run(*at(points[index]), "--match-sha256", digest(src.want["stream"]))
            assert data == ([src.want["stream"]] if index else [])
        r, data = j.run(*at(points[-1]), *src.target)
        assert data == [src.want["stream"]], r["filesystems"]
        r, data = j.run(*at(points[1]), *src.target)
        if not data:
            assert any("unresolved or active orphan" in x["reason"] for x in r["filesystems"][0]["issues"])
        else:
            assert data == [src.want["stream"]]
        assert (root/"source").read_bytes() == src.image
        print("JB02g branches", src.bs, "0 1 2 3", sum(map(len, src.want.values())), "bytes at last")
    return points


def wrap(exe):
    src = Events()
    img = src.image()
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe, root, "ext4", img)
        r, b = j.run(*at(0xffffffff))
        assert not b and not r.get("candidates")
        r, b = j.run(*at(0))
        assert sorted(b) == sorted(v for k,v in src.want.items() if k != "shrink")
        item, = [c for c in r["candidates"] if c["file"]["size"] == 4257]
        assert item["readable"] == 0 and all(q["state"] == "missing" for q in item["file"]["runs"])
        assert all(c["version"].startswith("replay-at-00000000-") for c in r["candidates"])
        r, b = j.run(*at(0, "replay-empty"))
        assert b == [b"", b""]
        assert {int(c["file"]["key"]["object"]) for c in r["candidates"]} == {src.ids["shrink"], src.ids["blank"]}
        r, b = j.run(*at(1))
        assert not b and "outside active window" in r["filesystems"][0]["issues"][0]["reason"]
        assert (root/"source").read_bytes() == img
    print("JB02g sequence wrap 25 delivered 4257 withheld 2 empty")


def retag(src, address, replacement):
    i, pos, _, _ = next(t for t in tags(src) if t[2] == address//src.bs)
    page = bytearray(src.pages[i])
    put(page, pos, replacement//src.bs)
    put(page, src.bs-4, 0)
    put(page, src.bs-4, crc(page, src.seed))
    return src.compose({i:page})


def partial(exe, src, point):
    # Remove a single payload witness. Its readable home slot contains
    # exclamation marks. Redirect its tag to a distinct, later-written
    # block while retaining the descriptor and payload checksums.
    bs = src.bs
    missing = src.places["stream"][4]
    raw = retag(src, missing, src.places["empty-tail"][0])
    assert raw[missing:missing+bs] == b"!"*bs
    target = src.want["stream"]
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe, root, "ext4", raw)
        flags = (*at(point), "--object", str(src.main))
        r, b = j.run(*flags)
        assert not b
        c, = r["candidates"]
        assert c["readable"] == len(target)-bs, (c["readable"], c["version"])
        gap, = [row for row in c["file"]["runs"] if row["state"] == "missing"]
        assert gap["offset"] == 4*bs and gap["length"] == bs and not gap.get("member") and not gap.get("physical")
        r, b = j.run(*flags, "--allow-partial")
        parts = []
        for rec, piece in zip(r["receipts"], b, strict=True):
            a, n = (rec["logical"][key] for key in ("offset", "length"))
            assert a+n <= 4*bs or a >= 5*bs
            assert piece == target[a:a+n] and rec["verified"]
            parts.append((a,n))
        assert sum(map(len,b)) == len(target)-bs
        cursor = 0
        for start, n in sorted(parts):
            if cursor == 4*bs:
                cursor = 5*bs
            assert start == cursor
            cursor += n
        assert cursor == len(target)
        r, b = j.run(*flags, "--allow-partial", "--match-sha256", digest(target))
        assert not b
        assert (root/"source").read_bytes() == raw
    print("JB02g missing", bs, "retained", len(target)-bs, "bytes")


def controls(exe, src, points):
    seq = points[1]
    opts = at(seq)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe, root, "ext4", src.image)
        bad = [(*METHOD, "--replay-at", s) for s in ("", "-1", "+1", "00", "1.0", "0x02", " 1", "4294967296", "18446744073709551616")]
        bad += [at(seq, name) for name in ("normal", "journal", "replay", "replay-orphan", "prior-journal", "fast-commit", "backup", "raw-tree")]
        bad += [("--replay-at", str(seq)), (*opts, "--replay-at", str(seq)), (*opts, "--directory", "former"),
                (*opts, "--include-live"), (*opts, "--driver", "xfs"), (*opts, "--driver", "jpeg")]
        for args in bad:
            j.plan(*args, fail=True)
        plan = j.plan(*opts)
        path = root/"changed.json"
        for other in (None, str(points[2])):
            q = dict(plan["request"])
            if other is None:
                del q["replay_at"]
            else:
                q["replay_at"] = other
            path.write_text(json.dumps(dict(plan, request=q)))
            cli(exe, "run", "--plan", path, "--approve", plan["id"], fail=True)
            assert not (j.out/("job-"+plan["id"])).exists()
        # A future log page is still part of the required continuity proof.
        for i in (0, 1, src.head-2, src.head-1, src.head):
            r, b = j.run(*opts, "--gap", f"{src.slots[i]+23}:1")
            assert not b and not r.get("candidates")
        for outside in (src.sequence-1, be(src.pages[src.head-1], 8)+1):
            r, b = j.run(*at(outside))
            assert not b and "outside active window" in r["filesystems"][0]["issues"][0]["reason"]
        assert (root/"source").read_bytes() == src.image
    print("JB02g denied", len(bad), "plans 2 changes 5 gaps 2 outside")



def suffix(exe, src, points):
    bs, h = src.bs, src.head
    last = be(src.pages[h-1], 8)
    nxt = last+1
    target = src.places["stream"][4]//bs
    payload = bytes([73])*bs
    commit = bytearray(bs)
    struct.pack_into(">III", commit, 0, 0xc03b3998, 2, nxt)
    put(commit, 16, crc(commit, src.seed))

    def desc(block):
        page = bytearray(bs)
        struct.pack_into(">7I", page, 0, 0xc03b3998, 1, nxt, block, 10, 0,
                         crc(payload, crc(struct.pack(">I", nxt), src.seed)))
        put(page, bs-4, crc(page, src.seed))
        return page

    revoke = bytearray(bs)
    struct.pack_into(">IIIIQ", revoke, 0, 0xc03b3998, 5, nxt, 24, target)
    put(revoke, bs-4, crc(revoke, src.seed))
    for kind, items in (("overwrite", (desc(target), payload, commit)),
                        ("revoke", (revoke, commit)),
                        ("torn", (desc(target), payload)),
                        ("self", (desc(src.slots[0]//bs), payload, commit))):
        image = src.compose(dict(enumerate(items, h)))
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            j = Job(exe, root, "ext4", image)
            r, data = j.run(*at(last))
            if kind in ("self", "torn"):
                assert not data and not r.get("candidates") and r["filesystems"][0]["status"] == "partial"
            else:
                verify(src, last, 3, r, data, image)
                r, data = j.run(*at(nxt))
                assert sorted(data) == sorted([src.want["escape"], src.want["empty-tail"]]), (kind, list(map(len, data)))
                assert all(payload not in x for x in data)
            assert (root/"source").read_bytes() == image
    # Split the first transaction across the physical end of the ring.
    start = len(src.pages)-3
    shifted = src.pages[:1]+src.pages[4:]+src.pages[1:4]
    img = src.compose(pages=shifted, start=start, anchor=start)
    with tempfile.TemporaryDirectory() as tmp:
        j = Job(exe, Path(tmp), "ext4", img)
        r, data = j.run(*at(points[1]))
        verify(src, points[1], 1, r, data, img)
    print("JB02g suffix overwrite revoke torn self ring")


def main(exe, before=None):
    require_lab()
    wrap(exe)
    for bs in (4096, 2048, 1024):
        src = Origin(bs)
        points = branches(exe, src, before)
        partial(exe, src, points[-1])
        if bs == 4096:
            controls(exe, src, points)
            suffix(exe, src, points)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)

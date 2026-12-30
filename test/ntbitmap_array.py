"""NT05l. Native deletes on large clusters over rotating RAID5 and RAID6."""
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import kernel_image, tool
from indexed import deny
from mdread import graph
from mdten import compare
from ntarray import SHIFT, UNIT, wrap
from ntbitmap_mirror import MIRROR, TAIL, evidence, position
from ntboot import erased
from ntfs import layout
from ntlist import job as flat_job
from parity import encode, positions
from restart import Job, snapshot
from selectfiles import Job as ImageJob
from stack import signature
from storage import storage_job
from xfsdevices import require_lab

BODY = b"DRE-kernel-data\n"*8192+b"EndOfRecord"
DELETED = [b"", b"abc", BODY]


def native(exe, previous, cluster):
    raw = kernel_image("ntfs-copy-"+str(cluster))
    off, mirror, r = position(raw)
    assert layout(raw)[1] == cluster and raw[off:off+r] == raw[mirror:mirror+r]
    gap = ("--gap", f"{off}:{r}")
    with TemporaryDirectory() as td:
        job = ImageJob(exe, Path(td), "ntfs", raw)
        path = job.root/"source"
        for alias in ("alive", "active-link"):
            assert tool("ntfscat", path, "/project/"+alias) == b"live"
        original, bodies = job.run()
        assert sorted(bodies) == sorted(DELETED)
        deny(job, *gap)
        restored, files = job.run(*MIRROR, *gap, "--save-index")
        assert files == bodies and signature(original) == signature(restored)
        evidence(restored, raw, False, r)
        assert not any(l["proven"] for o in restored["candidates"] for l in o["file"].get("links", []))
        key = restored["summary"]["index_id"]
        _, empty = job.run(*MIRROR, *gap, "--from-index", key, "--directory", "project")
        assert not empty
        report, current = job.run(*MIRROR, *gap, "--include-live", "--directory", "project")
        assert current == [b"live"]
        delivered, = report["receipts"]
        live, = [o for o in report["candidates"] if o["id"] == delivered["candidate_id"]]
        other = [o for o in report["candidates"] if o != live]
        assert sorted(o["file"]["size"] for o in other) == sorted(map(len, DELETED))
        assert not any(link["proven"] for o in other for link in o["file"].get("links", []))
        assert {l["path"] for l in live["file"]["links"] if l["proven"]} == {"project/alive", "project/active-link"}
        assert path.read_bytes() == raw
    if previous:
        with TemporaryDirectory() as td:
            deny(ImageJob(previous, Path(td), "ntfs", raw), *gap)
            print("mirror native prior", cluster, 0, len(files), flush=True)
    print("NT05l deleted", cluster, len(files), sum(map(len, files)), len(current), flush=True)
    return raw


def location(at, level, arrangement):
    absolute = at+SHIFT
    row, tail = divmod(absolute, UNIT*2)
    index, inner = divmod(tail, UNIT)
    order, p, q = positions(level, arrangement, level-2, row)
    absent = (order[index],) if level == 5 else (order[index], q)
    return absent, p, row*UNIT+inner


def rebuilt(length, level, arrangement, absent):
    total = 0
    for start in range(0, length+SHIFT, UNIT):
        slot = location(start-SHIFT, level, arrangement)[0][0]
        if slot in absent:
            total += min(start+UNIT, SHIFT+length)-max(start, SHIFT)
    return total


def received(report, files, mode, gap):
    # Physical transitions may split a readable logical interval. Verify
    # every receipt and both endpoints before joining adjacent pieces.
    expected = {len(b): b for b in DELETED}
    sizes = {o["id"]: o["file"]["size"] for o in report["candidates"]}
    assert sorted(sizes.values()) == sorted(expected)
    spans = {n: [] for n in expected}
    for rec, b in zip(report["receipts"], files, strict=True):
        n = sizes[rec["candidate_id"]]
        start = rec["logical"]["offset"]
        end = start+len(b)
        assert rec["verified"] and rec["logical"]["length"] == len(b)
        assert 0 <= start <= end <= n and (b or n == 0)
        assert b == expected[n][start:end]
        rows = spans[n]
        if rows and rows[-1][1] == start:
            rows[-1] = (rows[-1][0], end)
        else:
            rows.append((start, end))
    parts = {"full": [(0, len(BODY))], "default": [], "parts": [(0, gap), (gap+73, len(BODY))]}
    assert spans == {0: [(0, 0)], 3: [(0, 3)], len(BODY): parts[mode]}, spans
    return sum(map(len, spans.values()))


def damaged(exe, raw, level, arrangement, tail, mode):
    image = erased(raw) if tail else raw
    first, alternate, _ = position(raw)
    where = first+89
    absent, p, pos = location(where, level, arrangement)
    holes = {p: [(pos, 1)]}
    losses = [(where, where+1)]
    payload = raw.index(BODY)
    i = 0
    if mode != "full":
        # Pick the same data and missing parity slots on a different row.
        i = next(i for i in range(97, len(BODY)-73, UNIT)
                 if location(payload+i, level, arrangement)[:2] == (absent, p))
        point = location(payload+i, level, arrangement)[2]
        assert point%UNIT+73 <= UNIT
        holes[p].append((point, 73))
        losses.append((payload+i, payload+i+73))
    expected = DELETED if mode == "full" else DELETED[:2]
    if mode == "parts":
        expected = expected+[BODY[:i], BODY[i+73:]]
    options = [*MIRROR, "--read", f"{SHIFT}:{len(raw)}"]
    if tail:
        options += TAIL
    if mode == "parts":
        options.append("--allow-partial")
    detail = [arg for lo, hi in losses for arg in ("--gap", f"{lo+SHIFT}:{hi-lo}")]
    packed = wrap(image)
    flat, truth = flat_job(exe, packed, *options, *detail, live=False)
    assert sorted(truth) == sorted(expected)
    cells = encode(packed, level, arrangement, level-2, UNIT)
    with TemporaryDirectory() as td:
        root = Path(td)
        spec = graph(root, cells, len(packed), level=level, layout=arrangement,
                     unit=UNIT, absent=absent, holes=holes, span=len(cells[0])+(2 << 20))
        report, files = storage_job(exe, root, spec, ["--driver", "ntfs", *options])
        assert signature(report) == signature(flat)
        spans = received(report, files, mode, i)
        assert spans == len(expected) and sum(map(len, files)) == sum(map(len, expected))
        amount = rebuilt(len(raw), level, arrangement, absent)-sum(b-a for a, b in losses)
        compare(root, report, image, losses, rebuilt=amount, read_offset=SHIFT)
        evidence(report, image, tail, 1)
        if mode != "full":
            obj, = [o for o in report["candidates"] if o["file"]["size"] == len(BODY)]
            assert obj["grade"] == "partial" and obj["readable"] == len(BODY)-73
            assert [(x["offset"], x["length"]) for x in obj["content"] if x["state"] == "missing"] == [(i, 73)]
        print("NT05l array", level, arrangement, int(tail), mode, spans, sum(map(len, files)),
              amount, report["coverage"]["missing"], flush=True)

    if mode == "full":
        # A one-byte gap on every surviving column of the mirror's row
        # makes the second record unavailable as well.
        more = location(alternate+89, level, arrangement)[2]
        for slot in set(range(level-2))-set(absent):
            holes.setdefault(slot, []).append((more, 1))
        with TemporaryDirectory() as td:
            root = Path(td)
            spec = graph(root, cells, len(packed), level=level, layout=arrangement,
                         unit=UNIT, absent=absent, holes=holes, span=len(cells[0])+(2 << 20))
            job = Job(exe, None, root/"bad", spec, ("--driver", "ntfs", *options))
            plan = job.plan("--allow-partial")
            job.call("run", plan, fail=True)
            assert not snapshot(job.out)
        print("NT05l blocked", level, arrangement, int(tail), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    previous = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    for c, level, arrangement in ((8192, 5, 2), (16384, 5, 3), (32768, 6, 2), (65536, 6, 10)):
        raw = native(exe, previous, c)
        for tail in (False, True):
            for mode in ("full", "default", "parts"):
                damaged(exe, raw, level, arrangement, tail, mode)

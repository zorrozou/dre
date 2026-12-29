"""ET03i. Two committed in-inode edits after the last name was removed."""
from pathlib import Path
from tempfile import TemporaryDirectory
import sys

from acceptance import digest
from baseline import run_one, store_image
from extmeta import inode, u16, u32
from extstructure import upgrade
from heldmodes import MODES, OLD, originals
from orphans import LIVE, snapshot
from preview import Pair
from releasedmodes import JOURNAL, adjust_inode, issue, retained
from xfsphases import require_lab

CASES = ("edited1k", "edited2k", "edited4k")
PROOF = "post-unlink inline version"
DEFAULT = ("--driver", "ext4")


def versions(raw, ids, block):
    target, off = divmod(inode(raw, ids["short"]), block)
    refs = sorted((seq, item, item[2]+off)
                  for (seq, no), item in retained(raw, block).items() if no == target)
    cleared = u32(raw, inode(raw, ids["short"])+20)
    assert cleared and u32(raw, refs[-1][2]+20) == cleared
    edits = [item for item in refs if u16(raw, item[2]+26) == 0 and u32(raw, item[2]+20) != cleared]
    # Recognize each synthetic update by its distinctive 60 byte prefix.
    first = next(item for item in edits if raw[item[2]+40:item[2]+100] == b"1"*60)
    last = [item for item in edits if raw[item[2]+40:item[2]+100] == b"2"*60][-1]
    unlink = edits[0]
    assert unlink[0] < first[0] < last[0] < refs[-1][0]
    assert u32(raw, first[2]+4) == 65 and u32(raw, last[2]+4) == 81
    assert u32(raw, first[2]+36)+1 == u32(raw, last[2]+36)
    return off, unlink, first, last, refs[-1]


def variations(raw, ids, block, records):
    offset, unlink, first, last, released = records
    for name, rec, rel in (("wrong-unlink", unlink, 40), ("counter", first, 36),
                           ("owner", first, 2), ("birth", first, 144),
                           ("header", first, 160), ("external", first, 104),
                           ("entry", first, 166), ("length", first, 172),
                           ("flags", first, 32), ("zero", first, 28),
                           ("clock", last, 136), ("content", last, 40),
                           ("tail", last, 164+u16(raw, last[2]+166)+13), ("final", released, 40)):
        bad = bytearray(raw)
        if name == "clock":
            bad[rec[2]+16:rec[2]+20] = raw[first[2]+16:first[2]+20]
            bad[rec[2]+136:rec[2]+140] = raw[first[2]+136:first[2]+140]
        else:
            bad[rec[2]+rel] ^= 1
        adjust_inode(bad, ids, block, rec[1], offset, name="short")
        yield name, bad



def older(paths, kind, later, truth):
    if not paths:
        return
    evidence, runner, old = paths
    assert digest(old.read_bytes()) == OLD
    with TemporaryDirectory(dir=evidence) as tmp:
        img = store_image(Path(tmp), "input", later, truth, sparse=True)
        for mode in MODES:
            result = run_one(img, "old-"+mode, [runner, old, "--"+mode, "$OUT", "$INPUT"], truth,
                             lambda s: not s.endswith((".csv", ".json", ".jsonl", ".log")), create=True)
            confirmed = set(result["confirmed"])
            expected = set(truth) if mode == "journal" else set()
            if kind == "edited2k":
                expected.discard("short")
            assert result["exit"] == 0 and confirmed == expected, (kind, mode, confirmed)
            print("ET03i old", kind, mode, len(confirmed), flush=True)


def check(exe, kind, previous, paths):
    raw, ids = snapshot(kind+"-pair")
    assert len(raw) == 128 << 20
    earlier, later = raw[:64 << 20], raw[64 << 20:]
    del raw
    block = 1024 << u32(later, 1024+24)
    truth = originals(kind, block)
    truth["short"] = b"2"*81
    older(paths, kind, later, truth)
    key = str(ids["short"])
    expected = sorted((str(ids[k]), 0, v) for k, v in truth.items())
    others = [row for row in expected if row[0] != key]
    stages = versions(later, ids, block)
    with TemporaryDirectory() as tmp:
        j = Pair(exe, Path(tmp), earlier)
        _, _, held = issue(j, (*DEFAULT, "--method", "orphan"))
        assert sorted(held) == [row for row in expected if row[0] != str(ids["closed"])]
    if previous:
        with TemporaryDirectory() as tmp:
            j = Pair(previous, Path(tmp), later)
            _, r, got = issue(j, JOURNAL)
            assert sorted(got) == others and r["summary"]["status"] == "partial"
            _, r, got = issue(j, DEFAULT)
            assert sorted(got) == expected and r["summary"]["status"] == "completed"
        if kind == "edited2k":
            with TemporaryDirectory() as tmp:
                root = Path(tmp)
                image = root / "held"
                image.write_bytes(earlier)
                image.chmod(0o400)
                spec = dict(members=[dict(id="data", path=str(image))], target="data")
                upgrade(exe, previous, root, "ext4", spec, [*truth.values(), LIVE], old_version="20")
                assert image.read_bytes() == earlier
        print("ET03i previous", block, 3, 4, flush=True)
    with TemporaryDirectory() as tmp:
        j = Pair(exe, Path(tmp), later)
        _, r, got = issue(j, DEFAULT)
        assert sorted(got) == expected and r["summary"]["status"] == "completed"
        p, r, got = issue(j, (*JOURNAL, "--save-index"))
        assert sorted(got) == expected and r["summary"]["status"] == "completed"
        assert j.run(p, "resume")["receipts"] == r["receipts"]
        candidate, = [c for c in r["candidates"] if c["file"]["key"]["object"] == key]
        revision = stages[3][0]
        assert candidate["file"]["key"]["snapshot"] == f"jbd2-{revision:08x}"
        assert not candidate["file"].get("links")
        proof, = [v for v in candidate["evidence"] if v["check"] == PROOF]
        assert proof["result"] == "matched" and "2 inline edits" in proof["reason"]
        at = stages[3][2]
        assert [(v["physical"], v["length"]) for v in candidate["file"]["runs"]] == [
            (at+40, 60), (at+164+u16(later, at+166), 21)]
        _, _, got = issue(j, (*JOURNAL, "--from-index", r["summary"]["index_id"], "--object", key))
        assert got == [(key, 0, truth["short"])]
        assert j.src.read_bytes() == later
    count = 0
    for label, data in variations(later, ids, block, stages):
        with TemporaryDirectory() as tmp:
            print("control", kind, label, flush=True)
            j = Pair(exe, Path(tmp), data)
            _, report, got = issue(j, JOURNAL)
            assert not any(n == key for n, _, _ in got)
            assert (str(ids["closed"]), 0, truth["closed"]) in got
            assert all(row in others for row in got)
            assert not any(v["check"] == PROOF for c in report["candidates"] for v in c["evidence"])
            assert j.src.read_bytes() == data
        count += 1
    assert count == 14
    print("ET03i case", block, 4, sum(map(len, truth.values())), 2, len(truth["short"]), count, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    args = [Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0, 1, 3, 4)
    prior = args.pop(0) if len(args) in (1, 4) else None
    for kind in CASES:
        check(exe, kind, prior, args)

"""List a committed ring without requesting content. Remote, private images only."""
import json
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from active import Origin, be, crc, put
from active_names import Events
from replay_point import at, deletions, tags, verify
from restart import Job as Restart, compare, encoded, snapshot
from storage import striped
from selectfiles import Job
from xfsdevices import require_lab

LIST = ("--method", "replay-points", "--list-only")


def survey(job, *extra, valid=True):
    p = job.plan(*LIST, *extra)
    assert "+replay-catalog/1" in p["algorithm"]
    r, data = job.run(*LIST, *extra)
    assert not data and not r.get("candidates") and not r.get("receipts")
    assert not r["summary"].get("index_id") and not (job.out/("job-"+p["id"])).exists()
    progress, = r["filesystems"]
    if not valid:
        assert progress["status"] == "partial" and not progress.get("replay_window")
        assert any(x["check"] == "ext4 replay points" and x["result"] == "unavailable" for x in progress["issues"])
        return
    assert progress["status"] == "completed" and progress["objects"] == 0
    return progress["replay_window"]


def verify_known(src, w, shift=0):
    # Frame boundaries come from the original pre-rotation fixture.
    starts, counts, rows = 1, {}, []
    for i, _, _, _ in tags(src):
        seq = be(src.pages[i], 8)
        counts[seq] = counts.get(seq, 0)+1
    n = len(src.pages)-1
    position = lambda index: (index-1-shift) % n + 1
    for i, block in enumerate(src.pages[1:src.head], 1):
        if be(block, 0) != 0xc03b3998 or be(block, 4) != 2:
            continue
        seq = be(block, 8)
        rows.append(dict(sequence=str(seq), start=position(starts), commit=position(i),
                         blocks=i-starts+1, writes=counts.get(seq, 0), revocations=0))
        starts = i+1
    assert starts == src.head
    expected = dict(bits=32, first=rows[0]["sequence"], last=rows[-1]["sequence"], count=len(rows),
                    ring_start=1, ring_end=n+1, head=position(src.head), recent=rows[::-1][:64])
    assert expected == w, (expected, w)


def example(exe, before, src):
    with TemporaryDirectory() as name:
        root = Path(name)
        j = Job(exe, root, "ext4", src.image)
        w = survey(j)
        verify_known(src, w)
        assert not snapshot(j.out)
        # The transition is a new approved plan. No catalogue is accepted
        # as a file index or reused in place of the physical verification.
        point = deletions(src)[2]
        row, = [x for x in w["recent"] if int(x["sequence"]) == point]
        plan = j.plan(*at(row["sequence"]))
        path = root/"other.json"
        path.write_text(json.dumps(plan))
        cli(exe, "run", "--plan", path, "--approve", j.plan(*LIST)["id"], fail=True)
        assert not snapshot(j.out)
        r, data = j.run(*at(row["sequence"]))
        verify(src, point, 2, r, data)
        assert not r["filesystems"][0].get("replay_window")
        if before:
            (root/"older").mkdir()
            old = Job(before, root/"older", "ext4", src.image)
            old.plan(*LIST, fail=True)
            preview, _ = old.run(*at(point), "--list-only", "--save-index")
            old.exe = exe
            same = old.plan(*at(point), "--list-only", "--save-index")
            assert preview["summary"]["job_id"] == same["id"]
            r, data = old.run(*at(point), "--from-index", preview["summary"]["index_id"])
            verify(src, point, 2, r, data)
        assert (root/"source").read_bytes() == src.image
    print("JB02i selection", src.bs, "2 delivered")


def controls(exe, src):
    with TemporaryDirectory() as name:
        job = Job(exe, Path(name), "ext4", src.image)
        bad = [LIST[:-1], (*LIST, "--include-live"), (*LIST, "--save-index"), (*LIST, "--driver", "xfs"),
               (*LIST, "--method", "replay-journal"), (*LIST, "--replay-at", "0"),
               (*LIST, "--object", str(src.main)), (*LIST, "--directory", "archive"),
               (*LIST, "--match-sha256", "1"*64), (*LIST, *src.target)]
        for opts in bad:
            job.plan(*opts, fail=True)
        for i in (0, 1, src.head-1, len(src.slots)-1):
            survey(job, "--gap", f"{src.slots[i]+47}:1", valid=False)
        assert not snapshot(job.out)
    # An uncommitted descriptor and a later invalid chain cannot be offered.
    for i in (1, src.head-1):
        bad = bytearray(src.pages[i])
        bad[16] ^= 1
        with TemporaryDirectory() as name:
            job = Job(exe, Path(name), "ext4", src.compose({i:bad}))
            survey(job, valid=False)
    print("JB02i controls 10 invalid 4 gaps 2 checksums")


def rings(exe, src):
    pos = len(src.pages)-3
    rotated = src.compose(pages=src.pages[:1]+src.pages[4:]+src.pages[1:4], start=pos, anchor=pos)
    with TemporaryDirectory() as name:
        job = Job(exe, Path(name), "ext4", rotated)
        verify_known(src, survey(job), 3)
    with TemporaryDirectory() as name:
        job = Job(exe, Path(name), "ext4", Events().image())
        w = survey(job)
        assert (w["first"], w["last"], w["count"]) == ("4294967295", "0", 2)
        assert [row["sequence"] for row in w["recent"]] == ["0", "4294967295"]
        assert [row["revocations"] for row in w["recent"]] == [1, 0]
        result, data = job.run(*at(w["last"], "replay-empty"))
        assert data == [b"", b""]
    last = be(src.pages[src.head-1], 8)
    changes = {}
    for k in range(80):
        block = bytearray(src.bs)
        struct.pack_into(">III", block, 0, 0xc03b3998, 2, last+k+1)
        put(block, 16, crc(block, src.seed))
        changes[src.head+k] = block
    extended = src.compose(changes)
    with TemporaryDirectory() as name:
        job = Job(exe, Path(name), "ext4", extended)
        w = survey(job)
        assert int(w["first"]) == src.sequence and int(w["last"]) == last+80
        assert w["count"] == last+81-src.sequence and len(w["recent"]) == 64
        for j, row in enumerate(w["recent"]):
            i = src.head+79-j
            assert row == dict(sequence=str(last+80-j), start=i, commit=i, blocks=1, writes=0, revocations=0)
        # Points older than the displayed details still exist in the range.
        point = deletions(src)[1]
        assert point < int(w["recent"][-1]["sequence"])
        r, data = job.run(*at(point))
        verify(src, point, 1, r, data, extended)
    print("JB02i physical wrap sequence wrap 80 extra 64 detailed")


def consistency(exe, src):
    with TemporaryDirectory() as name:
        root = Path(name)
        j = Job(exe, root, "ext4", src.image)
        job_id = j.plan(*LIST)["id"]
        initial = survey(j)
        path = j.work/("job-"+job_id)/"state.json"
        original = path.read_bytes()
        for key in ("first", "last", "count", "commit", "sequence", "remove"):
            record = json.loads(original)
            state = record["body"]
            assert digest(encoded(state)) == record["digest"]
            p, = state["report"]["filesystems"]
            w = p["replay_window"]
            if key in ("first", "last"):
                w[key] = str(int(w[key])+1)
            elif key == "count":
                w[key] += 1
            elif key == "remove":
                del p["replay_window"]
            elif key == "commit":
                w["recent"][0]["commit"] += 1
            else:
                w["recent"][0]["sequence"] = w["first"]
            record["digest"] = digest(encoded(state))
            try:
                path.write_bytes(encoded(record))
                cli(exe, "query", "--work", j.work, "--job", job_id, fail=True)
            finally:
                path.write_bytes(original)
        view = cli(exe, "query", "--work", j.work, "--job", job_id)
        assert view["filesystems"][0]["replay_window"] == initial
    print("JB02i record 6 inconsistent summaries refused")


def restart(exe, src):
    with TemporaryDirectory() as name:
        root = Path(name)
        spec = striped(root, src.image, 64<<10, 4)
        worker = Path(os.environ["DRE_RESTART_TEST"])
        ref = None
        for stage in ("direct", "created", "listing-batch", "done"):
            job = Restart(exe, worker, root/stage, spec, ("--driver", "ext4"))
            p = job.plan(*LIST)
            if stage == "direct":
                job.call("run", p)
                ref = job.report(p)
                verify_known(src, ref["filesystems"][0]["replay_window"])
                continue
            job.stop(p, stage)
            for _ in range(2):
                job.call("resume", p)
                compare(job.report(p), ref)
                assert not snapshot(job.out)
    print("JB02i restart 3 exits 6 resumes")


def main(exe, before):
    require_lab()
    for bs in (1024, 2048, 4096):
        src = Origin(bs)
        example(exe, before, src)
    controls(exe, src)
    rings(exe, src)
    consistency(exe, src)
    restart(exe, src)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)

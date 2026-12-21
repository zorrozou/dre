"""Add an MD member to a new job without changing the original. Remote only."""
import copy
import json
import os
from pathlib import Path
import sys
import tempfile

from acceptance import cli, digest, record
from ext4 import kernel_image
from lvm import START, PE, M
from lvmthin import META
from md import examine, UUID
from mdread import graph as mdgraph
from parity import encode, fingerprint
from restart import Job, snapshot, compare
from stack import combine, compact, REPORT, DAMAGE


def result(job, first, second, *args, fail=False):
    return cli(job.exe, "query", "--work", job.work, "--job", second["id"],
               "--compare", first["id"], *args, fail=fail)


def verify_pages(job, a, b, page):
    rows = []
    offset = 0
    while True:
        one = result(job, a, b, "--limit", 1, "--offset", offset)
        assert one["counts"] == page["counts"] and one["rows"] == page["rows"]
        rows.extend(one["items"])
        assert len(rows) == offset+1
        if "next" not in one:
            break
        offset = one["next"]
        assert offset == len(rows)
    assert rows == page["items"] and len(rows) == page["rows"]
    assert len({row["candidate_id"] for row in rows}) == len(rows)
    assert not result(job, a, b, "--offset", len(rows)).get("items")
    summary = result(job, a, b, "--summary")
    assert summary["counts"] == page["counts"] and "items" not in summary
    for bad in (["--tree"], ["--limit", 257], ["--offset", -1], ["--offset", len(rows)+1],
                ["--summary", "--limit", 1], ["--object", "12"], ["--directory", "docs"]):
        result(job, a, b, *bad, fail=True)


def missing_view(spec, member):
    old = copy.deepcopy(spec)
    old["members"] = [x for x in old["members"] if x["id"] != member]
    old["views"][1]["inputs"].remove(member)
    return old


def assemble(root, kind):
    if kind == "lucene":
        image = (b"U"*(PE-139)+record()).ljust(4*PE, b"|")
    else:
        image = kernel_image("xfs-join" if kind == "joint" else kind)
    body = record() if kind in ("lucene", "joint") else REPORT
    at = image.index(body) + 911
    disk, table = compact(root, image, at)
    blocks = encode(disk, 5, 5, 3, PE)
    absolute = START + META + table[at//PE]*PE + at%PE
    slot = (absolute//PE) % 2
    physical = (absolute//(2*PE))*PE + absolute%PE
    assert physical%PE+DAMAGE <= PE
    complete = combine(mdgraph(root, blocks, len(disk), level=5, layout=5, unit=PE,
                               holes={2: [(physical, DAMAGE)]},
                               options=dict(array=UUID.hex(), events=37)), "prior", len(image))
    member = "leaf"+str(slot)
    for leaf in complete["members"]:
        text = examine(leaf["path"])
        assert "Events" in text and "raid5" in text
    return image, body, blocks, slot, complete, missing_view(complete, member)


def check_shared(r, files):
    partial, = [c for c in r["candidates"] if c["region"]["length"] == 3*M]
    assert partial["grade"] == "partial" and partial["readable"] == 2*M
    shared = b"S"*M+b"M"*M+b"E"*M
    delivered = bytearray(3*M)
    result = []
    for row, body in zip(r["receipts"], files):
        if row["candidate_id"] == partial["id"]:
            offset = row["logical"]["offset"]
            assert shared[offset:offset+len(body)] == body
            delivered[offset:offset+len(body)] = body
        else:
            result.append(body)
    assert delivered == b"S"*M+bytes(M)+b"E"*M
    return result


def restore(exe, worker, kind):
    with tempfile.TemporaryDirectory() as base:
        root = Path(base)
        image, body, blocks, slot, full, old = assemble(root, kind)
        member = "leaf"+str(slot)
        args = ["--driver", "xfs", "--driver", "lucene"] if kind == "joint" else ["--driver", kind, "--allow-partial"]
        args += ["--window", 65521]
        opts = ["--save-index"] if kind not in ("lucene", "joint") else []
        job = Job(exe, worker, root/"main", old, args)
        paths = [Path(x["path"]) for x in full["members"]]
        original = [digest(f.read_bytes()) for f in paths]
        a = job.plan(*opts)
        job.stop(a, "validated" if kind == "joint" else "published")
        result(job, a, a, fail=True)
        job.call("resume", a)
        before = job.report(a)
        assert before["coverage"]["missing"] == DAMAGE and before["summary"]["status"] == "partial"
        other = [] if kind in ("joint", "lucene") else [b"", b"abc"]
        pieces = job.files(a, before)
        if kind == "xfs":
            check_shared(before, pieces)
        if kind != "joint":
            partial, = [c for c in before["candidates"] if c["grade"] == "partial" and c["region"]["length"] == len(body)]
            wanted = bytearray(len(body))
            for rec, part in zip(before["receipts"], pieces):
                if rec["candidate_id"] == partial["id"]:
                    start = rec["logical"]["offset"]
                    assert part == body[start:start+len(part)]
                    wanted[start:start+len(part)] = part
            assert wanted == body[:911]+bytes(DAMAGE)+body[911+DAMAGE:]
        else:
            assert not pieces
        prior = job.preserve(a)
        job.spec.write_text(json.dumps(full))
        if opts:
            stale = job.plan("--from-index", before["summary"]["index_id"])
            job.call("run", stale, fail=True)
            assert not job.output(stale).exists()
        b = job.plan(*opts)
        assert a["id"] != b["id"]
        cli(exe, "run", "--plan", job.root/(b["id"]+".json"), "--approve", a["id"], fail=True)
        job.stop(b, "published")
        result(job, a, b, fail=True)
        for _ in range(2):
            job.call("resume", b)
        after = job.report(b)
        assert after["coverage"]["missing"] == 0
        assert after["summary"]["status"] == ("partial" if kind == "xfs" else "completed")
        files = job.files(b, after)
        assert sorted(check_shared(after, files) if kind == "xfs" else files) == sorted(other+[body])
        fingerprint(job.root, after, image)
        control = Job(exe, worker, root/"control", full, args)
        p = control.plan(*opts)
        control.call("run", p)
        compare(after, control.report(p))
        assert job.preserve(a) == prior
        page = result(job, a, b)
        assert page["members_added"] == [dict(view="array", array=UUID.hex(), slot=slot, member=member)]
        counts = page["counts"]
        assert counts["newly_whole"] == 1 and counts["no_longer_whole"] == 0
        assert counts["before"]["whole"] == len(other)
        assert counts["after"]["whole"] == len(other)+1
        assert counts["after"]["written"] == len(body)+sum(map(len, other))+(2*M if kind == "xfs" else 0)
        n = len(body) if kind == "joint" else DAMAGE
        equal = sum(rec["logical"]["length"] for rec in after["receipts"] if rec in (before["receipts"] or []))
        assert equal >= sum(map(len, other))
        assert counts["bytes"] == dict(added=n, removed=0, equal_hash=equal,
                                        different_hash=0, overlap_unchecked=after["summary"]["written"]-equal-n), page
        changed, = [x for x in page["items"] if x["bytes"]["added"]]
        assert changed["added_ranges"] == [dict(offset=0 if kind == "joint" else 911, length=n)]
        if kind == "joint":
            assert counts["after"]["candidates"] == 2 and counts["after"]["receipts"] == 1
            assert after["summary"]["coalesced_deliveries"] == 1
        self_diff = result(job, b, b)
        assert self_diff["counts"]["bytes"]["equal_hash"] == after["summary"]["written"]
        assert self_diff["counts"]["bytes"]["added"] == 0
        result(job, b, a, fail=True)
        verify_pages(job, a, b, page)
        if kind == "lucene":
            invalid(job, root, a, b, blocks, full, slot)
        assert [digest(f.read_bytes()) for f in paths] == original
        assert job.preserve(a) == prior
        saved = snapshot(job.work)
        for path in paths:
            path.rename(path.with_suffix(".offline"))
        job.out.rename(root/"offline-output")
        assert result(job, a, b) == page and snapshot(job.work) == saved
        print("S29", kind, "slot", slot, "prior receipts", len(pieces), "now", after["summary"]["delivered"],
              counts["bytes"], "old files intact, offline query passed", flush=True)


def invalid(job, root, a, b, blocks, full, slot):
    # A same-size but older member is present in the plan and excluded by MD.
    for mode in ("stale", "copy", "scope"):
        folder = root/mode
        folder.mkdir()
        extra = []
        spec = copy.deepcopy(full)
        if mode == "scope":
            extra = ["--max-record", 1 << 20]
        else:
            replacement = mdgraph(folder, blocks, 2*len(blocks[0]), level=5, layout=5, unit=PE,
                                  params={slot: dict(events=36)} if mode == "stale" else {})
            j = slot if mode == "stale" else 1-slot
            spec["members"][j]["path"] = replacement["members"][j]["path"]
        job.spec.write_text(json.dumps(spec))
        p = job.plan(*extra)
        job.call("run", p)
        if mode == "stale":
            assert job.report(p)["coverage"]["missing"] == DAMAGE
        result(job, a, p, fail=True)
        result(job, b, p, fail=True)


if __name__ == "__main__":
    assert os.environ.get("DRE_REMOTE_LAB") == "1" and os.getuid() != 0
    cases = ["lucene"]
    if os.environ.get("DRE_PRIVATE_MOUNT") == "1":
        cases.extend(["ext4", "xfs", "ntfs", "joint"])
    for case in cases:
        restore(Path(sys.argv[1]), Path(sys.argv[2]), case)

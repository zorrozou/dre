"""RU03h. Query explicit selections without opening the image or the output."""
import gzip
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from carve_thin import DRIVERS, fixture, picture
from marker_selection import flags
from mixed_index import SAVE, run
from queryreports import GZIP, lines, output
from restart import Job, encoded, snapshot
from xfsdevices import require_lab

ONLY = "--selected-only"
PAGE = "--jsonl"


def rows(exe, ref, *opts, limit=64):
    pages, result, sizes = [], [], []
    cursor = ()
    pin = None
    while True:
        raw = output(exe, "query", *ref, PAGE, *opts, "--limit", limit, *cursor)
        header, part = lines(raw)
        assert header["query"].get("selected_only", False) == (ONLY in opts)
        assert header["query"]["offset"] == len(result)
        assert header["query"]["limit"] == limit
        if pages:
            assert header["stats"] == pin
        else:
            pin = header["stats"]
        pages.append(raw)
        result.extend(part)
        sizes.append(len(part))
        if "next" not in header:
            assert len(result) == header["matched"]
            break
        assert len(part) == limit and header["next"] == len(result)
        cursor = ("--offset", len(result), "--snapshot", pin["snapshot"])
    return result, pages, sizes, pin


def pack(rows):
    return json.dumps(rows, ensure_ascii=False, separators=(",", ":")).encode()


def result(item):
    return [item["candidate_id"], item["disposition"], item["whole"], item["receipts"], item["written"]]


def by_position(exe, ref, indices, expected):
    # Optimistic comparison: another caller already knows the correct
    # contiguous runs in this exact, unfiltered checkpoint. Such hints
    # alone do not establish a match, so compare the returned IDs as well.
    batches = []
    for i in indices:
        if not batches or i != sum(batches[-1]) or batches[-1][1] == 64:
            batches.append([i, 0])
        batches[-1][1] += 1
    replies, seen, pin = [], [], None
    for first, n in batches:
        tail = () if pin is None else ("--snapshot", pin)
        reply = output(exe, "query", *ref, PAGE, "--offset", first, "--limit", n, *tail)
        header, items = lines(reply)
        assert header["query"] == dict(offset=first, limit=n)
        assert len(items) == n
        assert pin is None or header["stats"]["snapshot"] == pin
        pin = header["stats"]["snapshot"]
        replies.append(reply)
        seen.extend(result(x) for x in items)
    assert seen == expected
    return replies


def scenario(exe, n, wanted, count=None, trial=0, prior=None):
    # Independently generate the expected identities, grade, count and byte
    # totals. The last selected ID is on the very last unfiltered page.
    blobs = [gzip.compress(f"synthetic object {i:06d}".encode(), mtime=0) for i in range(n)]
    indices = list(range(wanted-1))+[n-1]
    permitted = [i for j, i in enumerate(indices) if j % 2 == 0]
    ids, offset = [], 0
    for blob in blobs:
        ids.append(f"gzip-{offset:016x}-{offset+len(blob):016x}")
        offset += len(blob)+1
    expected = [[ids[i], "complete" if i in permitted else "withheld", i in permitted,
                 int(i in permitted), len(blobs[i]) if i in permitted else 0] for i in indices]
    with TemporaryDirectory() as td:
        root = Path(td)
        image = root/"image"
        image.write_bytes(b"!".join(blobs))
        image.chmod(0o400)
        spec = dict(members=[dict(id="disk", path=str(image))], target="disk")
        j = Job(exe, None, root/"job", spec, GZIP)
        p = j.plan(*SAVE)
        inventory, _ = run(j, p)
        assert [x["id"] for x in inventory["candidates"]] == ids
        key = inventory["summary"]["index_id"]
        match = [v for i in permitted for v in ("--match-sha256", digest(blobs[i]))]
        q = j.plan(*flags(key, [ids[i] for i in reversed(indices)]), *match)
        report, files = run(j, q)
        assert files == [blobs[i] for i in permitted]
        assert report["summary"]["digest_matches"] == len(permitted)
        ref = ("--work", j.work, "--job", q["id"])
        saved = snapshot(j.work)
        image.rename(root/"absent")
        j.out.rename(root/"elsewhere")
        raw = output(exe, "query", *ref)
        assert json.loads(raw) == report
        before, original, full_sizes, stats = rows(exe, ref)
        after, selected, sizes, current = rows(exe, ref, ONLY)
        assert current == stats and current["finished"] and current["candidates"] == n
        assert current.get("selection_excluded", 0) == n-wanted
        assert len(before) == n and len(after) == wanted
        assert after == [x for x in before if not x.get("selection_excluded")]
        assert [result(x) for x in after] == expected
        assert len({(x["driver"], x["grade"]) for x in before}) == 1
        assert sizes == [64]*(wanted//64)+([wanted%64] if wanted%64 else [])
        assert sum(full_sizes) == n
        known = by_position(exe, ref, indices, expected)
        if count is not None:
            print("RU03h tokens", trial, n, wanted, len(permitted), len(original), len(selected),
                  count(raw), count(pack(report)), sum(map(count, original)), sum(map(count, selected)),
                  count(pack(expected)), len(known), sum(map(count, known)), flush=True)
        else:
            page, _, _, same = rows(exe, ref, "--driver", "gzip", ONLY, "--grade", after[0]["grade"], limit=5)
            assert page == after and same == current
            assert rows(exe, ref, ONLY, "--driver", "lucene")[0] == []
            assert rows(exe, ref, ONLY, "--grade", "partial")[0] == []
            # Every row must be tied to this exact snapshot, with no partial output on rejection.
            prefix = (exe, "query", *ref)
            for combo in ((), ("--summary",), ("--tree",), ("--stats",), ("--directory-tree",),
                          ("--receipt-sha256", digest(blobs[0])), (PAGE, "--snapshot", "f"*64),
                          (PAGE, "--limit", 257), (PAGE, "--offset", -1), (PAGE, "--object", "1")):
                output(*prefix, *combo, ONLY, fail=True)
            output(exe, "query", "--work", j.work, "--job", p["id"], PAGE, ONLY, fail=True)
            if prior:
                assert rows(prior, ref)[0] == before
                output(prior, "query", *ref, PAGE, ONLY, fail=True)
            print("RU03h page", n, wanted, len(permitted), len(original), len(selected), 11, flush=True)
        assert snapshot(j.work) == saved and not image.exists() and not j.out.exists()


def filesystems(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        views, _, _, _ = fixture(root)
        image = root/"volume"
        image.write_bytes(views["prior"])
        image.chmod(0o400)
        spec = dict(members=[dict(id="disk", path=str(image))], target="disk")
        j = Job(exe, None, root/"mixed", spec, DRIVERS)
        live = ("--include-live",)
        source, _ = run(j, j.plan(*live, *SAVE))
        key = source["summary"]["index_id"]
        primary, = [x for x in source["candidates"] if x["driver"] == "ext4"]
        alias, = [x for x in source["candidates"] if x["driver"] == "png" and x.get("correlation")]
        frame, = [x for x in source["candidates"] if x["driver"] == "png" and not x.get("correlation")]
        choice = [alias["id"], frame["id"]]
        for review in (True, False):
            plan = j.plan(*live, *flags(key, choice), *(("--report-only",) if review else ()))
            r, bodies = run(j, plan)
            assert bodies == ([] if review else [picture("unchanged")])
            ref = ("--work", j.work, "--job", plan["id"])
            selected, _, _, stats = rows(exe, ref, ONLY, limit=1)
            assert stats["candidates"] == 4 and stats["selection_excluded"] == 2
            assert [x["candidate_id"] for x in selected] == choice
            assert selected[0]["coalesced"] and not selected[0]["receipts"]
            assert selected[1]["whole"] == (not review)
            assert rows(exe, ref, ONLY, "--driver", "ext4")[0] == []
            # The mixed index retained this filesystem row for correlation.
            # A name search must stay inside the explicit selection.
            from versions import versions
            assert not versions(exe, j.work, [plan["id"]], [], "--min-size", 0)["rows"]
            assert versions(exe, j.work, [source["summary"]["job_id"]], [], "--min-size", 0)["rows"] == 1
        # Ordinary filesystem selection already removes other candidates.
        j = Job(exe, None, root/"fs", spec, ("--driver", "ext4"))
        obj = primary["file"]["key"]["object"]
        for flags_fs in (("--object", obj), ("--candidate", primary["id"]), ("--object", "999999")):
            plan = j.plan(*live, *flags_fs)
            _, parts = run(j, plan)
            ref = ("--work", j.work, "--job", plan["id"])
            page = rows(exe, ref, ONLY)[0]
            assert page == rows(exe, ref)[0]
            if flags_fs[1] == "999999":
                assert not page and not parts
            else:
                assert [x["candidate_id"] for x in page] == [primary["id"]]
                assert parts == [picture("old")]
        q = j.plan(*live, "--candidate", primary["id"], "--list-only")
        report, _ = run(j, q)
        ref = ("--work", j.work, "--job", q["id"])
        assert rows(exe, ref, ONLY)[0][0]["disposition"] == "listed"
        # Offline records require both the plan binding and the selected ID.
        path = j.work/("job-"+q["id"])/"state.json"
        valid = path.read_bytes()
        for key in ("candidate", "plan"):
            r = json.loads(valid)
            body = r["body"]
            assert digest(encoded(body)) == r["digest"]
            if key == "candidate":
                body["report"]["candidates"][0]["id"] = "ext4-"+"2"*64
            else:
                body["plan"]["request"]["candidate_ids"].append("ext4-"+"f"*64)
            r["digest"] = digest(encoded(body))
            path.write_bytes(encoded(r))
            output(exe, "query", *ref, PAGE, ONLY, fail=True)
            path.write_bytes(valid)
        assert j.report(q) == report
        print("RU03h filesystems", 2, 4, 2, flush=True)


def interrupted(exe):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    with TemporaryDirectory() as td:
        root = Path(td)
        image = root/"image"
        part = gzip.compress(b"same-body"*50, mtime=0)
        image.write_bytes(part*67)
        image.chmod(0o400)
        spec = dict(members=[dict(id="disk", path=str(image))], target="disk")
        stages = ("index-loaded", "validation-batch", "validated", "published", "receipt")
        for stage in stages:
            j = Job(exe, worker, root/stage, spec, GZIP)
            inventory, _ = run(j, j.plan(*SAVE))
            ids = [inventory["candidates"][i]["id"] for i in (0, 66)]
            q = j.plan(*flags(inventory["summary"]["index_id"], ids))
            ref = ("--work", j.work, "--job", q["id"])
            j.stop(q, stage)
            saved = j.preserve(q)
            seal = cli(exe, "query", *ref, "--stats")["snapshot"]
            output(exe, "query", *ref, PAGE, ONLY, fail=True)
            assert j.preserve(q) == saved
            j.call("resume", q)
            output(exe, "query", *ref, PAGE, ONLY, "--snapshot", seal, fail=True)
            selected = rows(exe, ref, ONLY, limit=1)[0]
            assert [x["candidate_id"] for x in selected] == ids
            assert all(x["whole"] and x["written"] == len(part) for x in selected)
        print("RU03h exits", len(stages), 2*len(stages), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    for n, wanted in ((1, 1), (16, 3), (96, 3), (512, 3), (130, 65)):
        scenario(exe, n, wanted, prior=prior)
    filesystems(exe)
    interrupted(exe)

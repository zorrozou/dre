"""RU03m. Compare ordinary delivery receipts across trusted checkpoints."""
import argparse
from collections import Counter
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record
from outputprefix import ONE, SAMPLE
import pdfdocs
from preview import Pair
from queryreports import BODY, GZIP, LUCENE, output
from rawgaps import METHOD, ZERO, sample
from receiptcheck import review
from restart import Job, encoded, snapshot
from versions import EXT, SCOPE, prepare, submit

PART = "--allow-partial"


def ask(exe, work, ids, *opts, fail=False):
    fields = ["inventory", "--work", work]
    for key in ids:
        fields.extend(("--job", key))
    raw = output(exe, *fields, *opts, fail=fail)
    if fail:
        return
    r = json.loads(raw)
    assert len(r["token"]) == 64 and not r["checked_now"]
    assert str(work.parent).encode() not in raw
    assert all(s not in raw for s in (b"docs/", b"private-empty-name", b"candidate_id", b".bin"))
    t = r["totals"]
    assert t["receipts"] == sum(t[k] for k in ("whole", "limited", "fragments", "hypotheses"))
    assert t["whole"] == t["verified"] + t["structured"] + t["mapped"]
    assert t["whole"] == r["contents"] + r["extra_copies"]
    assert t["whole_bytes"] == r["content_bytes"] + r["extra_bytes"]
    for k, v in t.items():
        if not isinstance(v, bool):
            assert v == sum(a["totals"][k] for a in r["sources"]), k
    return r


def defaults(exe, prior):
    with TemporaryDirectory() as td:
        root = Path(td)
        work = root/"jobs"
        work.mkdir()
        results = []
        for i, (raw, flags) in enumerate((
                (BODY + b"!" + BODY, GZIP), (BODY, (*GZIP, "--match-sha256", digest(BODY))),
                (BODY, (*GZIP, "--report-only")), (BODY, (*GZIP, "--match-sha256", digest(b"no"))))):
            folder = root/str(i)
            folder.mkdir()
            j = Pair(exe, folder, raw)
            j.work = work
            p = j.plan(*flags)
            r = j.run(p)
            results.append((j, p, r))
        ids = [p["id"] for j, p, r in results]
        if prior:
            ask(prior, work, ids[:1], fail=True)
        assert "inventory" in cli(exe, "capabilities")["commands"]
        a = ask(exe, work, ids[:2])
        t = a["totals"]
        assert a["contents"] == a["duplicate_groups"] == a["original_contents"] == 1
        assert a["extra_bytes"] == len(BODY)*2 and a["rows"] == 1 and a["extra_copies"] == 2
        assert t["receipts"] == t["whole"] == t["verified"] == 3 and t["original_matches"] == 1
        row, = a["items"]
        assert row["copies"] == 3 and row["jobs"] == 2 and row["sha256"] == digest(BODY)
        no = ask(exe, work, ids[3:])
        assert no["rows"] == no["contents"] == no["totals"]["receipts"] == 0 and "items" not in no
        token = a["token"]
        before = snapshot(work)
        for bad in ([], ["."], [ids[0], ids[0]], [ids[0], ids[1]+"@"], ids[:3],
                    [ids[0]+"@"+"f"*64], [ids[0], "f"*64], [f"{i:064x}" for i in range(129)]):
            ask(exe, work, bad, fail=True)
        for opts in (("--offset", 1), ("--offset", -1), ("--limit", -1), ("--limit", 0), ("--limit", 257),
                     ("--summary", "--offset", 0), ("--summary", "--limit", 1), ("--token", ""),
                     ("--token", token, "--token", token), ("--token", "f"*64), ("--token", token, "--duplicates-only"),
                     ("--output", root), ("--name", "x"), ("--approve", ids[0]), ("path",)):
            ask(exe, work, ids[:2], *opts, fail=True)
        ask(exe, work, ids[1::-1], "--token", token, fail=True)
        assert before == snapshot(work)
        j, p, r = results[0]
        assert review(j, p)["all_verified"]
        dest = j.target/("job-"+p["id"])/r["receipts"][0]["file"]
        dest.chmod(0o600)
        dest.write_bytes(bytes(len(BODY)))
        assert a == ask(exe, work, ids[:2])
        assert not review(j, p, code=2)["all_verified"]
        print("RU03m historical 3 copies 2 jobs 1 original 24 invalid inputs changed output detected by verify")

        path = work/("job-"+ids[0])/"state.json"
        clean = path.read_bytes()
        for i in range(12):
            env = json.loads(clean)
            rep = env["body"]["report"]
            x, y = rep["receipts"]
            if i == 0: y["file"] = "../out"
            if i == 1: y["verified"] = False
            if i == 2: y["logical"]["length"] -= 1
            if i == 3: y["sha256"] = "invalid"
            if i == 4: y["candidate_id"] = "unknown"
            if i == 5: y["inferred_zero_bytes"] = 1
            if i == 6: y["file"] = x["file"]
            if i == 7: rep["receipts"].reverse()
            if i == 8: rep["summary"]["written"] -= 1
            if i == 9: rep["summary"]["job_id"] = ids[1]
            if i == 10: rep["candidates"][1]["checked_sha256"] = y["sha256"]
            if i == 11: rep["candidates"][1]["selection_excluded"] = True
            env["digest"] = digest(encoded(env["body"]))
            changed = encoded(env)
            assert changed != clean
            path.write_bytes(changed)
            ask(exe, work, ids[1::-1], "--limit", 1, fail=True)
            ask(exe, work, ids[1::-1], "--summary", fail=True)
            assert path.read_bytes() == changed
            path.write_bytes(clean)
        assert ask(exe, work, ids[:2]) == a and snapshot(work) == before
        print("RU03m corrupt 12 resealed contradictions 24 refusals no partial rows")


def mixed(exe, attached=None):
    from squashfs import make
    with TemporaryDirectory() as td:
        root = Path(td)
        before, after, aliases, old, new = prepare(root)
        pdf = pdfdocs.original()
        rev = pdfdocs.append(pdf, 1)
        fs = make({"docs/body": BODY, "docs/private-empty-name": b"", "docs/second": BODY})
        prior, orig = sample(4096)
        work = root/"work"
        work.mkdir()
        start = before.index(old)
        jobs = []
        for i, (raw, opts) in enumerate((
                (before, (*EXT, *SCOPE)), (after, (*EXT, *SCOPE)), (aliases, (*EXT, *SCOPE)), (aliases, EXT),
                (before, (*EXT, *SCOPE, "--gap", f"{start+17}:73", PART)),
                (before, (*EXT, *SCOPE, "--match-sha256", digest(old))),
                (BODY*3, GZIP), (BODY, (*GZIP, "--match-sha256", digest(BODY))), (BODY, (*GZIP, "--trim")),
                (BODY+b"x"*4096, (*GZIP, "--carve-raw-fragments", "--blocksize", 512, PART, "--gap", "800:5")),
                (BODY, (*GZIP, PART, "--copy-to-limit", "--max-write", 17)),
                (SAMPLE, (*GZIP, *ONE, PART)), (record(), (*LUCENE, "--gap", "2048:1024", PART)),
                (prior, (*METHOD, "--prior-block-size", 4096, *ZERO, "--match-sha256", digest(orig))),
                (fs, ("--driver", "squashfs", "--include-live")), (rev, ("--driver", "pdf")),
                (BODY, (*GZIP, "--match-sha256", digest(b"unrelated"))))):
            jobs.append(submit(exe, root, work, i, raw, opts))
        ids = [p["id"] for j, p, r, d in jobs]
        pins = [p["id"]+"@"+d["snapshot"] for j, p, r, d in jobs]
        actual = []
        for j, p, r, d in jobs:
            files = j.target/("job-"+p["id"])
            pieces = [(files/x["file"]).read_bytes() for x in r["receipts"] or []]
            actual.append(pieces)
            j.src.rename(j.root/"absent")
            j.target.rename(j.root/"unavailable")
        saved = snapshot(work)
        all_rows = ask(exe, work, ids)
        rows = all_rows["items"]
        t = all_rows["totals"]
        assert t == dict(receipts=25, bytes=sum(len(b) for group in actual for b in group), whole=18,
                         whole_bytes=7*len(old)+8*len(BODY)+len(pdf)+len(rev), mapped=10, structured=2, verified=6,
                         original_matches=2, without_confirmed_label=8, confirmed_labels=14, ntfs_shared_mapping_whole=0,
                         fragments=5, prefix_fragments=1, limited=1, hypotheses=1, inferred_zero_bytes=4096, excluded_raw_files=4,
                         excluded_trim_files=1), t
        assert all_rows["rows"] == all_rows["contents"] == 6 and all_rows["distinct_labels"] == 8
        assert all_rows["original_contents"] == all_rows["duplicate_groups"] == 2
        assert all_rows["conflicting_labels"] == 1
        expected = Counter({old: 6, new: 1, BODY: 8, b"": 1, pdf: 1, rev: 1})
        assert all_rows["content_bytes"] == sum(map(len, expected))
        assert {r["sha256"]: r["copies"] for r in rows} == {digest(k): v for k, v in expected.items()}
        for row in rows:
            b = actual[row["first_source"]][row["first_receipt"]]
            assert digest(b) == row["sha256"] and len(b) == row["size"]
            assert row["jobs"] == sum(b in source for source in actual)
            assert row["copies"] == row["mapped"] + row["verified"] + row["structured"]
            assert row["original_matches"] == int(b in (BODY, old))
        assert (rows[2]["mapped"], rows[2]["verified"], rows[2]["original_matches"]) == (2, 6, 1)
        assert [s["totals"]["confirmed_labels"] for s in all_rows["sources"][2:4]] == [3, 4]
        summary = ask(exe, work, pins, "--summary")
        assert summary == {k: v for k, v in all_rows.items() if k != "items"}
        for size in (1, 2, 4):
            start = 0
            while True:
                page = ask(exe, work, pins, "--token", summary["token"], "--offset", start, "--limit", size)
                assert page["items"] == rows[start:start+size] and page["totals"] == t and page["rows"] == 6
                if "next" not in page:
                    assert start + size >= 6
                    break
                start += size
                assert page["next"] == start
        assert not ask(exe, work, pins, "--token", summary["token"], "--offset", 2**31-1).get("items")
        dup = ask(exe, work, ids, "--duplicates-only")
        assert dup["items"] == [r for r in rows if r["copies"] > 1]
        assert dup["totals"] == t and dup["rows"] == 2
        assert snapshot(work) == saved
        if attached is not None:
            attached(work, pins, all_rows, actual)
        print("RU03m offline", len(jobs), t["receipts"], t["whole"], all_rows["contents"], t["original_matches"],
              all_rows["distinct_labels"], all_rows["conflicting_labels"], "two PDF revisions distinct")


def restart(exe):
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    with TemporaryDirectory() as td:
        root = Path(td)
        image = root/"image"
        image.write_bytes(bytes((4<<20)-2)+BODY*70)
        image.chmod(0o400)
        spec = dict(members=[dict(id="m", path=str(image))], target="m")
        for stage in ("batch", "validation-batch", "published", "receipt", "done"):
            j = Job(exe, worker, root/stage, spec, GZIP)
            p = j.plan()
            ids = [p["id"]]
            j.stop(p, stage, second=stage == "validation-batch")
            before = j.preserve(p)
            initial = ask(exe, j.work, ids, fail=stage != "done")
            assert j.preserve(p) == before
            j.call("resume", p)
            page = ask(exe, j.work, ids)
            if initial:
                ask(exe, j.work, ids, "--token", initial["token"], fail=True)
            assert page["contents"] == 1 and page["extra_copies"] == 69 and page["totals"]["whole"] == 70
            assert j.files(p, j.report(p)) == [BODY]*70
        print("RU03m restart 5 exits 70 originals 1 distinct 69 repeats stale token rejected")


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Use the test lab")
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--prior", type=Path)
    parser.add_argument("--images", action="store_true")
    args = parser.parse_args()
    exe = args.exe.resolve()
    defaults(exe, args.prior.resolve() if args.prior else None)
    if args.images:
        mixed(exe)
    if os.getenv("DRE_RESTART_TEST"):
        restart(exe)

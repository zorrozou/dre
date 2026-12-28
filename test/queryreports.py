"""Checkpoint queries on synthetic images. No live input or model requests."""
from collections import Counter
from contextlib import contextmanager
import gzip
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record

GZIP = ("--driver", "gzip")
LUCENE = ("--driver", "lucene")
BODY = gzip.compress(b"ordinary synthetic body" * 49, mtime=0)


def output(exe, *args, fail=False):
    p = subprocess.run([exe, *map(str, args)], capture_output=True, timeout=60)
    if fail:
        assert p.returncode and not p.stdout, (args, p.returncode, len(p.stdout))
    else:
        assert not p.returncode and p.stdout.endswith(b"\n"), (args, p.stderr[-256:])
    return p.stdout


@contextmanager
def job(exe, image, *opts, fail=False):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        src, work, out, plan = [root/name for name in ("disk", "work", "out", "plan")]
        work.mkdir()
        out.mkdir()
        src.write_bytes(image)
        src.chmod(0o400)
        dest = [] if "--list-only" in opts else ["--output", out]
        p = cli(exe, "plan", "--source", src, "--work", work, *dest, *opts)
        plan.write_text(json.dumps(p))
        cli(exe, "run", "--plan", plan, "--approve", p["id"], fail=fail)
        ref = ("--work", work, "--job", p["id"])
        src.rename(root/"off-disk")
        out.rename(root/"off-out")
        yield ref


def lines(b):
    rows = [json.loads(line) for line in b.splitlines()]
    header, end = rows[0], rows[-1]
    assert header["event"] == "summary"
    assert end == dict(event="end", job_id=header["stats"]["job_id"], returned=len(rows)-2)
    assert header["returned"] == end["returned"]
    assert all(x["event"] == "candidate" for x in rows[1:-1])
    return header, rows[1:-1]


def audit(exe, ref, page=5):
    full = cli(exe, "query", *ref)
    candidates, receipts = full["candidates"] or [], full["receipts"] or []
    s = full["summary"]
    assert cli(exe, "query", *ref, "--summary") == s
    raw = output(exe, "query", *ref, "--stats")
    assert len(raw.splitlines()) == 1
    a = json.loads(raw)
    assert a["by_grade"] == Counter(c["grade"] for c in candidates)
    assert a["by_disposition"] == Counter(c["disposition"] for c in candidates)
    assert a["receipts"] == len(receipts) == s["delivered"]
    assert a["delivered_candidates"] == len({r["candidate_id"] for r in receipts})
    assert a["gaps"] == len(s.get("gaps", []))
    assert a["gap_bytes"] == sum(g["length"] for g in s.get("gaps", []))
    for k in ("job_id","status","scanned","unscanned","read_bytes","written","withheld","candidates",
              "list_only","raw_files","raw_written","streams_checked","stream_records",
              "digest_checks","digest_matches","nested_report_only","coalesced_deliveries"):
        assert a.get(k) == s.get(k), (k, a.get(k), s.get(k))
    assert a["finished"] == (s["status"] in ("completed", "partial"))
    assert a["written"] == a.get("raw_written",0) + a.get("trim_written",0) + sum(d["written"] for d in a["by_driver"].values())
    for k in ("trim_files","trim_written"):
        assert s.get(k,0)==a.get(k,0)==sum(d.get(k,0) for d in a["by_driver"].values())
    assert len(a["snapshot"]) == 64 and all(c in "0123456789abcdef" for c in a["snapshot"])
    items = []
    while True:
        b = output(exe, "query", *ref, "--jsonl", "--snapshot", a["snapshot"],
                   "--offset", len(items), "--limit", page)
        h, part = lines(b)
        assert h["stats"] == a and h["matched"] == len(candidates)
        assert h["query"] == {"offset":len(items), "limit":page}
        items += part
        if "next" not in h:
            break
        assert h["next"] == len(items) and len(part) == page
    assert len(items) == len(candidates)
    for row, x in zip(items, candidates):
        assert row["candidate_id"] == x["id"]
        assert all(x[k] == row[k] for k in ("driver","grade","disposition","readable"))
        assert row["length"] == x["region"]["length"]
        assert row.get("view_offset") == (None if "file" in x else x["region"]["offset"])
        related = [r for r in receipts if r["candidate_id"] == x["id"]]
        assert len(related) == row["receipts"]
        copies=[t for t in full.get("trimmed",[]) if t["candidate_id"]==x["id"]]
        assert len(copies)==row.get("trim_files",0)
        assert sum(t["logical"]["length"] for t in copies)==row.get("trim_written",0)
        assert row["written"] == sum(r["logical"]["length"] for r in related)
        assert not set(row).intersection(("path","file","sha256","evidence","content","codec","links"))
    assert sum(x["whole"] for x in items) == a["whole"]
    return a, items


def check(exe):
    with job(exe, record(), *LUCENE, "--allow-partial", "--gap", "2048:1024") as ref:
        a, rows = audit(exe, ref)
        assert a["candidates"] == a["delivered_candidates"] == 1
        assert a["receipts"] == 2 and not a["whole"] and a["gap_bytes"] == 1024
        assert rows[0]["original"] == "not_checked"
    with job(exe, BODY + b"x"*4096, *GZIP, "--carve-raw-fragments", "--blocksize", 512,
             "--gap", "800:5", "--allow-partial") as ref:
        a, rows = audit(exe, ref)
        assert a["receipts"] == a["whole"] == 1 and a["raw_files"] == 4, (a, rows)
        assert a["written"] - len(BODY) == a["raw_written"] and not rows[0]["view_offset"]
    with job(exe, bytes(512), "--carve-raw-fragments") as ref:
        a, rows = audit(exe, ref)
        assert not rows and a["raw_files"] == 3 and not a["receipts"]
    second = gzip.compress(b"another fixture", mtime=0)
    with job(exe, BODY+second, *GZIP, "--match-sha256", digest(BODY)) as ref:
        a, rows = audit(exe, ref)
        assert [x["original"] for x in rows] == ["matched", "different"]
        assert a["digest_checks"] == 2 and a["digest_matches"] == a["withheld"] == a["whole"] == 1
        assert digest(BODY).encode() not in output(exe, "query", *ref, "--jsonl")
        for flags in ("--summary --stats","--jsonl --tree","--jsonl --directory-tree","--stats --jsonl",
                      "--stats --offset 0","--stats --driver gzip","--grade verified","--jsonl --unplaced",
                      "--jsonl --object a","--jsonl --directory docs","--jsonl --compare id","--jsonl --driver ../a",
                      "--jsonl --limit 257","--jsonl --limit -1","--jsonl --offset -1","--jsonl --grade=",
                      "--jsonl --snapshot a","--jsonl --snapshot "+"0"*64):
            output(exe, "query", *ref, *flags.split(), fail=True)
    with job(exe, (record() + BODY)*34, *GZIP, *LUCENE) as ref:
        a, rows = audit(exe, ref)
        assert a["candidates"] == 68 and a["whole"] == 68
        assert len(lines(output(exe, "query", *ref, "--jsonl"))[1]) == 64
        for name in ("gzip","lucene","absent"):
            h, items = lines(output(exe, "query", *ref, "--jsonl","--driver",name,
                                    "--grade","verified","--offset",2,"--limit",8))
            selected = [x for x in rows if x["driver"]==name and x["grade"]=="verified"]
            assert h["matched"] == len(selected) and items == selected[2:10] and h["stats"]==a
        assert not lines(output(exe, "query", *ref, "--jsonl","--offset",2**63-1))[1]
    with job(exe, BODY*3, *GZIP, "--max-write", len(BODY), fail=True) as ref:
        a, rows = audit(exe, ref)
        assert a["status"] == "budget_exhausted" and a["candidates"] == 3
        assert [x["receipts"] for x in rows] == [1,0,0] and a["whole"] == 1
    print("FC09a pages, filters, gaps, raw, digest, finite budgets, moved inputs and outputs", flush=True)

def filesystem(exe):
    import squashfs
    image = squashfs.make({"docs/body":BODY,"docs/no-path-in-stats":b"", "docs/footer":BODY})
    for opts in (("--list-only",), ("--check-stream","gzip")):
        with job(exe, image, "--driver","squashfs","--include-live", *opts) as ref:
            a, rows = audit(exe, ref)
            b = output(exe, "query", *ref, "--jsonl")
            assert b"docs/" not in b and b"no-path-in-stats" not in b
            assert a["candidates"] == 3 and all("view_offset" not in x for x in rows)
            if opts[0]=="--list-only":
                assert not a["receipts"] and a["by_grade"]=={"listed":3}
            else:
                assert a["whole"] == 3 and a["stream_records"] == 2 == a["streams_checked"]
                assert sum(x.get("stream_records",0) for x in rows)==2
                assert next(x for x in rows if x["length"]==0)["receipts"]==1
    print("FC09a links, listing only, zero length, stream checks and no paths",flush=True)


def interruptions(exe, worker, measure=None):
    from restart import Job
    data = bytes((4<<20)-2) + BODY*70
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        image=root/"disk"
        image.write_bytes(data)
        image.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(image))],target="m")
        for phase in ("batch","validation-batch","published","receipt"):
            j=Job(exe,worker,root/phase,spec,GZIP)
            p=j.plan()
            ref=("--work",j.work,"--job",p["id"])
            j.stop(p,phase,second=phase=="validation-batch")
            a, rows = audit(exe,ref,page=64)
            assert not a["finished"] and a["receipts"] == int(phase=="receipt")
            assert a.get("publication_in_progress",False)==(phase=="published")
            if phase=="batch":
                assert a["unscanned"]>0 and not rows
            elif phase=="validation-batch":
                assert len(rows)==64
            else:
                assert len(rows)==70
            if phase=="published" and measure:
                measure("published",ref,"verified")
            j.call("resume",p)
            output(exe,"query",*ref,"--jsonl","--snapshot",a["snapshot"],"--offset",5,fail=True)
            final, rows=audit(exe,ref,page=64)
            assert final["finished"] and final["whole"]==len(rows)==70
            assert final["snapshot"]!=a["snapshot"]
        folder=j.output(p)
        rec=j.report(p)["receipts"][0]
        dest=folder/rec["file"]
        assert dest.is_file() and dest.read_bytes()==BODY
        dest.chmod(0o600)
        dest.write_bytes(b"synthetic changed output")
        j.call("resume",p,fail=True)
        blocked,_=audit(exe,ref,page=256)
        assert blocked["status"]=="blocked" and blocked["whole"]==70
        assert not blocked["finished"] and blocked["snapshot"]!=final["snapshot"]
        assert dest.read_bytes()==b"synthetic changed output"
    print("FC09a scan, validation, published and first receipt exits, 4 stale pins rejected, later recheck",
          blocked["status"],flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("use the unprivileged remote lab with assertions")
    binary=Path(sys.argv[1]).resolve()
    check(binary)
    if os.getenv("DRE_RESTART_TEST"):
        filesystem(binary)
        interruptions(binary,os.environ["DRE_RESTART_TEST"])

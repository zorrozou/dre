"""FS05. End-to-end recovery contract for every registered filesystem, on disposable lab volumes."""
from collections import Counter
import copy
import os
from pathlib import Path
import subprocess
import sys
import tempfile

import fsranges
from acceptance import cli, digest
from capabilities import check_recovery_table, profiles
from driverfixtures import fixtures
from fat import OLD, DOC, SEG
from fsquality_cases import CASES
from restart import Job, snapshot
from queryreports import audit as audit_query

# Independent of surviving names. Distinguish absent streams and incomplete
# content. A recoverable prefix does not qualify as a whole reference.
REMOVED = {
    "ext4": [b"DRE-kernel-data\n"*8192 + b"EndOfRecord", b"", b"abc"],
    "jffs2": [b"first deletion contents"],
    "fat": [OLD, DOC],
    "exfat": [OLD, DOC, SEG],
}
REMOVED["xfs"] = REMOVED["ntfs"] = REMOVED["ext4"]


def sources(folder):
    entries = []
    for path in sorted(folder.iterdir()):
        assert path.is_file() and not path.is_symlink()
        member, role = path.name.split(".")
        row = dict(id=member, path=str(path))
        if role != "data":
            row["role"] = role
        entries.append(row)
    ports = [dict(id=r["id"], role=r["role"], view=r["id"]) for r in entries if r["id"] != "data"]
    return dict(target="data", views=[], members=entries, attachments=ports)


def confirmed(x):
    obj = x["file"]
    stream = obj["key"].get("stream", "")
    return [(link["path"], stream) for link in obj.get("links", [])
            if link.get("proven") and link["visibility"] == "visible"]


def selection(key):
    if isinstance(key, str):
        return ["--candidate", key]
    return ["--directory", key[0].rsplit("/", 1)[0]] if "/" in key[0] else []


def refers(x, key):
    return x["id"] == key if isinstance(key, str) else key in confirmed(x)


def target(report, key):
    x, = [c for c in report["candidates"] or [] if refers(c, key)]
    return x


def proof(job, plan, key, state, *, delivered, level):
    report = job.report(plan)
    x = target(report, key)
    assert x["grade"] == level
    if isinstance(key, str):
        assert x["file"]["status"] == "deleted" and x["provenance"] == "unknown"
    else:
        assert x["file"]["status"] == "live" and x["provenance"] == "linked"
    assert x["file"]["key"]["object"] and x["file"]["key"]["volume"]
    assert x["view_id"] and x["evidence"]
    ref = ["--work", job.work, "--job", plan["id"]]
    assert cli(job.exe, "explain", *ref, "--candidate", x["id"]) == x
    opts = ["--unplaced"] if isinstance(key, str) else selection(key)
    page = cli(job.exe, "query", *ref, "--tree", *opts, "--limit", 256)
    a, events = audit_query(job.exe, ref, page=256)
    row, = [c for c in events if c["candidate_id"] == x["id"]]
    assert row["original"] == state and row["receipts"] == int(delivered)
    assert (row["grade"], row["whole"]) == (level, delivered)
    t, = [c for c in page["targets"] if c["candidate_id"] == x["id"]]
    assert t["original_sha256_result"] == state and t["key"] == x["file"]["key"], t
    assert t["receipts"] == int(delivered)
    k=x["file"]["key"]
    by=cli(job.exe,"versions",*ref,"--volume",k["volume"],"--object",k["object"],
           "--stream="+k.get("stream",""),"--status",x["file"]["status"],"--limit",64)
    assert not by.get("next")
    counterpart,=[v for v in by["items"] if v["candidate_id"]==x["id"]]
    assert counterpart["original_sha256_result"]==state and counterpart["key"]==k
    assert counterpart["delivery"]["whole"]==delivered
    assert not any(r.get("ntfs_shared_mapping") for r in (row,t,counterpart))
    assert not by.get("ntfs_overlap_incomplete") and not by.get("ntfs_overlap_candidates")
    print("NT03b FS05",x["driver"],state,flush=True)
    assert by["by_original"]==dict(Counter(v["original_sha256_result"] for v in by["items"]))
    assert by["sources"][0]["by_original"]==by["by_original"]
    print("NT03a FS05",x["driver"],state,level,int(delivered),flush=True)
    if delivered:
        assert t["single"]["verified"] and t["single"]["logical"] == x["region"]
        d=t["single"]["sha256"]
        receipt=cli(job.exe,"query",*ref,"--receipt-sha256",d,"--snapshot",a["snapshot"],"--limit",256)
        found,=[v for v in receipt["rows"] if v["candidate_id"]==x["id"]]
        assert found["file"]==t["single"]["file"] and found["logical"]==x["region"] and found["whole"]
        assert found["original"]==state and not receipt["checked_now"] and not found.get("ntfs_shared_mapping")
        print("RU03g FS05",x["driver"],state,flush=True)
    return x


def full(job, plan, report, driver, originals):
    """Account for every delivered object and every expected visible name/stream."""
    objects = {x["id"]: x for x in report["candidates"]}
    assert len(objects) == len(report["candidates"]) == report["summary"]["candidates"]
    refs = {(k if isinstance(k, tuple) else (k, "")): (v if isinstance(v, str) else digest(v))
            for k, v in originals.items()}
    assert len(refs) == len(originals)
    seen, gone, ids = {}, [], set()
    bodies = job.files(plan, report)
    for rec, data in zip(report["receipts"], bodies, strict=True):
        x = objects[rec["candidate_id"]]
        assert x["id"] not in ids and x["driver"] == driver
        ids.add(x["id"])
        assert rec["verified"] and rec["sha256"] == digest(data)
        assert x["grade"] == x["disposition"] == "mapped" and x["region"] == rec["logical"]
        assert x["readable"] == len(data) and not x.get("checked_sha256")
        assert x["file"]["key"]["volume"] and x["file"]["key"]["object"]
        assert x["evidence"] and x["file"].get("evidence")
        end = 0
        for e in x["content"] or []:
            assert e["offset"] == end and e["length"] > 0
            assert e["state"] in ("data", "known_zero", "decoded", "rebuilt")
            if e["state"] == "data":
                assert e.get("source_id") and e.get("physical", 0) >= 0
            if e["state"] == "decoded":
                assert e["decoding"]["inputs"]
            end += e["length"]
        assert end == len(data)
        if x["file"]["status"] == "deleted":
            gone.append(data)
            continue
        assert x["file"]["status"] == "live"
        names = set(confirmed(x))
        expected = names & refs.keys()
        assert expected and (driver == "fat" or names == expected), (driver, names)
        for name in expected:
            assert name not in seen and refs[name] == digest(data), name
            seen[name] = x["id"]
    assert seen.keys() == refs.keys() and Counter(gone) == Counter(REMOVED.get(driver, ()))
    for x in objects.values():
        if x["id"] not in ids:
            assert x["disposition"] == "withheld" and x["grade"] in ("partial", "unverified")
            assert x["readable"] < x["region"]["length"] or x["file"].get("unresolved")
    return len(refs), len(ids), bodies


def masked(spec, holes):
    result = copy.deepcopy(spec)
    for m in result["members"]:
        if m["id"] not in holes:
            continue
        size = Path(m["path"]).stat().st_size
        assert all(0 <= a < a+n <= size for a, n in holes[m["id"]])
        m["gaps"] = [dict(offset=a, length=n) for a, n in holes[m["id"]]]
    assert {m["id"] for m in result["members"] if m.get("gaps")} == holes.keys()
    return result


def loss(job, key, original, metadata):
    # Even with fragment delivery enabled, requiring the original must not
    # select an incomplete object. No unrelated whole file may slip through.
    scope = selection(key)
    if metadata and job.args[1] == "overlay":
        # No job can bind these layers without a readable manifest.
        for flags in (("--allow-partial", "--match-sha256", original),
                      ("--allow-partial",), ("--list-only", "--save-index")):
            plan = job.plan(*flags) if "--list-only" in flags else job.plan(*scope, *flags)
            proc = subprocess.run([job.exe, "run", "--plan", job.root/(plan["id"]+".json"),
                                   "--approve", plan["id"]], capture_output=True, timeout=45)
            assert proc.returncode == 1 and b"incomplete overlay layer manifest" in proc.stderr, proc.stderr[-300:]
            assert not snapshot(job.out)
        return "manifest_gap"
    plan = job.plan(*scope, "--allow-partial", "--match-sha256", original)
    job.call("run", plan)
    report = job.report(plan)
    assert not job.files(plan, report) and not report["summary"].get("digest_matches")
    assert report["summary"].get("unmatched_sha256") == [original], report["summary"]
    assert all(x["disposition"] == "withheld" for x in report["candidates"] or ())
    if metadata:
        state = report["filesystems"][0]
        assert state["status"] in ("not_matched", "partial", "unsupported")
        assert not any(key in confirmed(x) for x in report["candidates"] or ())
        if state["status"] == "not_matched":
            assert any(i["check"] == "filesystem probe coverage" and i["result"] == "incomplete"
                       for i in state.get("issues", ())), state
        # A missing header must not become a valid file just because no
        # reference was supplied. Use a fresh, unfiltered-by-digest plan.
        retry = job.plan(*scope, "--allow-partial")
        job.call("run", retry)
        ordinary = job.report(retry)
        assert not job.files(retry, ordinary) and not any(
            key in confirmed(x) for x in ordinary["candidates"] or ())
        # A listing and its index must not conceal a negative probe's
        # coverage warning or identify a target lost with its metadata.
        listing = job.plan("--list-only", "--save-index")
        job.call("run", listing)
        listed = job.report(listing)
        assert not job.output(listing).exists() and not listed.get("receipts")
        assert not any(key in confirmed(x) for x in listed["candidates"] or ())
        if state["status"] == "not_matched":
            for view in (ordinary, listed):
                assert view["summary"]["status"] == "partial"
                assert view["filesystems"][0]["issues"] == state["issues"]
        return state["status"]
    hits = [x for x in report["candidates"] or () if refers(x, key)]
    if hits:
        x, = hits
        assert not metadata and x["grade"] in ("partial", "unverified")
        assert x["readable"] < x["region"]["length"] and not x.get("checked_sha256")
        proof(job, plan, key, "unavailable", delivered=False, level=x["grade"])
        return x["grade"]
    raise AssertionError(("lost body must retain the object", key))


def fragments(job, key, data, expected_gaps):
    # No reference filter here. A missing byte must not be silently filled.
    # Select by directory rather than a baseline ID: the view can change.
    scope = selection(key)
    outputs = []
    for flags in [(), ("--allow-partial",)]:
        plan = job.plan(*scope, *flags)
        job.call("run", plan)
        report = job.report(plan)
        x = target(report, key)
        assert report["summary"]["status"] == "partial" and x["grade"] == "partial"
        a, events = audit_query(job.exe, ("--work",job.work,"--job",plan["id"]), page=256)
        row, = [c for c in events if c["candidate_id"] == x["id"]]
        assert row["grade"]=="partial" and not row["whole"] and row["readable"]==x["readable"]
        assert x["region"]["length"] == len(data) and 0 <= x["readable"] < len(data)
        pieces, gaps = [], []
        end = 0
        for e in x["content"]:
            a, n = e["offset"], e["length"]
            assert a == end and n > 0
            end += n
            if e["state"] in ("data", "decoded", "known_zero", "rebuilt"):
                pieces.append((a, n, data[a:end]))
            else:
                assert e["state"] in ("missing", "unreadable"), e
                gaps.append((a, n))
        assert gaps == expected_gaps, (gaps, expected_gaps)
        assert end == len(data) and sum(n for _, n, _ in pieces) == x["readable"]
        delivered = [(r["logical"]["offset"], r["logical"]["length"], b)
                     for r, b in zip(report.get("receipts") or [], job.files(plan, report), strict=True)
                     if r["candidate_id"] == x["id"]]
        assert delivered == (pieces if flags else [])
        assert x["disposition"] == ("fragments" if flags and pieces else "withheld")
        outputs.append(x["content"])
    assert outputs[0] == outputs[1]
    joined=job.plan(*scope,"--allow-partial","--join-fragments","--jobs",3)
    job.call("run",joined)
    merged=job.report(joined)
    focus=target(merged,key)
    assert focus==x
    after=[(t["logical"]["offset"],t["logical"]["length"],v)
           for t,v in zip(merged.get("receipts") or [],job.files(joined,merged),strict=True)
           if t["candidate_id"]==x["id"]]
    # Expected ranges come from the independently specified missing bytes.
    intervals=[]
    cursor=0
    for start,n in [*expected_gaps,(len(data),0)]:
        assert cursor<=start
        if cursor<start:intervals.append((cursor,start-cursor,data[cursor:start]))
        cursor=start+n
    assert after==intervals
    assert merged["summary"]["written"]==report["summary"]["written"]
    before=snapshot(job.output(joined))
    job.call("resume",joined)
    assert before==snapshot(job.output(joined))
    print("CP02f FS05",x["driver"],len(pieces),len(after),x["readable"],flush=True)
    return len(pieces), x["readable"]


def body_sample(spec,driver,report,originals):
    """One deterministic logical loss, including all physical copies of it."""
    key=CASES[driver][:2]
    origin=originals[key if key in originals else key[0]]
    original=origin if isinstance(origin,str) else digest(origin)
    pos=target(report,key)
    if driver=="ntfs":
        # The separately mapped deleted object has only old name hints.
        # Select by its verified candidate identity, never by its old name.
        origin = REMOVED[driver][0]
        original = digest(origin)
        rec, = [h for h in report["receipts"] if h["sha256"] == original]
        key = rec["candidate_id"]
        pos = target(report, key)
        assert pos["file"]["status"] == "deleted" and not any(
            t.get("proven") for t in pos["file"].get("links", ()))
    if driver == "erofs":
        # The inline sample shares the superblock checksum unit. For the
        # separate body-loss test, use a physical data block outside it.
        key = ("file", "")
        origin = originals[key[0]]
        original = digest(origin)
        pos = target(report, key)
    if driver == "overlay":
        origin = b"entirely new"
        assert original == digest(origin)
    first = pos["file"]["runs"][0]
    unit = first.get("unit")
    piece = unit["inputs"][0] if unit else first
    # The physical location can vary per mkfs invocation. Writer-side
    # expectations for the lost logical intervals do not.
    expected_gaps = {
        "btrfs": [(65536, 4096)],
        "cramfs": [(0, 4096)],
        "squashfs": [(0, 4096)],
        "jffs2": [(0, 500), (508, 6479)],
    }.get(driver, [(1, 1)])
    assert piece["length"] > 1
    start = piece.get("physical", 0)+1
    holes = {piece["member"]: [(start, 1)]}
    if driver == "btrfs":
        # Find both copies in the two original RAID1 member images, without
        # deriving the second copy's address from DRE's replica decision.
        for row in spec["members"]:
            block = Path(row["path"]).read_bytes()
            marker = origin[65536:65536+128]
            assert block.count(marker) == 1
            holes[row["id"]] = [(block.index(marker)+31, 1)]
    assert isinstance(origin,bytes) and original==digest(origin)
    return key,origin,holes,expected_gaps


def exercise(exe, worker, root, driver, originals):
    path, stream, required = CASES[driver]
    key = path, stream
    origin = originals[key if key in originals else path]
    original = origin if isinstance(origin, str) else digest(origin)
    directory = path.rsplit("/", 1)[0]
    spec = sources(root/driver)
    before = fsranges.fingerprint(spec)
    opts = ("--driver", driver, "--include-live")
    lab = root/("job-"+driver)
    job = Job(exe, worker, lab/"positive", spec, opts)
    checks = [arg for name, values in before.items() for arg in ("--member-sha256", name+"="+values[0])]
    main = job.plan(*checks)
    # The stored index represents the full inventory. An authorized
    # directory selection is applied in a separate consumer plan.
    cli(exe, "plan", "--storage", job.spec, "--work", job.work, *opts,
        "--directory", directory, "--list-only", "--save-index", fail=True)
    listing = job.plan("--list-only", "--save-index")
    assert main["id"] != listing["id"]
    # The same scope must be approved. Missing or incorrect approval must
    # leave both working and delivery directories empty.
    for extra in ([], ["--approve", "0"*64], ["--approve", listing["id"]]):
        cli(exe, "run", "--plan", job.root/(main["id"]+".json"), *extra, fail=True)
        assert not list(job.work.iterdir()) and not list(job.out.iterdir())
    job.call("run", main)
    report = job.report(main)
    assert {r["id"]: (r["sha256"], r["bytes"]) for r in report["verified_members"]} == {
        k: (v[0], v[3]) for k, v in before.items()}
    names, count, _ = full(job, main, report, driver, originals)
    from portable import verify_driver as verify_labels
    verify_labels(job,driver,checks,main,report)
    from blockdrivers import check_driver
    check_driver(exe,root,driver,originals,report,main)
    from trimcopies import verify_driver
    verify_driver(job, driver, checks, report)
    from copylimit import verify_driver as verify_copy
    verify_copy(job,driver,checks)
    from exportworkers import verify_driver as verify_workers
    verify_workers(job,driver,checks,report)
    from samples import verify_driver as verify_samples
    verify_samples(job,driver,checks,main,report)
    from receiptcheck import verify_driver as verify_output,check_difference
    verify_output(job,main,report,driver)
    from diagnose import verify_driver as verify_diagnosis,blocked
    verify_diagnosis(job,main,report,driver)
    from versions import verify_driver as verify_versions
    verify_versions(job,main,report,driver,originals)
    estimate = job.plan(*checks, "--report-only")
    job.call("run", estimate)
    reviewed = job.report(estimate)
    assert reviewed["candidates"] == report["candidates"] and not reviewed["receipts"]
    assert reviewed["summary"]["report_only"] and not job.output(estimate).exists()
    plan_totals = reviewed["summary"]["preview"]
    assert plan_totals["files"] == count and plan_totals["bytes"] == report["summary"]["written"]
    assert plan_totals["candidates"] == len({r["candidate_id"] for r in report["receipts"]})
    pos = proof(job, main, key, "not_checked", delivered=True, level="mapped")
    assert pos["readable"] > 1
    # A wrong source reference blocks discovery, not just publication.
    bad = job.plan("--member-sha256", "data="+digest(b"other image"))
    job.call("run", bad, fail=True)
    assert not job.output(bad).exists()

    job.call("run", listing)
    preview = job.report(listing)
    assert not job.output(listing).exists() and not preview.get("receipts")
    assert all(x["grade"] == "listed" and not x["readable"] and not x.get("content")
               for x in preview["candidates"])
    proof(job, listing, key, "not_checked", delivered=False, level="listed")
    index = preview["summary"]["index_id"]
    pick = ["--candidate", pos["id"], "--from-index", index]
    # A correct reference cannot widen the directory authorization.
    wrong = digest(b"unrelated QA reference")
    for scope, reference in ((directory, wrong), ("no-such-qa-directory", original)):
        denied = job.plan(*pick, "--directory", scope, "--match-sha256", reference)
        job.call("run", denied)
        refused = job.report(denied)
        assert not job.files(denied, refused)
        assert refused["summary"]["unmatched_sha256"] == [reference]
        if reference == wrong:
            proof(job, denied, key, "different", delivered=False, level="mapped")
        else:
            assert not refused["summary"].get("digest_checks")

    plan = job.plan(*pick, "--directory", directory, "--match-sha256", original)
    job.stop(plan, "published")
    pending = snapshot(job.output(plan))
    # The staged file and the published name are two links to one inode.
    # Only the temporary name must disappear when the receipt is committed.
    assert len(pending) == 2 and len(set(pending.values())) == 1
    existing = {k: (ino, 1, mode, h) for k, (ino, n, mode, h) in pending.items()
                if not k.startswith(".dre-") and n == 2}
    assert len(existing) == 1
    for _ in range(2):
        job.call("resume", plan)
        final = job.report(plan)
        assert existing == snapshot(job.output(plan))
        data, = job.files(plan, final)
        assert digest(data) == original and (isinstance(origin, str) or data == origin)
        found = proof(job, plan, key, "matched", delivered=True, level="mapped")
        assert found["id"] == pos["id"] and found["checked_sha256"] == original
        assert final["summary"]["reused_index"] == index

    # Only on this test's private delivery, verify that resume detects a
    # replacement instead of accepting or overwriting it.
    exported = job.output(plan)/final["receipts"][0]["file"]
    exported.write_bytes(b"?"*len(data))
    altered = snapshot(job.output(plan))
    assert existing != altered
    check_difference(job,plan,driver)
    job.call("resume", plan, fail=True)
    blocked(job,plan,driver)
    assert altered == snapshot(job.output(plan))

    # Mark bytes unavailable at the view boundary. Never alter the image.
    regions = {m["id"]: required for m in spec["members"] if m["id"] == "data" or driver == "btrfs"}
    meta = loss(Job(exe, worker, lab/"metadata", masked(spec, regions), opts), key, original, True)
    if driver == "ntfs":
        # A resident stream and its containing record are one verification
        # unit. Losing it cannot leave a trustworthy standalone range.
        run = pos["file"]["runs"][0]
        missing = masked(spec, {"data": [(run["physical"]+1, 1)]})
        loss(Job(exe, worker, lab/"resident", missing, opts), key, original, True)
    sample=body_sample(spec,driver,report,originals)
    key,origin,holes,expected_gaps=sample
    from trace_files import check as check_reads
    check_reads(exe,lab,driver,spec,report,sample)
    original=digest(origin)
    damaged = Job(exe, worker, lab/"body", masked(spec, holes), opts)
    # An earlier inventory cannot authorize a scan with a new loss map.
    mismatch = job.plan("--from-index", index, "--candidate", pos["id"])
    # Keep both roots identical, so neither a missing index nor a different
    # destination can explain rejection.
    damaged.work, damaged.out = job.work, job.out
    stale = damaged.plan("--from-index", index, "--candidate", pos["id"])
    assert stale["id"] != mismatch["id"]
    damaged.call("run", stale, fail=True)
    assert not damaged.output(stale).exists()
    body = loss(damaged, key, original, False)
    parts, size = fragments(damaged, key, origin, expected_gaps)

    def verify(current, request, response):
        paths, objects, bodies = full(current, request, response, driver, originals)
        assert (paths, objects) == (names, count)
        return bodies

    positions = fsranges.check(job, spec, before, verify)
    assert fsranges.fingerprint(spec) == before
    print("FS05", driver, "names", names, "delivered", count, "bytes", report["summary"]["written"],
          "metadata", meta, "body", body, "parts", parts, "readable", size, flush=True)
    return (names, count, report["summary"]["written"], parts, size), positions


def main(exe, worker):
    if (not __debug__ or os.geteuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1"
            or os.getenv("DRE_PRIVATE_MOUNT") != "1"):
        raise SystemExit("unprivileged private lab with assertions only")
    info = profiles(exe, "--details")["profiles"]
    active = {x["name"] for x in info if x["kind"] == "filesystem"}
    assert active and active == CASES.keys()
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        all_known = fixtures(root)
        assert active == all_known.keys() == {p.name for p in root.iterdir() if p.is_dir()}
        observed, sources_checked = {}, {}
        failed = []
        for driver in sorted(active):
            print("FS05 checking", driver, flush=True)
            try:
                observed[driver], sources_checked[driver] = exercise(exe, worker, root, driver, all_known[driver])
            except Exception as exc:
                exc.add_note("FS05 " + driver)
                failed.append(exc)
        if failed:
            raise ExceptionGroup("filesystem acceptance failed", failed)
        # Always compute the observations without consulting the published
        # results. A changed per-driver count needs review even when the
        # grand total is unchanged.
        repo = Path(__file__).resolve().parents[1]
        recorded = check_recovery_table(repo, info)
        changed = {d: (recorded[d], observed[d]) for d in sorted(active) if recorded[d] != observed[d]}
        assert not changed, ("FS05 per-driver difference (published, observed)", changed)
        checks = list(map(sum, zip(*sources_checked.values(), strict=True)))
        assert sum(checks[1:]) == sum(r[2] for r in observed.values())
        line = "QA06 all {} drivers {} {} {} {}".format(len(sources_checked), *checks)
        published = (repo/"docs"/"verification"/"FS05.md").read_text().splitlines()
        expected, = [s for s in published if s.startswith("QA06 all ")]
        assert line == expected, ("QA06 source totals (published, observed)", expected, line)
        print(line, flush=True)
        print("FS05 all", len(observed), "drivers", *map(sum, zip(*observed.values(), strict=True)), flush=True)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve())

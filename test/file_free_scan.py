"""Common independent checks for default file recovery with free-space discovery."""
from acceptance import digest
from restart import Job, snapshot
from storage import striped
from xfs_v4_free_scan import document, stats

M = 1 << 20


def options(name):
    return ("--driver", name, "--driver", "lucene", "--free-carves-only")


def scoped(name):
    return options(name) + ("--scan-confirmed-free",)


def verify_file_scan(j, p, hits, expected, *, shift=0, report=False, ordinary=False, partial=False):
    r = j.report(p)
    s = r["summary"]
    assert s["status"] == ("partial" if partial else "completed"),s
    stats(j,p,s)
    assert ordinary == ("free_scan" not in s)
    assert ordinary == ("+mapped-scan/1" not in p["algorithm"])
    if not ordinary:
        z = s["free_scan"]
        assert z["offset"] == shift and z["eligible_bytes"] == z["free_bytes"]
        assert z["skipped_bytes"] == z["occupied_bytes"] + z["unknown_bytes"]
        assert z["map_read_bytes"] > 0
    states = dict(hits)
    originals = []
    for c in r.get("candidates") or []:
        if c.get("file"):
            assert "carve_space" not in c
            continue
        at = c["region"]["offset"]-shift
        assert at in states, (at,list(states))
        body, state = states.pop(at)
        assert c["driver"] == "lucene" and c["region"]["length"] == len(body)
        assert c["carve_space"]["state"] == state, (at,c["carve_space"])
        out = [a for a in r.get("receipts") or [] if a["candidate_id"] == c["id"]]
        if state != "free":
            assert c["disposition"] == "withheld" and not out
            w = c["carve_space"]["blocker"]
            assert at+shift <= w["offset"] < w["offset"]+w["length"] <= at+shift+len(body)
        elif not report:
            receipt, = out
            assert receipt["sha256"] == digest(body)
            originals.append(body)
    assert not states, list(states)
    if report:
        assert not r.get("receipts") and not snapshot(j.out)
    else:
        assert sorted(j.files(p,r)) == sorted(originals+expected)
    return s


def restart_file_scan(exe, worker, root, path, name, hits, expected, ref, *, partial=False):
    shift = 513
    raw = path.read_bytes()
    spec = striped(root,bytes(shift)+raw+bytes(-(shift+len(raw))%(4*M)),M,4)
    args = scoped(name)+("--read",f"{shift}:{len(raw)}","--scan-workers",4)
    stages = ("created","batch","filesystem-batch","validated","intent","published","done")
    for stage in stages:
        j = Job(exe,worker,root/("restart-"+stage),spec,args)
        p = j.plan()
        before = j.stop(p,stage)
        s = before["summary"]
        stats(j,p,s)
        z = s["free_scan"]
        assert z["offset"] == shift and z["evidence_sha256"] == ref["evidence_sha256"]
        if stage == "created":
            assert s["scanned"] == z["search_read_bytes"] == 0
        if stage == "batch":
            assert 0 < s["scanned"] < len(raw)
        prior = None
        for _ in range(2):
            j.call("resume",p)
            s = verify_file_scan(j,p,hits,expected,shift=shift,partial=partial)
            assert s["free_scan"] == dict(ref,offset=shift)
            r = j.report(p)
            now = snapshot(j.out),r.get("candidates"),r.get("receipts")
            assert prior is None or prior == now
            prior = now
    return len(stages)

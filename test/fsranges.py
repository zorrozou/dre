"""QA06. Check physical evidence and authorization on equal but disjoint member ranges."""
from contextlib import ExitStack
from copy import deepcopy
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory

from acceptance import digest
from restart import Job, snapshot


class OutsideWindow(AssertionError):
    """A delivery cites physical bytes beyond its selected member slice."""


def fingerprint(spec):
    answer = {}
    for row in spec["members"]:
        p = Path(row["path"])
        st = p.stat()
        assert not st.st_mode & 0o222
        with p.open("rb") as f:
            h = hashlib.file_digest(f, "sha256").hexdigest()
        answer[row["id"]] = (h, st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns)
    return answer


def duplicate(root, source):
    # The two logical volumes have identical bytes in the same physical file.
    # Both physical grants omit the outer guards. A nonzero logical slice
    # removes two additional guards inside each grant. Slot IDs at the
    # filesystem, slice and physical layers are deliberately different.
    left = dict(members=[], views=[], target="", attachments=[])
    positions = []
    assert not source["views"] and source["target"] == "data"
    for i, row in enumerate(source["members"]):
        assert "read" not in row and "gaps" not in row
        raw, view, member = "disk"+str(i), "slice"+str(i), row["id"]
        path = root / raw
        start, front, tail = 97 + i, 40 + i, 23 + i
        size = Path(row["path"]).stat().st_size
        width = front + size + tail
        with path.open("xb") as out:
            out.write(b"H"*start)
            for _ in range(2):
                out.write(b"F"*front)
                with open(row["path"], "rb") as p:
                    shutil.copyfileobj(p, out, 1 << 20)
                out.write(b"T"*tail + b"M"*53)
        path.chmod(0o400)
        left["members"].append(dict(row, id=raw, path=str(path), read=dict(offset=start, length=width)))
        left["views"].append(dict(id=view, kind="slice", inputs=[raw], offset=front, length=size))
        if member == "data":
            left["target"] = view
        else:
            left["attachments"].append(dict(id=member, role=row["role"], view=view))
        positions.append((member, raw, start + front, size, width + 53))
    bounds = {raw: (a, n) for _, raw, a, n, _ in positions}
    cases = [(None, left, bounds)]
    alternate = {}
    for i, (name, raw, a, n, step) in enumerate(positions):
        right = deepcopy(left)
        right["members"][i]["read"]["offset"] += step
        alternate[raw] = (a+step, n)
        cases.append((name, right, bounds | {raw: alternate[raw]}))
    return cases, alternate


def reject(job, plan, approval, reason):
    p = subprocess.run([job.exe, "run", "--plan", job.root/(plan["id"]+".json"),
                        "--approve", approval], capture_output=True, timeout=45)
    assert p.returncode == 1 and reason.encode() in p.stderr, (reason, p.returncode, p.stderr[-300:])
    assert not job.output(plan).exists()


def evidence(spec, bounds, report, bodies):
    counts = [0, 0, 0]
    with ExitStack() as stack:
        sources = {r["id"]: stack.enter_context(open(r["path"], "rb")) for r in spec["members"]}

        def read(e):
            assert e["state"] == "data"
            src, at, n = e["source_id"], e["physical"], e["length"]
            start, width = bounds[src]
            if not start <= at < at+n <= start+width:
                raise OutsideWindow(src, at, n, start, width)
            sources[src].seek(at)
            b = sources[src].read(n)
            assert len(b) == n
            return b

        candidates = {x["id"]: x for x in report["candidates"]}
        for receipt, body in zip(report["receipts"], bodies, strict=True):
            for e in candidates[receipt["candidate_id"]]["content"] or ():
                a, n = e["offset"], e["length"]
                expected = body[a:a+n]
                assert len(expected) == n > 0
                if e["state"] == "data":
                    assert read(e) == expected
                    counts[0] += n
                elif e["state"] == "known_zero":
                    assert not e.get("source_id") and e["physical"] == 0
                    assert expected == bytes(n)
                    counts[1] += n
                else:
                    # These are plain slices, not parity or replay views.
                    # Re-read each encoded input. The full delivery was
                    # checked separately against the writer-side original.
                    assert e["state"] == "decoded"
                    unit = e["decoding"]
                    h, end = hashlib.sha256(), 0
                    for seg in unit["inputs"]:
                        assert seg["offset"] == end
                        h.update(read(seg))
                        end += seg["length"]
                    assert end == unit["encoded_size"] and h.hexdigest() == unit["input_sha256"]
                    assert 0 <= unit["output_offset"] <= unit["actual_size"] - n
                    if unit["actual_size"] == n:
                        assert digest(expected) == unit["output_sha256"]
                    counts[2] += n
    assert sum(counts) == report["summary"]["written"]
    return counts


def check(parent, spec, logical, validate):
    """Move one member at a time. Keep source paths, hashes and work/output roots fixed."""
    with TemporaryDirectory(dir=parent.root) as tmp:
        root = Path(tmp)
        cases, alternate = duplicate(root, spec)
        assert len(cases) == 1 + len(spec["members"])
        first = cases[0][1]
        job = Job(parent.exe, parent.worker, root/"job", first, parent.args)
        before = fingerprint(first)
        pins = {m: f[0] for m, f in logical.items()}
        wanted = {m: (f[0], f[3]) for m, f in logical.items()}

        def plan(which, *flags, hashes=pins):
            job.spec.write_text(json.dumps(cases[which][1]))
            args = [v for k, h in hashes.items() for v in ("--member-sha256", k+"="+h)]
            return job.plan(*flags, *args)

        listings = [plan(i, "--list-only", "--save-index") for i in range(len(cases))]
        assert len({p["id"] for p in listings}) == len(cases)
        for i in range(1, len(cases)):
            for a, b in ((0, i), (i, 0)):
                reject(job, listings[a], listings[b]["id"], "grant does not match plan")
            assert not list(job.work.iterdir()) and not list(job.out.iterdir())

        for row, (member, _, _) in enumerate(cases[1:]):
            h = before[first["members"][row]["id"]][0]
            assert pins[member] != h
            bad = plan(0, hashes=pins | {member: h})
            reject(job, bad, bad["id"], "logical member "+member+" has gaps or does not match expected SHA-256")

        indexes = []
        for p in listings:
            job.call("run", p)
            report = job.report(p)
            assert not report.get("receipts") and not snapshot(job.out)
            indexes.append(report["summary"]["index_id"])
        assert len(set(indexes)) == len(cases)
        for i in range(1, len(cases)):
            for a, b in ((0, i), (i, 0)):
                stale = plan(a, "--from-index", indexes[b])
                reject(job, stale, stale["id"], "incompatible filesystem index scope")
        assert not snapshot(job.out)

        amounts = []
        for i, (_, data, bounds) in enumerate(cases):
            good = plan(i, "--from-index", indexes[i])
            job.call("run", good)
            report = job.report(good)
            assert report["summary"]["reused_index"] == indexes[i]
            assert {m["id"]: (m["sha256"], m["bytes"]) for m in report["verified_members"]} == wanted
            bodies = validate(job, good, report)
            amounts.append(evidence(data, bounds, report, bodies))
            if not i:
                from capture_quality import verify_capture
                args = [v for k, h in pins.items() for v in ("--member-sha256", k+"="+h)]
                verify_capture(job, report, data, bounds, logical, args, validate)
                # Keep the real report and the verified output fixed. Even
                # identical bytes at other addresses must fail the audit
                # before any read from an out-of-scope address.
                try:
                    evidence(data, alternate, report, bodies)
                except OutsideWindow:
                    pass
                else:
                    raise AssertionError("unrelated physical range accepted")
        assert amounts == [amounts[0]]*len(cases)
        assert fingerprint(first) == before
        print("QA06", parent.args[1], "positions", len(cases), "direct/zero/decoded", *amounts[0], flush=True)
        return len(cases), *amounts[0]

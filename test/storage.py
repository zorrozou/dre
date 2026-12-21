"""Independent regular-file oracles for layered storage and replay."""
from pathlib import Path
import copy
import hashlib
import json
import os
import sys
import tempfile

from acceptance import cli, digest, record, run_job
from ext4 import tool
from partitions import make_table, MIB


def striped(root, data, unit, count):
    assert len(data) % (unit * count) == 0
    members, layers, ids = [], [], []
    for slot in range(count):
        name = "disk-" + str(slot)
        path = root / name
        # The first prefix is outside the physical grant. The second
        # prefix is inside the member but excluded by a logical slice.
        head, front = 97 + slot, 57 + slot
        contents = b"".join(data[i:i+unit] for i in range(unit*slot, len(data), unit*count))
        path.write_bytes(b"H"*head + b"F"*front + contents + b"TAIL")
        path.chmod(0o400)
        members.append(dict(id=name, path=str(path),
                            read=dict(offset=head, length=front+len(contents))))
        ids.append("payload-"+str(slot))
        layers.append(dict(id=ids[-1], kind="slice", inputs=[name],
                           offset=front, length=len(contents)))
    return dict(members=members[::-1], views=[
        dict(id="disk", kind="stripe", inputs=ids, chunk=unit), *layers], target="disk")


def source_hash(path):
    # A single member can span multiple GiB. Retain the full before/after
    # check without materializing that many bytes in a Python object.
    h = hashlib.sha256()
    with path.open("rb") as f:
        while data := f.read(1 << 20):
            h.update(data)
    return h.hexdigest()


def storage_job(exe, root, spec, options, replay=True):
    work, out = root / "work", root / "out"
    work.mkdir()
    out.mkdir()
    manifest, plan = root / "storage.json", root / "plan.json"
    origin = {Path(o["path"]): source_hash(Path(o["path"]))
              for o in spec["members"] if "path" in o}
    args = ["plan", "--storage", manifest, "--work", work, "--output", out, *options]
    manifest.write_text(json.dumps(spec))
    p = cli(exe, *args)
    assert "origin" not in p and len(p["origins"]) == len(origin)
    ports = sorted(spec.get("attachments", []), key=lambda port: port["id"])
    assert p["view"]["parents"] == [spec["target"], *(port["view"] for port in ports)]
    assert p["view"]["kind"] == "grant"
    # Reordering declarations must not change identity or change edge order.
    alternate = copy.deepcopy(spec)
    alternate["members"].reverse()
    alternate["views"].reverse()
    manifest.write_text(json.dumps(alternate))
    assert cli(exe, *args) == p
    manifest.unlink()
    plan.write_text(json.dumps(p))
    key = p["id"]
    auth = ("--plan", plan, "--approve", key)
    query = ("--job", key, "--work", work)
    cli(exe, "run", "--plan", plan, "--approve", key+"0", fail=True)
    altered = copy.deepcopy(p)
    altered["request"]["storage"]["members"][0]["role"] = "stale"
    plan.write_text(json.dumps(altered))
    cli(exe, "run", *auth, fail=True)
    assert not list(work.iterdir()) and not list(out.iterdir())
    plan.write_text(json.dumps(p))
    s = cli(exe, "run", *auth)
    r = cli(exe, "query", *query)
    assert r["summary"] == s
    if replay:
        cli(exe, "resume", *auth)
        again = cli(exe, "query", *query)
        for k in ("candidates", "receipts", "layout", "coverage", "assemblies", "lvm_assemblies", "images", "ubi", "allocation"):
            assert again.get(k) == r.get(k)
    assert all(source_hash(path) == expected for path, expected in origin.items())
    bodies = []
    for receipt in r.get("receipts") or []:
        body = (out / ("job-" + key) / receipt["file"]).read_bytes()
        assert receipt["verified"] and digest(body) == receipt["sha256"]
        bodies.append(body)
    return r, bodies


def invalid(exe):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        (root / "work").mkdir()
        (root / "out").mkdir()
        m = root / "graph.json"
        spec = striped(root, bytes(4096), 512, 2)
        raw = json.dumps(spec)
        for bad in (raw[:-1] + ',"target":"disk"}', raw[:-1] + ',"TArget":"disk"}',
                    raw.replace('"chunk":', '"chunk": 512,"chunk":'),
                    raw[:-1] + ',"unknown":1}', raw+"{}", "[]", "null"):
            m.write_text(bad)
            cli(exe, "plan", "--storage", m, "--work", root / "work", "--output", root / "out", fail=True)
        assert not list((root / "work").iterdir())


def stripe_records(exe):
    body = record()
    for unit, count, window in [(512, 3, 257), (1024, 2, 509), (4096, 4, 127)]:
        at = unit - 2
        data = (b"_"*at+body).ljust(8*unit*count, b"Z")
        for scenario in ("complete", "both", "physical"):
            with tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                graph = striped(root, data, unit, count)
                flags = ["--driver", "lucene", "--window", window, "--allow-partial"]
                gaps = []
                if scenario != "complete":
                    # Select a range by observed striping parameters, independent of Go.
                    loc = at+271
                    row, rem = divmod(loc, unit*count)
                    which, delta = divmod(rem, unit)
                    member = next(x for x in graph["members"] if x["id"] == "disk-" + str(which))
                    member["gaps"] = [dict(offset=154+2*which+row*unit+delta, length=117)]
                    gaps.append(dict(offset=loc, length=117))
                if scenario == "both":
                    flags += ["--gap", str(at+2703)+":19"]
                    gaps.append(dict(offset=at+2703, length=19))
                r, outputs = storage_job(exe, root, graph, flags)
                assert r["summary"].get("gaps", []) == gaps, r["summary"]
                assert len(r["candidates"]) == 1
                item = r["candidates"][0]
                assert item["region"] == dict(offset=at, length=len(body))
                assert r["summary"]["written"] == len(body) - sum(g["length"] for g in gaps)
                for i, info in enumerate(item["content"]):
                    if info["state"] != "data":
                        assert info["state"] == "missing"
                        continue
                    row, rem = divmod(at+info["offset"], unit*count)
                    which, delta = divmod(rem, unit)
                    assert info["source_id"] == "disk-" + str(which)
                    assert info["physical"] == 154 + 2*which + row*unit + delta
                    assert info["length"] <= unit-delta
                for receipt, got in zip(r["receipts"], outputs):
                    off = receipt["logical"]["offset"]
                    assert got == body[off:off+len(got)]
                if not gaps:
                    assert outputs == [body] and r["summary"]["status"] == "completed"
    print("Storage 9 striped jobs, two to four inputs, seams and dual gap coordinates passed", flush=True)


def gpt_ext4_disk():
    disk, _ = make_table(512, "gpt", "start=2048,size=65536,type=linux\n", 40*MIB)
    body = record()
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        path = root / "ext4.img"
        with path.open("xb") as s:
            s.truncate(32*MIB)
        tool("mkfs.ext4", "-q", "-F", "-b", "4096", path)
        original = root / "payload"
        original.write_bytes(body)
        tool("debugfs", "-w", "-f", "-", path, data=f"write {original} /lost\nrm /lost\n".encode())
        disk[MIB:33*MIB] = path.read_bytes()
    return disk, body


def layered(exe):
    disk, body = gpt_ext4_disk()
    at = disk.index(body)
    assert disk.count(body) == 1
    flags = ["--driver", "ext4", "--driver", "lucene", "--partition", 1,
             "--max-write", len(body)]
    with tempfile.TemporaryDirectory() as tmp:
        plain, _, receipts = run_job(exe, Path(tmp), disk, flags)
        assert plain["correlated_pairs"] == 1 and receipts[0]["sha256"] == digest(body)
    for options in (["--layout", "--max-read", 96*1024], flags):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            graph = striped(root, disk, 4096, 2)
            r, bodies = storage_job(exe, root, graph, options)
            s = r["summary"]
            assert r["layout"]["status"] == "consistent"
            if "--layout" in options:
                assert not bodies and s["read_bytes"] == 42496
                continue
            assert s["status"] == "completed" and s["coalesced_deliveries"] == 1, s
            assert bodies == [body] and len(r["candidates"]) == 2
            assert s["written"] == len(body) == s["avoided_duplicate_bytes"]
            for c in r["candidates"]:
                assert len(c["content"]) == 2
                assert c["correlation"]["result"] == "passed"
                for piece in c["content"]:
                    row, rem = divmod(at+piece["offset"], 8192)
                    which, delta = divmod(rem, 4096)
                    assert piece["source_id"] == f"disk-{which}"
                    assert piece["physical"] == 154+2*which+row*4096+delta
    print("Storage slice -> stripe -> GPT -> ext4 and Lucene, exact attribution and one delivery passed", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.geteuid() == 0:
        raise SystemExit("Requires the isolated non-root lab")
    exe = Path(sys.argv[1]).resolve()
    invalid(exe)
    stripe_records(exe)
    layered(exe)

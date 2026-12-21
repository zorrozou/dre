"""Compare committed batch cursors and sealed indexes across two DRE builds."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

import cramfs
import erofs
import iso9660
import jffs2
import oci
import overlay
import udf
from acceptance import digest
from restart import Job, compare, snapshot


def volumes():
    extra = {f"page{i:03}": bytes([i])*17 for i in range(65)}
    if os.getenv("DRE_FLASH") == "1":
        files = extra | {"file": b"both", "alias": b"both", "empty": b""}
        yield "erofs", erofs.make(files)[0], files
    else:
        yield "erofs", *erofs.mini()
    _, files, nodes = jffs2.mini()
    for i, (name, body) in enumerate(extra.items()):
        nodes.entry(name, 2, name, i+100, i+100)
        nodes.ino("i"+name, i+100, 1, len(body), 0, body)
        files["folder/"+name] = body
    yield "jffs2", nodes.image(), files
    raw, files = udf.bridge(extra)
    yield "iso9660", raw, files
    yield "udf", raw, files
    files = cramfs.originals(4096)
    files.update({f"more/data{i:03}": bytes([i])*31 for i in range(127)})
    yield "cramfs", cramfs.make(files, 4096, "big", "-z", "-p", "-i", "prefix"), files
    old = {f"entry{i:03}": bytes([i])*44 for i in range(133)}
    new = {"entry030": b"updated", "added": b"top"}
    top = oci.archive([*new.items(), (".wh.entry006", b"")])
    base = oci.archive(list(old.items()))
    del old["entry006"]
    yield "overlay", [top, base], old | new


def put(p, data):
    p.write_bytes(data)
    p.chmod(0o400)
    return str(p)


def storage(root, data):
    if isinstance(data, (bytes, bytearray)):
        return dict(members=[dict(id="m", path=put(root/"source", data))], target="m")
    members, ports, layers = [], [], []
    for i, blob in enumerate(data):
        disk, name = f"disk{i}", f"layer{i}"
        members.append(dict(id=disk, role="oci-tar", path=put(root/disk, blob)))
        ports.append(dict(id=name, view=disk, role="oci-tar"))
        layers.append(dict(id=f"view{i}", member=name, root=".", diff_id="sha256:"+digest(blob)))
    order = dict(format="dre-overlay/1", mode="oci", layers=layers)
    path = put(root/"order", json.dumps(order).encode())
    return dict(members=[dict(id="order", path=path), *members], target="order", attachments=ports)


def verify(driver, report, bodies, files):
    assert report["filesystems"][0]["status"] == "completed"
    if driver == "overlay":
        withheld = [c for c in report["candidates"] if c["disposition"] == "withheld"]
        assert report["summary"]["status"] == "partial" and len(withheld) == 2, report["summary"]
        assert {link["path"] for c in withheld for link in c["file"]["links"]
                if link["visibility"] == "hidden"} == {"entry030", "entry006"}
    else:
        assert report["summary"]["status"] == "completed", report["summary"]
    if driver == "erofs":
        erofs.verify(report, bodies, files)
    elif driver == "jffs2":
        assert jffs2.published(report, bodies) == files
    elif driver == "iso9660":
        assert iso9660.files(report, bodies, "joliet") == files
    elif driver == "udf":
        udf.compare(report, bodies, files)
    elif driver == "cramfs":
        cramfs.compare(report, bodies, files)
    else:
        assert driver == "overlay"
        overlay.check(report, bodies, {name: digest(v) for name, v in files.items()})


def run(root, spec, driver, files, start, end, second):
    exe, worker = start
    args = ["--driver", driver, "--include-live"]
    if driver == "iso9660":
        args.extend(["--method", "joliet"])
    job = Job(exe, worker, root, spec, args)
    plan = job.plan("--save-index")
    job.exe = end[0]
    assert plan == job.plan("--save-index")
    job.exe = exe
    stopped = job.stop(plan, "filesystem-batch", second=second)
    batch, = stopped["filesystems"]
    assert batch["batches"] == 1 + second and not stopped.get("receipts")
    if len(files) > 64:
        assert batch["cursor"] == (128 if second or driver == "overlay" else 64)
        assert batch["cursor"] < len(files) and batch["status"] != "completed", batch
    job.exe = end[0]
    job.call("resume", plan)
    report = job.report(plan)
    bodies = job.files(plan, report)
    verify(driver, report, bodies, files)
    key = report["summary"]["index_id"]
    before = job.preserve(plan)
    job.exe = exe
    job.call("resume", plan)
    after = job.preserve(plan)
    # A successful resume verifies the source again, which increments
    # read_bytes and atomically replaces state.json. Check all other fields,
    # every other work file and every output including inode and digest.
    reads = []
    for record, work, _ in (before, after):
        reads.append(record["summary"].pop("read_bytes"))
        del work["state.json"]
    assert reads[1] >= reads[0] and before == after
    # Start a separate delivery using the index sealed by the other version.
    receipt = report["receipts"][-1]
    again = job.plan("--from-index", key, "--candidate", receipt["candidate_id"],
                     "--match-sha256", receipt["sha256"])
    job.call("run", again)
    assert job.files(again, job.report(again)) == bodies[-1:]
    print("FS04d", driver, "cursor", batch["cursor"], "batches", report["filesystems"][0]["batches"],
          "verified", len(bodies), "paths", len(files), "bytes", sum(map(len, bodies)), flush=True)
    return report


def main(exe):
    if os.getenv("DRE_REMOTE_LAB") != "1" or os.getuid() == 0:
        raise SystemExit("Run on the remote lab as a normal user")
    builds = [(exe, os.environ["DRE_RESTART_TEST"])]
    if "DRE_BEFORE_LIST" in os.environ or "DRE_BEFORE_LIST_WORKER" in os.environ:
        builds.insert(0, (os.environ["DRE_BEFORE_LIST"], os.environ["DRE_BEFORE_LIST_WORKER"]))
    for driver, raw, files in volumes():
        with TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            source = root/"devices"
            source.mkdir()
            spec = storage(source, raw)
            baseline = snapshot(source)
            first = run(root/"forward", spec, driver, files, builds[0], builds[-1], False)
            if len(builds) == 2:
                reverse = run(root/"back", spec, driver, files, builds[-1], builds[0], driver == "cramfs")
                compare(first, reverse)
            assert snapshot(source) == baseline


if __name__ == "__main__":
    main(sys.argv[1])

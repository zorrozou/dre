"""GA01c. Real old/new XFS jobs in different, disposable lab workspaces."""
import argparse
from hashlib import sha256
import os
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import cli
from build_matrix import content
from lab_bundles import archive_name, checked, create, read_file
from restart import Job, snapshot
from xfs_shared_retire import spec, task, verify
from xfsthin_stack import OPTIONS, geometry, require_lab, timeline


def stage(dest, data, pin):
    if sha256(data).hexdigest() != pin:
        raise ValueError("program does not match the recorded digest")
    with dest.open("xb") as out:
        out.write(data)
    dest.chmod(0o500)
    assert content(dest) == pin
    return dest


def version(exe):
    rows = cli(exe, "capabilities", "--details")["profiles"]
    row, = [p for p in rows if p["name"] == "xfs"]
    return row["version"]


def reject_resume(job, plan, wrong):
    prior = snapshot(job.root)
    cli(wrong, "resume", "--plan", job.root/(plan["id"]+".json"), "--approve", plan["id"], fail=True)
    assert snapshot(job.root) == prior


def start_old(root, doc, prior, worker, current, phase):
    job = Job(prior, worker, root, doc, ("--driver", "xfs"))
    listed = job.plan("--list-only", "--save-index", *OPTIONS[:2])
    assert listed["filesystems"] == [{"name": "xfs", "version": "38"}]
    index = job.call("run", listed)["index_id"]
    saved = job.preserve(listed)
    plan = job.plan("--from-index", index, *OPTIONS[:3])
    job.stop(plan, phase)
    reject_resume(job, plan, current)
    reject_resume(job, listed, current)
    assert job.preserve(listed) == saved
    return job, listed, saved, plan, index


def switch_back(item, restored, layout):
    job, listed, saved, plan, index = item
    job.exe = restored
    for _ in range(2):
        result = job.call("resume", plan)
        report = job.report(plan)
        assert result == report["summary"] and result["reused_index"] == index
        output = job.files(plan, report)
        verify(report, output, layout, previous=True)
        assert job.preserve(listed) == saved
        assert len(output) == 1 and sum(map(len, output)) == 131072


def exercise(root, prior, worker, current, restored, v, samples, metadata, tag):
    image = samples["later"]
    layout = geometry(samples, metadata, "later")
    src = root/"frozen source"
    src.write_bytes(image)
    src.chmod(0o400)
    doc = spec(src)
    stages = ("created", "index-loaded", "writing", "published", "receipt", "done")
    earlier = root/"previous jobs"
    pending = [start_old(earlier/step, doc, prior, worker, current, step) for step in stages]
    old_state = snapshot(earlier)

    # The candidate gets its own plan, approval, work and delivery roots.
    newer = task(current, root/"candidate job", doc)
    fresh = newer.plan(*OPTIONS, "--save-index")
    assert fresh["filesystems"] == [{"name": "xfs", "version": v}]
    result = newer.call("run", fresh)
    report = newer.report(fresh)
    assert result == report["summary"] and result["index_id"]
    output = newer.files(fresh, report)
    verify(report, output, layout)
    assert len(output) == 4 and sum(map(len, output)) == 530405
    assert snapshot(earlier) == old_state
    reject_resume(newer, fresh, prior)
    candidate = snapshot(newer.root)

    for item in pending:
        switch_back(item, restored, layout)
        assert snapshot(newer.root) == candidate
    state = snapshot(earlier)
    again = newer.call("resume", fresh)
    # With a regular source, reopening revalidates its full fingerprint.
    # Account for that pass independently from the bytes delivered.
    assert again == dict(result, read_bytes=result["read_bytes"]+len(image))
    assert newer.report(fresh)["summary"] == again
    reopened = newer.report(fresh)
    assert reopened == dict(report, summary=again)
    assert newer.files(fresh, reopened) == output
    assert snapshot(earlier) == state and src.read_bytes() == image
    print(tag, "resumed", len(stages), 2*len(stages), 2*len(stages)+1, 131072, 530405, flush=True)


def main(args):
    require_lab()
    with TemporaryDirectory() as td:
        root = Path(td)
        old = read_file(args.previous)
        prior = stage(root/"prior", old, args.previous_pin)
        worker = stage(root/"prior worker", read_file(args.worker), args.worker_pin)
        current_bytes = read_file(args.exe)
        if args.batch:
            target = "linux/amd64"
            output = root/"archives"
            seals = create(args.batch, args.pin, output)
            packed = read_file(output/archive_name(target))
            _, exe = checked(packed, target, args.pin, seals[target])
            assert current_bytes == exe
            current_bytes = exe
        current = stage(root/"candidate", current_bytes, content(args.exe))
        assert version(prior) == "38"
        v = version(current)
        assert int(v) >= 39
        # Restore a fresh copy of the pinned reference. A changed byte
        # must fail before any program or old job is opened for rollback.
        denied = root/"changed copy"
        try:
            stage(denied, old[:-1]+bytes([old[-1] ^ 1]), args.previous_pin)
        except ValueError:
            assert not denied.exists()
        else:
            raise AssertionError("unverified fallback accepted")
        restored = stage(root/"restored", read_file(args.previous), args.previous_pin)
        assert version(restored) == "38" and not restored.samefile(prior)
        tag = "GA01d" if args.empty_checkpoints else "GA01c"
        with timeline(tag, held=True, empty=args.empty_checkpoints) as (samples, metadata):
            exercise(root, prior, worker, current, restored, v, samples, metadata, tag)
        assert content(prior) == content(restored) == args.previous_pin
        assert content(worker) == args.worker_pin and content(current) == content(args.exe)
        print(tag, "versions", 38, v, 1, "bundle" if args.batch else "direct", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("previous", type=Path)
    parser.add_argument("previous_pin")
    parser.add_argument("worker", type=Path)
    parser.add_argument("worker_pin")
    parser.add_argument("--batch", type=Path)
    parser.add_argument("--pin")
    parser.add_argument("--empty-checkpoints", action="store_true")
    arguments = parser.parse_args()
    if bool(arguments.batch) != bool(arguments.pin):
        parser.error("--batch and --pin must be used together")
    main(arguments)

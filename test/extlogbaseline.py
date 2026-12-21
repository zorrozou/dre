"""Optional same-input comparison with an independently supplied ext4 program."""
import argparse
import os
from pathlib import Path
import tempfile

from acceptance import digest
from baseline import run_one, save, store_image
from extjournal import HISTORY, ROLE, check_deleted, create, truth
from storage import storage_job


def compare(opts, root, bs):
    data, journal = create(bs)
    files = truth()
    del files["live"]
    image = store_image(root, "pair-"+str(bs), data, files)
    log = image.parent/"log"
    log.write_bytes(journal)
    log.chmod(0o400)
    # The isolated runner binds a read-only companion named "log" next to
    # image. Only fresh pairs from the controlled creator are accepted.
    legacy = run_one(image, "previous", [opts.runner, opts.tool, "--journal", "$OUT", "$INPUT"],
                     files, lambda p: not p.endswith((".csv", ".json", ".log", ".jsonl")), create=True)
    assert digest(log.read_bytes()) == digest(journal) and (log.stat().st_mode & 0o777) == 0o400
    work = image.parent/"new"
    work.mkdir()
    spec = dict(members=[dict(id="fs", path=str(image)),
                         dict(id="log", path=str(log), role=ROLE)], target="fs", views=[],
                attachments=[dict(id="wal", role=ROLE, view="log")])
    report, bodies = storage_job(opts.dre, work, spec, ["--driver", "ext4", *HISTORY])
    save(work/"result.json", report)
    found = check_deleted(report, bodies, journal)
    out = dict(block_size=bs, journal=digest(journal), targets=sorted(files),
               previous=legacy["confirmed"], status=legacy["exit"], engine=sorted(found),
               missed=sorted(set(legacy["confirmed"])-set(found)))
    print("ET05 comparison", bs, "previous", out["previous"], out["status"], "engine", out["engine"],
          "missed", out["missed"], flush=True)
    return out


def main():
    if (not __debug__ or os.geteuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1"
            or os.getenv("DRE_PRIVATE_MOUNT") != "1"):
        raise SystemExit("Run unprivileged on the isolated lab")
    parser = argparse.ArgumentParser()
    for key in ("evidence", "tool", "runner", "versions", "dre"):
        parser.add_argument("--"+key, type=Path, required=True)
    opts = parser.parse_args()
    for key, value in vars(opts).items():
        setattr(opts, key, value.resolve(strict=True))
    os.umask(0o077)
    root = Path(tempfile.mkdtemp(prefix="extlog-comparison-", dir=opts.evidence))
    print("private evidence", root, flush=True)
    save(root/"versions.json", dict(legacy=opts.versions.read_text().splitlines(),
         executable=digest(opts.tool.read_bytes()), dre=digest(opts.dre.read_bytes())))
    scores = [compare(opts, root, bs) for bs in (1024, 2048, 4096)]
    save(root/"scores.json", scores)
    if any(x["missed"] or x["status"] != 0 or x["engine"] != x["targets"] for x in scores):
        raise SystemExit("inspect incomplete comparison")


if __name__ == "__main__":
    main()

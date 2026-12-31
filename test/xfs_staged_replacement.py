"""XF07aa. A former target and its replacement committed data separately."""
import argparse
import os
from pathlib import Path
import subprocess

from xfsaliases import PAYLOADS, check_report, references, saved, scope
from xfsdevices import create, require_lab, retained_case, spec, trial


def exercise(root, exe, previous):
    create(root, "xaliasstaggered")
    ids = references(root)
    doc = spec(root, None)
    if previous:
        report, bodies = trial(previous, root, doc, "--include-live")
        check_report(report, bodies, ids, set(PAYLOADS) - {"replace"})
        print("baseline staged", len(bodies), sum(map(len, bodies)), flush=True)
    report, bodies = trial(exe, root, doc, "--include-live")
    full = check_report(report, bodies, ids, PAYLOADS)
    note, = [item for item in full["replace"]["evidence"]
             if item["check"] == "XFS linked versions"]
    assert note["result"] == "corroborated"
    assert "both names present from empty target creation" in note["reason"]
    assert "then full allocation" in note["reason"]
    assert full["replace"]["id"] != full["new"]["id"]
    print("XF07aa recovered", len(bodies), sum(map(len, bodies)), flush=True)
    env = dict(os.environ, DRE_XFS_TEST_IMAGE=str(root/"image"),
               DRE_STAGE_TARGET=str(ids["replace"]), DRE_STAGE_NEW=str(ids["new"]))
    result = subprocess.run([os.environ["DRE_STAGED_TEST"], "-test.v",
                             "-test.run=^TestLabStagedReplacement$"],
                            env=env, stdout=subprocess.PIPE, text=True)
    assert result.returncode == 0, result.stdout
    assert "stage checks 23 plus cancellation" in result.stdout, result.stdout
    print("XF07aa conflicts", 23, 1, flush=True)
    scope(exe, root, doc, ids, tag="XF07aa")
    saved(exe, root, doc, ids, tag="XF07aa")


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    args = parser.parse_args()
    with retained_case("xaliasstaggered") as tmp:
        exercise(Path(tmp), args.exe.resolve(strict=True), args.previous)

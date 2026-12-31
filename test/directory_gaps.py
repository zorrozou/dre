"""RU04n. Select an exact incomplete-name group on one checkpoint."""
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from directory import make
from directory_coverage import COUNT, EXT, EXTRA
from directory_hints import HISTORY, TREE, job, output, pages, state
from directory_snapshot import PIN
from restart import Job, snapshot
from storage import gpt_ext4_disk, striped
from xfs_v4_sparse import Sparse
from xfsdevices import require_lab

TAG = "RU04n"
TARGET = "--hint-gap-target"
REASON = "--hint-gap-reason"
OBJECT = "--hint-gap-object"


def group_args(g):
    return (TARGET, g["target"], REASON, g["reason"], OBJECT, g["object"])


def invalid(exe, ref, seal, g):
    pin = (PIN, seal)
    t, a, r, b, o, c = group_args(g)
    cmd = ("query", *ref)
    bad = [(t, a), (r, b), (o, c), (r, b, o, c), (t, a, o, c), (t, a, r, b),
           (t, "active", r, b, o, c), (t, a, r, "root", o, c), (t, a, r, b, o, ".."),
           (t, a, r, b, o, ""), (t, a, r, b, o, "a/b"), (t, a, r, b, o, "z"*129)]
    bad += [(*group_args(g), k, v) for k, v in ((t, a), (r, b), (o, c))]
    for mode in (TREE, COUNT):
        for args in bad:
            output(exe, *cmd, mode, *pin, *args, fail=True)
        for args in ((), (PIN, "0"*64), ("--with-snapshot",)):
            output(exe, *cmd, mode, *args, *group_args(g), fail=True)
    for mode in ("--tree", "--jsonl", "--stats"):
        output(exe, *cmd, mode, *pin, *group_args(g), fail=True)
    print(TAG, "negative", 2*(len(bad)+3)+3, flush=True)


def check(exe, old, data, opts, tag):
    with job(old or exe, data, *opts) as ref:
        before = state(ref)
        cmd = ("query", *ref)
        entries = json.loads(output(exe, *cmd))["directories"]["entries"]
        counts = output(exe, *cmd, COUNT, "--limit", 32)
        if old:
            assert counts == output(old, *cmd, COUNT, "--limit", 32)
        report = json.loads(counts)
        assert report["gap_groups"] == len(report["gaps"]) > 0
        seal = report["snapshot"]
        pin = (PIN, seal)
        _, all_rows, _ = pages(exe, ref, *pin, old=old)
        parents = {row["object"]: row for row in all_rows if row.get("page_refs")}
        expected = {}
        for row in all_rows:
            refs = row.get("entry_refs")
            if not refs:
                continue
            ancestor = parents[row["parent"]]
            while ancestor["name_source"] == "observed":
                ancestor = parents[ancestor["parent"]]
            if ancestor["name_source"] == "root":
                continue
            assert ancestor["name_source"] == "generated" and not row.get("detached")
            key = entries[refs[0]]["target"], ancestor["object"]
            expected.setdefault(key, []).append(row)
        n, observed = 0, 0
        for gap in report["gaps"]:
            assert gap["reason"] == "missing-name"
            cond = group_args(gap)
            stats, rows, _ = pages(exe, ref, *pin, *cond, limit=13)
            assert rows == expected.pop((gap["target"], gap["object"]))
            assert stats == cli(exe, *cmd, TREE, "--summary", *pin, *cond)
            assert stats["source_rows"] == len(all_rows)
            assert len(rows) == gap["names"] == stats["distinct_names"]
            refs = [i for x in rows for i in x["entry_refs"]]
            assert len(refs) == gap["observations"] == stats["observations"]
            assert gap["example_ref"] in refs and all(entries[i]["target"] == gap["target"] for i in refs)
            same = cli(exe, *cmd, COUNT, *pin, *cond, "--limit", 1)
            assert same["gaps"] == [gap] and same["gap_groups"] == 1 and same["observed_names"] == len(rows)
            for kind in ("directory", "file", "unknown"):
                _, subset, _ = pages(exe, ref, *pin, *cond, "--hint-kind", kind)
                assert subset == [x for x in rows if x["kind"] == kind]
            _, none, _ = pages(exe, ref, *pin, *cond, "--hint-chain", "rooted")
            assert not none
            n += len(rows)
            observed += len(refs)
        assert not expected and n == sum(g["gapped"] for g in report["groups"])
        if tag == "small":
            invalid(exe, ref, seal, report["gaps"][0])
        assert before == state(ref)
        print(TAG, tag, len(all_rows), report["gap_groups"], n, observed, flush=True)


def stale(exe):
    disk, _ = gpt_ext4_disk()
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe, None, root, striped(root, disk, 4096, 2), [*EXT, "--partition", 1])
        p = j.plan()
        j.call("run", p)
        cmd = ("query", "--work", j.work, "--job", p["id"])
        one = cli(exe, *cmd, COUNT)
        args = (TARGET, "deleted", REASON, "missing-name", OBJECT, "9")
        for mode in (TREE, COUNT):
            cli(exe, *cmd, mode, PIN, one["snapshot"], *args)
        j.call("resume", p)
        mark = snapshot(j.work)
        for mode in (TREE, COUNT):
            output(exe, *cmd, mode, PIN, one["snapshot"], *args, fail=True)
        assert not list(j.out.iterdir()) and mark == snapshot(j.work)
        print(TAG, "expired", 2, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    old = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for large in (False, True):
        data, _ = make(1024, "parent-node-history" if large else "small")
        check(exe, old, data, (*EXT, HISTORY) if large else EXT, "history" if large else "small")
    check(exe, old, Sparse("sparse").raw, EXTRA, "xfs")
    stale(exe)

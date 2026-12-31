"""RU04p. Find other names with the same gap as one pinned observation."""
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from directory import make
from directory_coverage import COUNT, EXT, EXTRA, HISTORY, NARROW, TREE
from directory_gaps import OBJECT, REASON, TARGET, group_args
from directory_hints import job, output, pages, state
from directory_snapshot import PIN
from restart import Job, snapshot
from storage import striped
from xfs_v4_sparse import Sparse
from xfsdevices import require_lab

TAG = "RU04p"
OF = "--hint-gap-of"


def reject(exe, cmd, pin, group, size):
    bad = [(OF, v) for v in ("", "-1", "01", "+2", "0x1", "1,2", 32768, size)]
    bad += [(OF, 0, OF, 0), (OF, 0, *group_args(group)), (OF, 0, TARGET, "deleted"),
            (OF, 0, REASON, "cycle"), (OF, 0, OBJECT, "1")]
    for mode in (COUNT, TREE):
        for args in bad:
            output(exe, *cmd, mode, *pin, *args, fail=True)
        for args in ((), (PIN, "0"*64), ("--with-snapshot",)):
            output(exe, *cmd, mode, *args, OF, 0, fail=True)
    for mode in ("--tree", "--stats", "--jsonl"):
        output(exe, *cmd, mode, *pin, OF, 0, fail=True)
    print(TAG, "negative", 2*(len(bad)+3)+3, flush=True)


def check(exe, old, data, options, name):
    with job(old or exe, data, *options) as ref:
        start = state(ref)
        cmd = ("query", *ref)
        report = cli(exe, *cmd, COUNT, "--limit", 32)
        pin = PIN, report["snapshot"]
        assert len(report["gaps"]) == report["gap_groups"] > 0
        count = observations = cases = 0
        for group in report["gaps"]:
            explicit = group_args(group)
            stats, rows, _ = pages(old or exe, ref, *pin, *explicit, limit=17)
            refs = [n for row in rows for n in row["entry_refs"]]
            assert len(refs) == group["observations"]
            count += len(rows)
            observations += len(refs)
            # Include the last reference even if the group's first example
            # belongs to a directory whose own page is still available.
            for index in sorted({group["example_ref"], max(refs)}):
                select = OF, index
                x, y, _ = pages(exe, ref, *pin, *select, limit=19)
                assert stats == x and rows == y
                for extra in ((), ("--hint-kind", "file")):
                    args = (*cmd, COUNT, *pin, "--limit", 1, *extra)
                    assert output(exe, *args, *select) == output(old or exe, *args, *explicit)
                assert cli(exe, *cmd, TREE, *pin, *select, "--summary") == stats
                cases += 1
        if name == "small":
            reject(exe, cmd, pin, report["gaps"][0], cli(exe, *cmd, TREE, "--summary")["observations"])
        assert start == state(ref)
        print(TAG, name, report["gap_groups"], count, observations, cases, flush=True)


def rooted(exe, old):
    data, _ = make(1024, "gaps")
    with job(old or exe, data, *EXT, HISTORY, NARROW) as ref:
        start = state(ref)
        cmd = ("query", *ref)
        c = cli(exe, *cmd, COUNT)
        assert c["observed_names"] == 292 and c["gap_groups"] == 0
        pin = PIN, c["snapshot"]
        for index in (0, 291):
            row = cli(exe, *cmd, TREE, *pin, OF, index)
            assert row["rows"] == 0 and row["source_rows"] >= 292 and "entries" not in row
            counts = cli(exe, *cmd, COUNT, *pin, OF, index, "--limit", 1)
            assert not counts["matched_rows"] and not counts["gap_groups"]
        assert start == state(ref)
        print(TAG, "rooted", 292, 2, flush=True)


def stale(exe):
    disk, _ = make(1024, "small")
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe, None, root, striped(root, disk, 4096, 2), [*EXT])
        p = j.plan()
        j.call("run", p)
        cmd = ("query", "--work", j.work, "--job", p["id"])
        one = cli(exe, *cmd, COUNT, "--limit", 1)
        seal, idx = one["snapshot"], one["gaps"][0]["example_ref"]
        saved = {mode: cli(exe, *cmd, mode, PIN, seal, OF, idx) for mode in (TREE, COUNT)}
        assert saved[TREE]["rows"] == saved[COUNT]["matched_rows"] > 0
        j.call("resume", p)
        mark = snapshot(j.work)
        fresh = cli(exe, *cmd, COUNT)["snapshot"]
        assert seal != fresh
        for mode in (TREE, COUNT):
            output(exe, *cmd, mode, PIN, seal, OF, idx, fail=True)
            assert cli(exe, *cmd, mode, PIN, fresh, OF, idx) == dict(saved[mode], snapshot=fresh)
        assert not list(j.out.iterdir()) and mark == snapshot(j.work)
        print(TAG, "expired", 2, flush=True)


def tokens(exe, old):
    import tiktoken
    import tiktoken.load
    from querytokens import offline
    tiktoken.load.read_file = offline
    assert tiktoken.__version__ == "0.12.0"
    enc = tiktoken.get_encoding("o200k_base")

    def measure(data):
        return len(enc.encode_ordinary(data.decode()))

    # Starting information is a pinned observation reference only.
    # Derive the explicit key from the prior CLI's own explanation.
    for run in range(1, 4):
        data, _ = make(1024, "gaps")
        with job(old or exe, data, *EXT, HISTORY) as ref:
            cmd = ("query", *ref)
            report = cli(exe, *cmd, COUNT, "--limit", 1)
            g, = report["gaps"]
            assert report["gap_groups"] == 73 and g["names"] == 4
            pin, index = (PIN, report["snapshot"]), g["example_ref"]
            detail = output(old or exe, *cmd, *pin, "--directory-entry", index)
            item = json.loads(detail)
            assert item["chain"] == "gapped"
            missing = next(p["object"] for p in item["ancestors"] if p["name_source"] == "generated")
            key = TARGET, item["entry"]["target"], REASON, "missing-name", OBJECT, missing
            assert key == group_args(g)
            args = (*cmd, COUNT, *pin, "--limit", 1)
            explicit = output(old or exe, *args, *key)
            current = output(exe, *args, OF, index)
            assert explicit == current and json.loads(current)["gaps"] == [g]
            print("gap tokens", run, measure(detail) + measure(explicit), measure(current), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    if sys.argv[-1] == "--tokens":
        tokens(exe, Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>3 else None)
        sys.exit(0)
    old = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for large in (False, True):
        data, _ = make(1024, "parent-node-history" if large else "small")
        check(exe, old, data, (*EXT, HISTORY) if large else EXT, "history" if large else "small")
    check(exe, old, Sparse("sparse").raw, EXTRA, "xfs")
    rooted(exe, old)
    stale(exe)

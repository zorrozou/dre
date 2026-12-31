"""RU04f. Browse confirmed names of finished deliveries with sources offline."""
from contextlib import redirect_stdout
from io import StringIO
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from inventory import mixed
from queryreports import BODY, GZIP, output
from restart import snapshot, encoded
from squashfs import make
from versions import submit
from xfsdevices import require_lab

TAG = "RU04f"


def ask(exe, work, pins, *opts, fail=False):
    args = ["folders", "--work", work]
    for pin in pins:
        args.extend(("--job", pin))
    raw = output(exe, *args, *opts, fail=fail)
    if fail:
        return
    a = json.loads(raw)
    assert str(work.parent).encode() not in raw
    directory = opts[opts.index("--directory")+1] if "--directory" in opts else ""
    assert a["directory"] == directory
    rest = json.dumps({k: v for k, v in a.items() if k != "directory"})
    assert all(s not in rest for s in ("docs/report", "private-empty-name", "candidate_id", "docs/body"))
    assert len(a["token"]) == 64 and not a["checked_now"]
    assert a["subtree"]["whole"] >= a["direct"]["whole"]
    assert a["totals"]["whole"] >= a["subtree"]["whole"]
    return a


def counts(n, size, jobs, labels, matched=0, streams=0):
    return dict(whole=n, whole_bytes=size, jobs=jobs, confirmed_labels=labels,
                original_matches=matched, named_streams=streams, ntfs_shared_mapping_whole=0)


def matrix(exe, work, ids, driver, aliases, expected):
    """Independent payload and stream oracle supplied by versionmatrix."""
    directory = aliases[0].rsplit("/", 1)[0]
    a = ask(exe, work, ids)
    group, = a["items"]
    n = sum(map(len, expected))
    size = sum(len(b) for row in expected for b in row.values())
    named = sum(bool(stream) for row in expected for stream in row)
    total = counts(n, size, len(ids), a["totals"]["confirmed_labels"], streams=named)
    assert a["subtree"] == total and not a["direct"]["whole"]
    assert group == dict(total, directory=directory, first_source=0, first_receipt=0)
    child = ask(exe, work, ids, "--directory", directory)
    assert child["direct"] == child["subtree"] == total and not child["rows"]
    if driver == "xfs":
        assert total["confirmed_labels"] > 32
        assert not ask(exe, work, ids, "--directory", "wide")["subtree"]["whole"]
    else:
        assert total["confirmed_labels"] == n*len(aliases)
    print("folder matrix", driver, n, named, total["confirmed_labels"], flush=True)


def check_mixed(exe, prior, work, pins, inventory, actual):
    # The same data appears in two directories via an ext4 hard link and in
    # both the root and docs via a SquashFS hard link. Count one per scope.
    ids = [pin.split("@")[0] for pin in pins]
    saved = snapshot(work)
    if prior:
        ask(prior, work, pins, fail=True)
    page = ask(exe, work, ids)
    assert page == ask(exe, work, pins)
    assert page["totals"] == inventory["totals"] and page["sources"] == inventory["sources"]
    assert page["directory"] == "" and page["rows"] == 2
    assert page["direct"] == counts(1, len(BODY), 1, 1)
    total = counts(10, 7*len(actual[0][0])+2*len(BODY), 6, 14, 1)
    assert page["subtree"] == total and page["totals"]["without_confirmed_label"] == 8
    docs, other = page["items"]
    expected = dict(total, confirmed_labels=12)
    assert docs == dict(expected, directory="docs", first_source=0, first_receipt=0)
    assert other["directory"] == "docs2" and other["first_source"] == 3
    assert actual[3][other["first_receipt"]] == actual[0][0]
    assert other["whole"] == other["confirmed_labels"] == 1
    scoped = ask(exe, work, pins, "--directory", "docs")
    assert scoped["subtree"] == scoped["direct"] == expected and not scoped["rows"]
    assert scoped["totals"] == page["totals"]
    assert ask(exe, work, pins[2:3], "--directory", "docs2")["subtree"] == counts(0, 0, 0, 0)
    for key in ("Docs", "doc", "docs/report", "empty-dir"):
        assert not ask(exe, work, ids, "--directory", key)["subtree"]["whole"]
    token = page["token"]
    bad = [("--directory", v) for v in ("", "/", "../docs", "docs/", "docs//a", "a:b", "a\\b", "a"*4097)]
    bad += [("--directory", "docs", "--directory", "docs"), ("--offset", 1), ("--offset", -1),
            ("--summary", "--offset", 0), ("--summary", "--limit", 1), ("--limit", 257), ("--limit", 0),
            ("--token", token, "--by-size"), ("--token", token, "--directory", "docs"),
            ("--token", inventory["token"]), ("--token", ""), ("--token", token, "--token", token),
            ("--duplicates-only",), ("--output", work), ("--name", "docs")]
    for args in bad:
        ask(exe, work, pins, *args, fail=True)
    for keys in ([], pins[:1]*2, pins[::-1], [*pins[:-1], ids[-1]+"@"+"e"*64], pins+["f"*64]):
        ask(exe, work, keys, "--token", token, "--limit", 1, fail=True)
    assert snapshot(work) == saved
    return [len(pins), total["whole"], total["confirmed_labels"], len(bad)+5]


def many(exe, root):
    # Repeated lengths force a stable secondary sort key.
    truth = {f"area/year-{i:03d}": 1+(i*11)%41 for i in range(133)}
    files = {name+"/deep/item": b"d"*size for name, size in truth.items()}
    files["area/loose"] = b"direct"
    work = root/"work"
    work.mkdir()
    raw = make(files, alias=False)
    opts = ("--driver", "squashfs", "--include-live")
    jobs = [submit(exe, root, work, i, b, flags) for i, (b, flags) in enumerate((
        (raw, opts), (BODY, GZIP), (raw, (*opts, "--list-only")), (raw, (*opts, "--report-only"))))]
    for j, p, r, d in jobs:
        j.src.rename(j.root/"offline")
        if j.target.exists():
            j.target.rename(j.root/"absent")
    ids = [p["id"] for j, p, r, d in jobs]
    saved = snapshot(work)
    for i in (2, 3):
        ask(exe, work, [ids[0], ids[i]], "--summary", fail=True)
    keys = ids[:2]
    group, = ask(exe, work, keys)["items"]
    assert group["directory"] == "area" and group["whole"] == len(files)
    assert ask(exe, work, keys, "--directory", "area/year-006")["items"][0]["directory"] == "area/year-006/deep"
    for ordering in ((), ("--by-size",)):
        args = ("--directory", "area", *ordering)
        summary = ask(exe, work, keys, *args, "--summary")
        assert "items" not in summary and summary["rows"] == len(truth)
        assert summary["direct"] == counts(1, 6, 1, 1)
        assert summary["subtree"] == counts(len(files), sum(truth.values())+6, 1, len(files))
        token = summary["token"]
        actual = []
        while True:
            page = ask(exe, work, keys, *args, "--token", token, "--offset", len(actual))
            assert page["offset"] == len(actual)
            assert page["token"] == token and page["subtree"] == summary["subtree"]
            for row in page["items"]:
                key = row["directory"]
                assert row["whole"] == row["confirmed_labels"] == 1 and truth[key] == row["whole_bytes"]
                assert row["first_source"] == 0
                receipt = jobs[0][2]["receipts"][row["first_receipt"]]
                assert receipt["sha256"] == digest(files[key+"/deep/item"])
                actual.append(key)
            if "next" not in page:
                break
            assert page["next"] == len(actual) and len(page["items"]) == 64
        assert actual == sorted(truth, key=lambda k: (-truth[k] if ordering else 0, k))
        beyond = ask(exe, work, keys, *args, "--token", token, "--offset", 2**31-1)
        assert "next" not in beyond and "items" not in beyond
    assert saved == snapshot(work)
    path = work/("job-"+keys[-1])/"state.json"
    original = path.read_bytes()
    for i in range(3):
        env = json.loads(original)
        r = env["body"]["report"]["receipts"][0]
        if i == 0:
            r["verified"] = False
        elif i == 1:
            r["logical"]["length"] -= 1
        else:
            r["candidate_id"] = "invalid"
        env["digest"] = digest(encoded(env["body"]))
        try:
            path.write_bytes(encoded(env))
            ask(exe, work, keys, "--limit", 1, fail=True)
            ask(exe, work, keys, "--summary", fail=True)
        finally:
            path.write_bytes(original)
    assert saved == snapshot(work)
    print(TAG, "nested", len(files), len(truth), 3, 2, 6)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    assert "folders" in cli(exe, "capabilities")["commands"]
    results = []
    with redirect_stdout(StringIO()):
        mixed(exe, lambda *args: results.extend(check_mixed(exe, prior, *args)))
    print(TAG, "offline", *results)
    with TemporaryDirectory() as tmp:
        many(exe, Path(tmp))

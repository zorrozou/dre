"""RU04g. Query diagnostic descendants without turning names into grants."""
import json
from pathlib import Path
import sys

from acceptance import cli
from directory import make
from directory_hints import OPTIONS, TREE, HISTORY, job, output, pages, state, subset
from xfsdevices import require_lab

TAG = "RU04g"


def check_xfs(exe, args, chain, root, parent, n, unknown):
    # No parent name is collected in the deleted-only run. The same
    # directory page is present in both inspections.
    group = cli(exe, *args, "--hint-under", parent, "--hint-chain", chain)
    assert group["status"] == "partial" and group["rows"] == n
    assert all(x["parent"] == str(parent) for x in group["entries"])
    assert group.get("unknown_names", 0) == (4 if unknown else 0)
    assert cli(exe, *args, "--hint-under", root, "--hint-chain", chain)["rows"] == n+1
    assert not cli(exe, *args, "--hint-under", parent, "--hint-chain",
                   "rooted" if chain == "gapped" else "gapped")["rows"]
    hits = cli(exe, *args, "--hint-under", root, "--hint-evidence", "slack", "--hint-chain", chain)
    assert hits["entries"] == [r for r in group["entries"] if r["state"] == "deleted"]
    assert len(hits["entries"]) == 4
    print("scope xfs", chain, n, hits["rows"], int(unknown), flush=True)


def examine(exe, old, size, large=False):
    raw, truth = make(size, "parent-node-history" if large else "small")
    options = (*OPTIONS, HISTORY) if large else OPTIONS
    with job(exe, raw, *options) as ref:
        saved = state(ref)
        report = json.loads(output(exe, "query", *ref))["directories"]
        base, rows, _ = pages(exe, ref, old=old)
        assert not base["detached"]
        # Use actual parent numbers from the filesystem before unlink.
        # Missing links are intentionally absent from the diagnostic names.
        parents = {i: p for i, p, name in truth if name in (
            b"kept", b"former", b"nested", b"gone", b"empty", b"archive") or name.startswith(b"removed-")}
        lookup = {name: i for i, _, name in truth}
        owners = {r["object"]: r for r in rows if r.get("page_refs")}
        for i, r in owners.items():
            if i in parents:
                assert r["parent"] == parents[i]
        missing = {i for i, r in owners.items() if r["name_source"] == "generated"}
        if large:
            assert not missing
        else:
            assert missing == {lookup[b"former"], lookup[b"gone"]}

        def lineage(row):
            if row["name_source"] == "root":
                return set(), "rooted"
            ids = set()
            i = row["parent"]
            while i != "2":
                assert i not in ids
                ids.add(i)
                i = parents.get(i, "2")
            ids.add(i)
            gap = bool(ids & missing) or row["name_source"] == "generated"
            return ids, "gapped" if gap else "rooted"

        n = 0
        def check(ancestor="", chain="", extra=(), limit=107):
            nonlocal n
            n += 1
            selection = subset(report, rows, *extra)
            expected = []
            for row in selection:
                ids, grade = lineage(row)
                if (not ancestor or ancestor in ids) and (not chain or grade == chain):
                    expected.append(row)
            opts = list(extra)
            if ancestor:
                opts.extend(("--hint-under", ancestor))
            if chain:
                opts.extend(("--hint-chain", chain))
            summary, got, _ = pages(exe, ref, *opts, limit=limit)
            assert got == expected, (ancestor, chain, len(got), len(expected))
            assert summary["source_rows"] == base["rows"]
            assert summary["observations"] == sum(len(x.get("entry_refs", [])) for x in got)
            assert summary["rows"] == len(got) and summary["status"] == base["status"]
            assert summary == json.loads(output(exe, "query", *ref, TREE, *opts, "--summary"))
            return got

        rooted = check(chain="rooted")
        gapped = check(chain="gapped", limit=2)
        assert len(rooted)+len(gapped) == len(rows) and not check(chain="detached")
        assert len(check("2")) == len(rows)-1
        assert not check("9999999")
        if large:
            archive = lookup[b"archive"]
            files = check(archive, "rooted", ("--hint-name", "member.dat"), 1)
            assert len(files) == 3
            assert not check(archive, extra=("--hint-parent", archive, "--hint-name", "member.dat"))
            logs = check(archive, "rooted", ("--hint-evidence", "journal", "--hint-state", "released"))
            assert {v["object"] for v in logs} == {v["parent"] for v in files}
        else:
            former, nested = lookup[b"former"], lookup[b"nested"]
            kids = check(former, "gapped", limit=1)
            assert not check(former, "rooted")
            assert any(v.get("parent") != former for v in kids)
            selected = check(former, extra=("--hint-parent", nested, "--hint-name-hex", b"\xff-old".hex()))
            assert len(selected) == 1 and selected[0]["object"] == lookup[b"\xff-old"]
            assert selected == check(nested, "gapped", ("--hint-name-hex", b"\xff-old".hex()))
            if size == 1024:
                wrong = [("--hint-under", s) for s in ("", "..", "a/b", "a"*129)]
                wrong += [("--hint-chain", ""), ("--hint-chain", "verified"),
                          ("--hint-under", former, "--hint-under", nested),
                          ("--hint-chain", "gapped", "--hint-chain", "rooted")]
                for flags in wrong:
                    output(exe, "query", *ref, TREE, *flags, fail=True)
                for flags in ((), ("--tree",), ("--jsonl",)):
                    output(exe, "query", *ref, *flags, "--hint-under", former, fail=True)
                if old:
                    output(old, "query", *ref, TREE, "--hint-under", former, fail=True)
                    print("scope previous plain identical")
                print(TAG, "invalid", len(wrong)+3)
        assert saved == state(ref)
        print(TAG, "ext4", size, len(rows), len(rooted), len(gapped), n, flush=True)


if __name__ == "__main__":
    require_lab()
    binary = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    for block in (1024, 2048, 4096):
        examine(binary, prior, block)
    examine(binary, prior, 1024, True)

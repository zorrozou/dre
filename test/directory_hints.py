"""RU03l. Offline diagnostic lookup against the complete resolved tree."""
from hashlib import sha256
import json
from pathlib import Path
import sys

from directory import identity, make
from directoryhistory import HISTORY
from index_branches import LIMIT
from queryreports import job, output
from xfsdevices import require_lab


TREE = "--directory-tree"
OPTIONS = ("--driver", "ext4", "--include-live", "--inspect-directories", *LIMIT)


def state(ref):
    base = ref[1]
    files = {}
    for path in sorted(base.rglob("*")):
        if path.is_file():
            st = path.stat()
            files[str(path.relative_to(base))] = (st.st_ino, st.st_mtime_ns, sha256(path.read_bytes()).digest())
    assert files and not (base.parent/"disk").exists() and not (base.parent/"out").exists()
    assert not list((base.parent/"off-out").iterdir())
    return files


def pages(exe, ref, *args, limit=256, old=None):
    rows, replies = [], []
    while True:
        cmd = ["query", *ref, TREE, *args, "--limit", limit, "--offset", len(rows)]
        blob = output(exe, *cmd)
        if old:
            assert blob == output(old, *cmd)
        replies.append(blob)
        doc = json.loads(blob)
        if not rows:
            stats = {k: v for k, v in doc.items() if k not in ("entries", "next")}
        else:
            assert all(doc[k] == v for k, v in stats.items())
        part = doc.get("entries", [])
        assert len(part) <= limit
        rows.extend(part)
        if "next" not in doc:
            break
        assert part and doc["next"] == len(rows) < doc["rows"]
    assert len(rows) == stats["rows"] == stats["directories"]+stats["file_names"]
    return stats, rows, replies


def subset(report, rows, *args):
    result = []
    fields = dict(zip(args[::2], args[1::2], strict=True))
    name = fields.pop("--hint-name", "").encode() or bytes.fromhex(fields.pop("--hint-name-hex", ""))
    evidence = fields.pop("--hint-evidence", "")
    for row in rows:
        if any(row.get(k.removeprefix("--hint-").replace("-", "_")) != v for k, v in fields.items()):
            continue
        refs = row.get("entry_refs", [])
        matched = [report["entries"][i] for i in refs]
        if name:
            matched = [x for x in matched if bytes.fromhex(x["name_hex"]) == name]
        if evidence:
            matched = [x for x in matched if x["evidence"] == evidence]
        if (name or evidence) and not matched:
            continue
        result.append(row)
    return result


def verify(exe, ref, report, rows, args, n=None, limit=256):
    expected = subset(report, rows, *args)
    if n is not None:
        assert len(expected) == n, (args, len(expected), n)
    stats, got, replies = pages(exe, ref, *args, limit=limit)
    assert got == expected, (args, len(got), len(expected))
    assert stats["source_rows"] == len(rows) and stats["rows"] == len(expected)
    assert stats["observations"] == sum(len(x.get("entry_refs", [])) for x in expected)
    assert stats["distinct_names"] == sum(bool(x.get("entry_refs")) for x in expected)
    assert stats["generated"] == sum(x["name_source"] in ("generated", "conflict") for x in expected)
    assert stats["detached"] == sum(bool(x.get("detached")) for x in expected)
    assert stats["directories"] == sum(x["kind"] == "directory" for x in expected)
    summary = output(exe, "query", *ref, TREE, *args, "--summary")
    assert stats == json.loads(summary)
    assert stats == json.loads(output(exe, "query", *ref, TREE, *args, "--offset", len(got)))
    return got, replies


def small(exe, old, size):
    image, truth = make(size, "small")
    with job(exe, image, *OPTIONS) as ref:
        stamp = state(ref)
        d = json.loads(output(exe, "query", *ref))["directories"]
        info, rows, _ = pages(exe, ref, old=old)
        assert info["generated"] == 2 and "source_rows" not in info
        item, = [(obj, parent) for obj, parent, name in truth if name == b"\xff-old"]
        obj, parent = item
        hexname = b"\xff-old".hex().upper()
        hit, _ = verify(exe, ref, d, rows, ["--hint-name-hex", hexname], 1)
        label = hit[0]["display_path"].split("/")[-1]
        assert "~dre-" in label
        verify(exe, ref, d, rows, ["--hint-name", label], 0)
        verify(exe, ref, d, rows, ["--hint-name", "旧文件.txt"], 1)
        verify(exe, ref, d, rows, ["--hint-name", "旧文件.TXT"], 0)
        verify(exe, ref, d, rows, ["--hint-parent", parent, "--hint-object", obj,
                                   "--hint-kind", "file", "--hint-state", "deleted"], 1)
        verify(exe, ref, d, rows, ["--hint-object", obj, "--hint-parent", "2"], 0)
        verify(exe, ref, d, rows, ["--hint-name-source", "generated"], 2, 1)
        verify(exe, ref, d, rows, ["--hint-evidence", "journal"], 0)
        verify(exe, ref, d, rows, ["--hint-evidence", "slack"])
        verify(exe, ref, d, rows, ["--hint-evidence", "row"])
        link, = [o for o, p, n in truth if n == b"visible.dat"]
        paired, _ = verify(exe, ref, d, rows, ["--hint-object", link], 2, 1)
        assert {x["display_path"].split("/")[-1] for x in paired} == {"visible.dat", "old-link"}
        if old:
            plain = ("query", *ref, TREE, "--tree=false", "--directory=", "--object=")
            assert output(exe, *plain) == output(old, *plain)
            output(old, "query", *ref, TREE, "--hint-object", obj, fail=True)
        print("RU03l small", size, len(rows), len(paired), info["generated"], 11, flush=True)
        if size == 1024:
            invalid = [
                ("--hint-name", ""), ("--hint-name-hex", "F"), ("--hint-name-hex", "zz"),
                ("--hint-name", "a", "--hint-name-hex", "61"), ("--hint-kind", "any"),
                ("--hint-parent", "../2"), ("--hint-object", ""),
                ("--hint-state", "live"), ("--hint-evidence", "maybe"), ("--hint-name-source", "all"),
                ("--hint-name", "."), ("--hint-name", ".."), ("--hint-name", "a/b"),
                ("--hint-name-hex", "00"), ("--hint-name-hex", "2f"),
                ("--hint-name", "x"*256), ("--hint-name-hex", "ff"*256),
                ("--hint-name", "x", "--hint-name", "x"),
            ]
            for opts in invalid:
                output(exe, "query", *ref, TREE, *opts, fail=True)
            wrong = [(), ("--tree",), ("--jsonl",), ("--stats",), ("--summary",),
                     (TREE, "--tree"), (TREE, "--object", obj), (TREE, "--directory", "kept"),
                     (TREE, "--selected-only"), (TREE, "--limit", 257), (TREE, "--offset", -1),
                     (TREE, "--summary", "--limit", 1), (TREE, "--compare", "other")]
            for opts in wrong:
                output(exe, "query", *ref, "--hint-name", label, *opts, fail=True)
            print("RU03l rejected", len(invalid), len(wrong), flush=True)
        assert state(ref) == stamp


def historical(exe, old, size):
    image, truth = make(size, "parent-node-history")
    with job(exe, image, *OPTIONS, HISTORY) as ref:
        stamp = state(ref)
        r = json.loads(output(exe, "query", *ref))
        assert not r["summary"]["candidates"] and not r["receipts"]
        d = r["directories"]
        assert identity(d) == truth | {("11", "2", b"lost+found")}
        stats, rows, _ = pages(exe, ref, old=old)
        assert not stats["generated"] and "source_rows" not in stats
        got, _ = verify(exe, ref, d, rows, ["--hint-name", "member.dat"], 3, 2)
        assert len({r["parent"] for r in got}) == 3
        verify(exe, ref, d, rows, ["--hint-name", "member.dat", "--hint-parent", got[1]["parent"]], 1)
        lost, _ = verify(exe, ref, d, rows, ["--hint-evidence", "journal", "--hint-state", "released"], 3, 1)
        assert {x["object"] for x in lost} == {r["parent"] for r in got}
        verify(exe, ref, d, rows, ["--hint-evidence", "journal", "--hint-name", "removed-0"], 1)
        verify(exe, ref, d, rows, ["--hint-evidence", "journal", "--hint-name", "member.dat"], 0)
        verify(exe, ref, d, rows, ["--hint-evidence", "journal", "--hint-kind", "file"], 0)
        verify(exe, ref, d, rows, ["--hint-kind", "file"])
        assert state(ref) == stamp
        print("RU03l indexed", size, len(rows), len(got), len(lost), 7, flush=True)


if __name__ == "__main__":
    require_lab()
    binary = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3 else None
    for step in (1024, 2048, 4096):
        small(binary, prior, step)
    historical(binary, prior, 1024)

"""ET08d. Filesystem-created truth, historical names and read-only inspection."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from extmeta import inode, u32, fix_inode
from partitions import make_table, MIB
from storage import striped

ORACLE = "0fc60d83d21182fb6f6c5dda8985df20f93826c51ac3a3888541f9b506639c36"


def make(size, kind):
    path = Path(__file__).with_name("create-directory.sh")
    run = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                          "/bin/bash", "-s", "--", str(size), kind], input=path.read_bytes(),
                         capture_output=True, timeout=90, check=True)
    assert len(run.stdout) == (128 if kind == "parent-node-history" and size == 4096 else 64)*MIB
    rows = json.loads(run.stderr.split(b"DRE_TRUTH ")[1].splitlines()[0])
    truth = {(str(n), str(parent), bytes.fromhex(raw)) for n, parent, raw, _ in rows}
    count = 513 if kind == "indexed" else 12
    if kind == "removed-files":
        count = 73 + 145
    if kind == "gaps":
        count = 73 + 73 + 145
    if kind == "parent-deep":
        count = 29003
    if kind == "parent-index":
        count = 247
    if kind in ("parent-node-history", "parent-history-wrapped"):
        links = {1024: 700, 2048: 2100, 4096: 7400}[size]
        count = 9+links+(links+255)//256
    if kind == "parent-nodes":
        count = 3+{1024: 700, 2048: 2100, 4096: 7400}[size]
    if kind in ("sequence", "tandem", "later", "rename-again", "sequence-gap", "window", "interval", "between16", "between17", "child-change", "parent-change"):
        count = 8
    assert len(truth) == count
    return run.stdout, truth


def legacy_names(exe,raw):
    assert digest(exe.read_bytes()) == ORACLE
    with TemporaryDirectory() as t:
        src = Path(t)/"disk"
        src.write_bytes(raw)
        src.chmod(0o400)
        data = subprocess.check_output([exe, src], timeout=45, stderr=subprocess.PIPE)
        assert src.read_bytes() == raw
    result = set()
    parents = {}
    for line in data.splitlines():
        depth = len(line)-len(line.lstrip())
        if found := re.search(rb"\(ino=(\d+), parent=(\d+)\)$", line):
            parents[depth] = found[1].decode()
            continue
        if found := re.fullmatch(rb"\s+\S+ (.+?)  \(ino=(\d+)\)", line):
            result.add((found[2].decode(), parents[depth-4], found[1]))
    return result


def legacy(exe, raw, truth):
    if exe is None:
        return set()
    result = legacy_names(exe,raw)
    assert len(result & truth) >= 5, result
    return result & truth


def tree(exe, ref, report):
    args = ["query", *ref, "--directory-tree"]
    stats = cli(exe, *args, "--summary")
    assert "entries" not in stats
    entries = []
    while True:
        page = cli(exe, *args, "--offset", len(entries), "--limit", 113)
        for k in stats:
            assert page[k] == stats[k]
        entries.extend(page.get("entries", []))
        if not page.get("next"):
            break
        assert page["next"] == len(entries)
    assert len(entries) == stats["rows"] and stats["observations"] == len(report.get("entries", []))
    assert not cli(exe, *args, "--offset", len(entries)).get("entries")
    assert sorted(i for row in entries for i in row.get("page_refs", [])) == list(range(len(report.get("pages", []))))
    assert sorted(i for row in entries for i in row.get("entry_refs", [])) == list(range(len(report.get("entries", []))))
    for wrong in (["--limit", 257], ["--offset", -1], ["--tree"], ["--directory", "kept"],
                  ["--summary", "--limit", 1], ["--compare", "other"]):
        cli(exe, *args, *wrong, fail=True)
    return stats, entries


def exercise(exe, raw, *extra, live=True, browse=False, members=False, retry=False, fail=False,
             history_version=None, measurements=None):
    with TemporaryDirectory() as t:
        base = Path(t)
        root, work, out, plan = (base/p for p in ("src", "work", "out", "plan"))
        work.mkdir()
        out.mkdir()
        if members:
            graph = striped(base, raw, 4096, 4)
            root.write_text(json.dumps(graph))
            source = ["--storage", root]
        else:
            root.write_bytes(raw)
            source = ["--source", root]
        root.chmod(0o400)
        args = [*source, "--work", work, "--output", out, "--driver", "ext4", "--inspect-directories"]
        if live:
            args.append("--include-live")
        p = cli(exe, "plan", *args, *extra)
        assert "+directory/" in p["algorithm"] and p["request"]["inspect_directories"]
        if history_version:
            assert f"+directory-history/{history_version}" in p["algorithm"]
        assert ("+directory-history/" in p["algorithm"]) == ("--directory-history" in extra)
        assert p["request"].get("directory_history", False) == ("--directory-history" in extra)
        assert not list(work.iterdir()) and not list(out.iterdir())
        plan.write_text(json.dumps(p))
        auth = ["--plan", plan, "--approve", p["id"]]
        if retry:
            cli(exe, "run", "--plan", plan, fail=True)
            cli(exe, "run", "--plan", plan, "--approve", "0"+p["id"], fail=True)
            assert not list(work.iterdir()) and not list(out.iterdir())
        result = cli(exe, "run", *auth, fail=fail)
        assert not list(out.iterdir())
        if fail:
            return
        if measurements is not None:
            measurements.append(result["read_bytes"])
        assert not any(result[k] for k in ("candidates", "delivered", "written"))
        ref = ["--work", work, "--job", p["id"]]
        report = cli(exe, "query", *ref)
        assert report["summary"] == result and not report["candidates"] and not report["receipts"]
        assert not report.get("filesystems") and not report.get("raw_fragments")
        r = report["directories"]
        if retry:
            cli(exe, "resume", *auth)
            assert cli(exe, "query", *ref)["directories"] == r
            assert not list(out.iterdir())
        if not members:
            assert root.read_bytes() == raw
        return r, tree(exe, ref, r) if browse else None


def identity(report):
    pages = report.get("pages", [])
    return {(v["object"], pages[v["page"]]["owner"], bytes.fromhex(v["name_hex"]))
            for v in report.get("entries", [])}


def check(exe, old, size, kind):
    raw, truth = make(size, kind)
    prior = legacy(old, raw, truth)
    r, (stats, display) = exercise(exe, raw, browse=True, retry=True)
    assert r["status"] == "completed" and stats["status"] == "completed", r.get("issues")
    assert r["block_size"] == size and r["free_blocks_inspected"] > 0
    assert not r["unreadable_blocks"] and not r["unmatched_leaves"]
    n = 500 if kind == "indexed" else 0
    got = identity(r)
    assert prior <= got
    extras = got-truth
    assert extras == {("11", "2", b"lost+found")}, sorted(extras)[:3]
    missing = {b"gone", b"former"} | ({b"big"} if n else set())
    assert {name for _, _, name in truth-got} == missing
    assert len(truth-got) == len(missing) == stats["generated"]
    assert stats["file_names"] == 7+n and not stats["detached"]
    assert stats["distinct_names"] == len(got)
    assert stats["directories"] == 7+int(n > 0)
    directories = {x["object"]: x for x in display if x["kind"] == "directory"}
    for obj, parent, name in truth:
        if name in missing:
            assert directories[obj]["name_source"] == "generated" and directories[obj]["parent"] == parent
    assert any(x["display_path"].endswith("/nested/旧文件.txt") for x in display)
    assert any("~dre-" in x["display_path"] for x in display)
    assert all(p["checksum"] == ("unavailable" if kind == "legacy" else "passed") for p in r["pages"])
    for row in r["entries"]:
        page = r["pages"][row["page"]]
        at = row["offset"]
        assert page["offset"] <= at < page["offset"]+size
        assert str(u32(raw, at)) == row["object"]
        assert raw[at+8:at+8+raw[at+6]].hex() == row["name_hex"]
    if n:
        assert sum(1 for x in r["pages"] if x["kind"] == "index-root") == 1
        assert len({name for _, _, name in got if name.startswith(b"known-")}) == n
    private, _ = exercise(exe, raw, live=False)
    assert all(x["target"] == "deleted" for x in private["entries"])
    withheld = {b"visible.dat", b"old-link", b"kept", b"lost+found"}
    assert identity(private) == {x for x in got if x[2] not in withheld}
    assert private["suppressed_names"] >= len(withheld)
    print("ET08d", size, kind, "old file mappings", len(prior), "file mappings", stats["file_names"],
          "evidence", stats["observations"], "distinct", len(got), "unknown names", len(missing), flush=True)
    return raw, truth, r


def denial(exe, raw):
    with TemporaryDirectory() as t:
        root = Path(t)
        disk, work, out = root/"disk", root/"work", root/"out"
        work.mkdir()
        out.mkdir()
        disk.write_bytes(raw)
        disk.chmod(0o400)
        base = ["plan", "--source", disk, "--work", work, "--output", out, "--inspect-directories"]
        invalid = [
            ["--allow-partial"], ["--directory", "kept"], ["--match-sha256", digest(raw)], ["--save-index"],
            ["--object", "15"], ["--driver", "gzip"], ["--driver", "xfs"], ["--check-stream", "ogg"],
            ["--method", "normal"], ["--inspect-allocation", "10:128"], ["--inspect-md"], ["--layout"],
            ["--list-only"], ["--outer-only"], ["--carve-raw-fragments"], ["--probe-backups"],
        ]
        for flags in ([], ["--driver", "ext4"], ["--driver", "ext4", "--method", "journal"], ["--driver", "xfs"]):
            cli(exe, *base[:-1], "--directory-history", *flags, fail=True)
        for extra in invalid:
            cli(exe, *base, "--driver", "ext4", *extra, fail=True)
        for args in ([], ["--driver", "xfs"], ["--driver", "ntfs"], ["--driver", "gzip"]):
            cli(exe, *base, *args, fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())
    for opt, val in [("--max-candidates", 1), ("--max-read", 2048), ("--member-sha256", "data="+"0"*64)]:
        exercise(exe, raw, opt, val, fail=True)
    print("ET08d rejected", len(invalid)+4, "plan conflicts, two budgets and incorrect member digest")


def changed(raw, start):
    data = bytearray(raw)
    data[start] ^= 1
    return data


def damage(exe, raw, ref):
    pages = ref["pages"]
    first = next(p for p in pages if p["kind"] == "index-root" and p["state"] == "released")
    big = int(first["owner"])
    leaf = next(p for p in pages if p["state"] == "released" and p["kind"] == "leaf")
    at = leaf["offset"]
    assert any(pages[x["page"]]["offset"] == at and x["evidence"] == "row" for x in ref["entries"])
    for disk, flags in ((changed(raw, at+9), []), (changed(raw, at+4095), []),
                        (raw, ["--gap", f"{at+123}:1"])):
        report, _ = exercise(exe, disk, *flags)
        assert report["status"] == "partial"
        assert not any(p["offset"] == at for p in report["pages"])
        assert report["unreadable_blocks"] == int(bool(flags))
        assert report["unmatched_leaves"] == int(not flags)
        exact = identity(report)
        assert exact <= identity(ref) and any(x[2] == b"a.txt" for x in exact)
        assert len(exact) < len(identity(ref))
    gen = inode(raw, big)+100
    replaced = changed(raw, gen)
    fix_inode(replaced, big)
    # Independently change the index, its owning record, or its generation.
    for disk in (changed(raw, first["offset"]+4095), changed(raw, first["offset"]+34),
                 changed(raw, gen), replaced):
        r, _ = exercise(exe, disk)
        assert r["status"] == "partial"
        assert all(p["owner"] != str(big) for p in r.get("pages", []))
        assert not any(name.startswith(b"known-") for _, _, name in identity(r))
        assert len(identity(r)) == len(identity(ref))-500
    descriptor = 4096
    block_bitmap = u32(raw, descriptor)*4096
    inode_bitmap = u32(raw, descriptor+4)*4096
    for loc in [descriptor+30, block_bitmap+10, inode_bitmap+11]:
        r, _ = exercise(exe, changed(raw, loc))
        assert r["status"] == "partial"
        assert not r.get("entries") and not any(p["state"] == "released" for p in r.get("pages", [])), loc
    for data in [raw[:8192], bytes(1 << 20)]:
        r, _ = exercise(exe, data)
        assert r["status"] == "partial" and not r.get("entries")
    print("ET08d missing byte and damaged leaves, root, generation, descriptor and bitmaps isolated", flush=True)


def layers(exe, raw, ref):
    flags = ["--member-sha256", "data="+digest(raw)]
    for mode in ("stripe", "range", "mbr", "gpt"):
        if mode == "stripe":
            r, _ = exercise(exe, raw, *flags, members=True, retry=True)
        elif mode == "range":
            body = b"p"*513 + raw + b"tail"
            r, _ = exercise(exe, body, "--read", f"513:{len(raw)}", *flags)
        else:
            spec = "start=2048,size=131072,type=linux\n"
            disk, _ = make_table(512, "dos" if mode == "mbr" else mode, spec, size=68*MIB)
            disk[MIB:MIB+len(raw)] = raw
            r, _ = exercise(exe, disk, "--partition", 1, *flags)
        assert r == ref, mode
    print("ET08d 4-member stripe, shifted view, MBR and GPT all identical to direct inspection", flush=True)


if __name__ == "__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB") == "1" and os.getenv("DRE_PRIVATE_MOUNT") == "1" and os.getuid() != 0
    exe = Path(sys.argv[1]).resolve()
    old = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    for size in (1024, 2048, 4096):
        for kind in ("small", "legacy", "indexed"):
            raw, truth, report = check(exe, old, size, kind)
    denial(exe, raw)
    damage(exe, raw, report)
    layers(exe, raw, report)

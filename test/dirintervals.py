"""ET08l. Directory updates separated by other committed transactions."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from directory import exercise, identity, make
from directoryhistory import HISTORY, fix_record, records
from dirsequence import releases
from extmeta import crc, inode, put16, seed, u16, u32
from historical import fix_log_tag


def natural(exe, size, kind, expected, span, previous=None):
    raw, truth = make(size, kind)
    planned = {v for v in truth if v[2].startswith(b"entry")}
    wanted = {v for v in planned if int(v[2][-1:]) in expected}
    assert len(planned) == 3
    plain, _ = exercise(exe, raw)
    report, (stats, paths) = exercise(exe, raw, HISTORY, browse=True, retry=True, history_version=6)
    assert identity(plain).isdisjoint(planned)
    assert identity(report) == identity(plain) | wanted, (kind, releases(report), report.get("issues"))
    assert stats["generated"] == 3-len(wanted)
    assert (report["status"] == "completed") == (len(wanted) == 3)
    assert len(releases(report)) == len(wanted)
    subset, _ = exercise(exe, raw, HISTORY, live=False)
    assert identity(subset) == wanted
    assert {p["display_path"] for p in paths if p["display_path"].startswith("box/entry")} == {
        "box/"+name.decode() for _, _, name in wanted}
    records_by_block, commits = records(raw, size)
    for name, evidence in releases(report).items():
        page = report["pages"][evidence["page"]]
        j = page["journal"]
        n = span if name == b"entry1" else 0
        assert j.get("verified_between", 0) == n and bool(n) == ("verified_between" in j)
        start, end = j["sequence"], j["release_sequence"]
        assert end == start+n+1
        home = report["pages"][j["home_page"]]["offset"]//size
        child = report["pages"][evidence["release"]["root_page"]]["offset"]//size
        assert records_by_block[start, home][2] == page["offset"]
        assert records_by_block[end, home][2] == j["after_offset"]
        assert (start, child) in records_by_block
        for middle in range(start+1, end):
            assert middle in commits and (middle, home) not in records_by_block and (middle, child) not in records_by_block
            for target in (int(page["owner"]), int(evidence["object"])):
                block, pos = divmod(inode(raw, target), size)
                if (middle, block) in records_by_block:
                    old = records_by_block[start, block][2]+pos
                    update = records_by_block[middle, block][2]+pos
                    stride = u16(raw, 1024+88)
                    assert raw[old:old+stride] == raw[update:update+stride]
    if previous:
        old, _ = exercise(previous, raw, HISTORY, history_version=2)
        assert identity(old) <= identity(report) and set(releases(old)) == {b"entry2"}
        print("ET08l previous", size, kind, 1, len(wanted)-1, flush=True)
    print("ET08l interval", size, kind, len(wanted), 3-len(wanted), span, flush=True)
    return raw, plain, report


def faults(exe, raw, plain, report):
    size = 4096
    m, commits = records(raw)
    row = releases(report)[b"entry1"]
    page = report["pages"][row["page"]]
    j = page["journal"]
    assert j["verified_between"] == 16
    low, high = j["sequence"], j["release_sequence"]
    parent = int(page["owner"])
    child = int(row["object"])
    home = report["pages"][j["home_page"]]["offset"]//size
    root = report["pages"][row["release"]["root_page"]]["offset"]//size
    names = identity(report)-identity(plain)
    keep = {2}
    other = {0, 2}
    seen = set()

    def check(label, data, ids, *flags):
        r, _ = exercise(exe, data, HISTORY, *flags)
        expected = {v for v in names if int(v[2][-1:]) in ids}
        assert r["status"] == "partial" and r["issues"]
        assert identity(r) == identity(plain) | expected, (label, releases(r), r.get("issues"))
        assert label not in seen
        seen.add(label)

    for n in (low+1, low+8, high-1):
        check(("gap", n), raw, set(), "--gap", f"{commits[n]}:1")
        for number, ids in ((parent, keep), (child, other)):
            # Mutate only a middle image. Both boundary versions and
            # every checksum remain consistent with their own bytes.
            table, pos = divmod(inode(raw, number), size)
            desc, tag, page = m[n, table]
            data = bytearray(raw)
            data[page+pos+144] ^= 1
            fix_record(data, number, page+pos)
            fix_log_tag(data, desc, tag, page)
            check(("lifetime", n, number), data, ids)

    bitmap = u32(raw, size)
    changes = sorted(n for n, b in m if low < n < high and b == bitmap)
    assert len(changes) == 2 and u16(raw, 1024+254) == 64
    bpg = u32(raw, 1024+32)
    for n in changes:
        for block, ids in ((root, other), (home, keep)):
            assert block < bpg
            data = bytearray(raw)
            desc, tag, page = m[n, bitmap]
            byte, bit = divmod(block, 8)
            assert data[page+byte] & (1 << bit)
            data[page+byte] ^= 1 << bit
            value = crc(data[page:page+bpg//8], seed(data))
            fix_log_tag(data, desc, tag, page)
            desc, tag, page = m[n, 1]
            put16(data, page+24, value & 65535)
            put16(data, page+56, value >> 16)
            put16(data, page+30, 0)
            put16(data, page+30, crc(data[page:page+64], crc(bytes(4), seed(data))) & 65535)
            fix_log_tag(data, desc, tag, page)
            check(("allocation", n, block), data, ids)
    print("ET08l faults", len(seen), flush=True)


def upgrade(before, current, raw, prior_version=2):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        src, work, out = root/"disk", root/"job", root/"out"
        work.mkdir()
        out.mkdir()
        src.write_bytes(raw)
        src.chmod(0o400)
        args = ["--driver", "ext4", "--inspect-directories", "--source", src, "--work", work, "--output", out]
        assert cli(before, "plan", *args) == cli(current, "plan", *args)
        plans = []
        for exe, version in ((before, prior_version), (current, 6)):
            p = cli(exe, "plan", *args, HISTORY)
            assert f"+directory-history/{version}" in p["algorithm"]
            spec = root/f"plan{version}"
            spec.write_text(json.dumps(p))
            plans.append(["--plan", spec, "--approve", p["id"]])
        first, second = plans
        assert first[-1] != second[-1]
        cli(before, "run", *second, fail=True)
        cli(current, "run", *first, fail=True)
        assert not list(work.iterdir())
        for exe, other, plan in ((current, before, second), (before, current, first)):
            cli(exe, "run", *plan)
            ref = ["--work", work, "--job", plan[-1]]
            original = cli(exe, "query", *ref)
            cli(other, "resume", *plan, fail=True)
            assert original == cli(exe, "query", *ref)
            cli(exe, "resume", *plan)
            again = cli(exe, "query", *ref)
            # A successful resume repeats the same reads to revalidate
            # the complete observation. No other result may change.
            first_read = original["summary"]["read_bytes"]
            assert first_read > 0 and again["summary"]["read_bytes"] == first_read*2
            again["summary"]["read_bytes"] = first_read
            assert original == again
            print("ET08l recheck", first_read, first_read*2, flush=True)
        assert src.read_bytes() == raw and not list(out.iterdir())
        print("ET08l upgrade 4", flush=True)

if __name__ == "__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB") == "1" and os.getenv("DRE_PRIVATE_MOUNT") == "1" and os.getuid() != 0
    exe = Path(sys.argv[1]).resolve()
    previous = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    for size in (1024, 2048, 4096):
        for kind, wanted, count in (("between17", {2}, 0), ("parent-change", {2}, 0),
                                    ("child-change", {0, 2}, 0), ("interval", {0, 1, 2}, 1),
                                    ("between16", {0, 1, 2}, 16)):
            image, base, result = natural(exe, size, kind, wanted, count, previous)
    faults(exe, image, base, result)
    if previous:
        upgrade(previous, exe, image)

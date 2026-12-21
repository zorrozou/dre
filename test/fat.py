"""Read-only FAT-family oracles. Only the private helper creates fresh images."""
from pathlib import Path
import hashlib
import os
import subprocess
import sys
import tempfile

from acceptance import cli, run_job
from ext4 import tool


def fixture(kind):
    assert kind in ("12", "16", "32", "exfat")
    recipe = Path(__file__).with_name("create-fat.sh")
    raw = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                          "/bin/bash", "-s", "--", kind],
                         input=recipe.read_bytes(), capture_output=True, timeout=180, check=True).stdout
    assert len(raw) == {"12": 1440 << 10, "16": 32 << 20,
                        "32": 96 << 20, "exfat": 64 << 20}[kind]
    with tempfile.TemporaryDirectory() as tmp:
        image = Path(tmp) / "volume"
        image.write_bytes(raw)
        image.chmod(0o400)
        tool("fsck.exfat" if kind == "exfat" else "fsck.fat", "-n", image)
    return raw


def originals():
    actual = {"README.TXT": b"root entry", "project/empty": b"",
              "project/原件-数据-💾.txt": b"utf"*131,
              "project/a long name with spaces and capitals.BIN": b"named"*219,
              "project/pieces.dat": hashlib.shake_256(b"long-lived").digest(33179),
              "project/occupied": b"other"*1452}
    for i in range(21):
        actual[f"project/n{i:02}"] = bytes([i+1])*(90+i)
    return actual


OLD = b"old"*73
DOC = b"gone"*71
SEG = hashlib.shake_256(b"gone").digest(13319)


def job(exe, raw, *opts, driver="fat"):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        s, items, receipts = run_job(exe, root, raw, ["--driver", driver, *opts])
        out = root / "out" / ("job-" + s["job_id"])
        bodies = [(out / r["file"]).read_bytes() for r in receipts]
        report = cli(exe, "query", "--work", root / "work", "--job", s["job_id"])
        assert all(x["driver"] == driver for x in items)
        return report, bodies


def by_name(r, name):
    x, = [x for x in r["candidates"] if any(link["path"] == name
           for link in x["file"].get("links", []))]
    return x


def compare(report, bodies, size, *, exfat=False):
    expect = originals()
    assert len(report["candidates"]) == 30
    assert len(bodies) == 30
    idx = {x["id"]: x for x in report["candidates"]}
    live = set()
    deleted = []
    for r, payload in zip(report["receipts"], bodies, strict=True):
        x = idx[r["candidate_id"]]
        links = x["file"].get("links", [])
        if x["file"]["status"] == "deleted":
            assert not any(t["proven"] for t in links)
            deleted.append(payload)
        else:
            assert all(link["proven"] and link["visibility"] == "visible" for link in links)
            name, = set(t["path"] for t in links) & expect.keys()
            assert payload == expect[name] and name not in live
            live.add(name)
    assert live == expect.keys()
    assert sorted(deleted) == sorted([OLD, DOC, SEG if exfat else SEG[:size]])
    assert len(by_name(report, "project/pieces.dat")["file"]["runs"]) >= 2
    assert by_name(report, "project/deleted document long.bin")["readable"] == 284
    item = by_name(report, "project/deleted segmented.bin")
    if not exfat:
        assert [(p["state"], p["length"]) for p in item["content"]] == [
            ("data", size), ("inferred", len(SEG)-size)]
        assert item["readable"] == size and item["grade"] == "partial"
        assert not next(x for x in idx.values() if x["file"]["size"] == 219)["file"].get("links")
    else:
        assert item["readable"] == len(SEG) and item["grade"] == "mapped"


def get(raw, at, n):
    return int.from_bytes(raw[at:at+n], "little")


def classic(exe, kind):
    raw = fixture(kind)
    unit = get(raw, 11, 2) * raw[13]
    args = ["--include-live", "--allow-partial"]
    r, bodies = job(exe, raw, *args)
    compare(r, bodies, unit)
    assert "FAT"+kind in r["filesystems"][0]["probe"]["reason"]
    assert r["summary"]["status"] == "partial"
    basic, deleted = job(exe, raw)
    assert len(basic["candidates"]) == 3 and sorted(deleted) == sorted([OLD, DOC])
    _, scoped = job(exe, raw, *args, "--directory", "project")
    assert sorted(scoped) == sorted(v for k, v in originals().items() if k.startswith("project/"))
    print("FAT"+kind, "27 live, 2 deleted, known first cluster", unit,
          "delivered total", sum(map(len, bodies)), flush=True)
    if kind != "32":
        return

    # FAT32 duplicate and active table handling are checked independently
    # using the known location of the file, without asking DRE for an LCN.
    table = get(raw, 14, 2) * 512
    table_size = get(raw, 36, 4) * 512
    heap = table + 2*table_size
    pieces = originals()["project/pieces.dat"]
    at = raw.index(pieces[:4096])
    assert (at-heap) % unit == 0
    first = 2 + (at-heap)//unit
    assert get(raw, table+4*first, 4) == first+1
    pos = table + 4*first
    compare(*job(exe, raw, *args, "--gap", f"{pos}:1"), unit)
    compare(*job(exe, raw, *args, "--gap", f"{table}:{table_size}"), unit)
    altered = bytearray(raw)
    altered[pos:pos+4] = (first+3).to_bytes(4, "little")
    partial, got = job(exe, bytes(altered), *args)
    assert by_name(partial, "project/pieces.dat")["readable"] == 0
    assert pieces not in got
    assert any("disagree" in a["reason"] for a in partial["filesystems"][0]["issues"])
    altered[40:42] = (0x81).to_bytes(2, "little")
    compare(*job(exe, bytes(altered), *args), unit)

    # Even two consistent copies cannot legitimize a cycle.
    for delta in [0, table_size]:
        altered[pos+delta:pos+delta+4] = first.to_bytes(4, "little")
    altered[40:42] = bytes(2)
    loop, got = job(exe, bytes(altered), *args)
    assert by_name(loop, "project/pieces.dat")["readable"] == 0 and pieces not in got
    # A deleted starting cluster occupied by any new file is not ours.
    deleted_offset = raw.index(b"\xe5LD     TXT")
    reuse = bytearray(raw)
    reuse[deleted_offset+26:deleted_offset+28] = (first & 0xffff).to_bytes(2, "little")
    reuse[deleted_offset+20:deleted_offset+22] = (first >> 16).to_bytes(2, "little")
    freed, got = job(exe, bytes(reuse), "--allow-partial")
    assert sorted(got) == sorted([DOC, SEG[:unit]])
    conflict, = [x for x in freed["candidates"] if x["file"]["size"] == 219]
    assert conflict["readable"] == 0 and conflict["disposition"] == "withheld"
    # Bad long-name checksum must not confer a path, even though the
    # independently valid short entry and data remain recoverable.
    bad = bytearray(raw)
    location = raw.index(b"ALONGN~1BIN")
    assert bad[location-32+11] == 15
    bad[location-32+13] ^= 1
    result, got = job(exe, bytes(bad), "--include-live")
    aliased = by_name(result, "project/ALONGN~1.BIN")
    assert len(aliased["file"]["links"]) == 1 and b"named"*219 in got
    print("FAT32 mirror gap, table loss, disagreement, active table, cycle, reuse and LFN rejection passed",
          flush=True)


def main(exe):
    if (not __debug__ or os.getuid() == 0 or os.getenv("DRE_PRIVATE_MOUNT") != "1" or
            os.getenv("DRE_REMOTE_LAB") != "1"):
        raise SystemExit("Requires isolated non-root lab with private namespace")
    for kind in ("12", "16", "32"):
        classic(exe, kind)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())

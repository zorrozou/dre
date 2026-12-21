"""Disk layout experiments in newly allocated regular files only."""
from pathlib import Path
import json
import os
import struct
import sys
import tempfile
import zlib

from acceptance import record, run_job, cli
from ext4 import tool

MIB = 1 << 20


def make_table(sector, scheme, spec, size=24*MIB):
    with tempfile.TemporaryDirectory() as temp:
        path = Path(temp) / "scratch.img"
        with path.open("xb") as stream:
            stream.truncate(size)
        tool("sfdisk", "--sector-size", str(sector), "--no-reread", "--no-tell-kernel", "--quiet",
             path, data=("label: " + scheme + "\nunit: sectors\n\n" + spec).encode())
        expected = json.loads(tool("sfdisk", "--sector-size", str(sector), "-J", path))["partitiontable"]
        return bytearray(path.read_bytes()), expected["partitions"]


def check(exe, disk, args, state, expected=(), phase=None):
    with tempfile.TemporaryDirectory() as tmp:
        base = Path(tmp).resolve()
        s, items, r = run_job(exe, base, disk, args)
        report = cli(exe, "query", "--work", base / "work", "--job", s["job_id"])
        layout = report["layout"]
        assert layout["status"] == state, layout
        assert s["status"] == (phase or ("completed" if state == "consistent" else "partial")), s
        bodies = [(base / "out" / ("job-" + s["job_id"]) / rec["file"]).read_bytes() for rec in r]
        assert sorted(bodies) == sorted(expected), (s, layout)
        if not items:
            assert not r
        if "--layout" in args or not layout.get("selected"):
            assert not items and s["scanned"] == 0 and s["read_bytes"] < 128*1024
        return s, items, layout


def patch_array(disk, sector, lba, mutate):
    pos = lba * sector
    start = struct.unpack_from("<Q", disk, pos + 72)[0] * sector
    count, unit = struct.unpack_from("<II", disk, pos + 80)
    mutate(disk, start)
    struct.pack_into("<I", disk, pos + 88, zlib.crc32(disk[start:start+count*unit]))
    struct.pack_into("<I", disk, pos + 16, 0)
    size = struct.unpack_from("<I", disk, pos + 12)[0]
    struct.pack_into("<I", disk, pos + 16, zlib.crc32(disk[pos:pos+size]))


def gpt(exe, sector):
    unit = MIB // sector
    disk, spec = make_table(sector, "gpt",
        f'start={unit},size={4*unit},type=linux,name="DRE-1"\n'
        f'start={9*unit},size={8*unit},type=linux,name="DRE-2"\n')
    original = record()
    for start in [MIB, 9*MIB]:
        disk[start+141:start+141+len(original)] = original
    # run_job inspects twice. The budget is cumulative across run + resume.
    stats, _, info = check(exe, disk, ["--layout", "--max-read", 96*1024], "consistent")
    assert stats["read_bytes"] == 512 + 2*(512 + 4096) + 2*16384
    assert [t["role"] for t in info["tables"]] == ["primary", "backup"]
    for table in info["tables"]:
        assert table["valid"] and table["sector_size"] == sector
        assert len(table["partitions"]) == len(spec)
        for p, s in zip(table["partitions"], spec):
            assert p["declared"] == p["available"] == {
                "offset": s["start"] * sector, "length": s["size"] * sector}
            for k in ("uuid", "name", "type"):
                assert p[k].upper() == s[k].upper()
    opts = ["--partition", 2, "--driver", "lucene"]
    s, c, _ = check(exe, disk, opts, "consistent", [original])
    assert s["scanned"] == 8*MIB and s["read_bytes"] < len(disk)
    assert len(c) == 1 and c[0]["content"][0]["physical"] == 9*MIB+141
    prefix = b"!" * 207
    _, shifted, _ = check(exe, prefix + disk + b"ignored", opts + ["--read", f"207:{len(disk)}"],
                          "consistent", [original])
    assert shifted[0]["content"][0]["physical"] == 9*MIB+141+207
    for off in [sector+16, sector*2, len(disk)-sector+16, len(disk)-2*sector]:
        bad = disk[:]
        bad[off] ^= 1
        _, _, result = check(exe, bad, opts, "degraded", [original])
        assert sum(t["valid"] for t in result["tables"]) == 1
    check(exe, disk, opts + ["--gap", f"{sector}:8"], "degraded", [original])
    short = disk[:10*MIB+39]
    s, _, result = check(exe, short, opts, "degraded", [original])
    assert result["selected"]["declared"]["length"] == 8*MIB
    assert s["scanned"] == result["selected"]["available"]["length"] == MIB+39
    bad = disk[:]
    patch_array(bad, sector, len(bad)//sector-1,
                lambda b, i: struct.pack_into("<Q", b, i+32, unit+1))
    _, _, result = check(exe, bad, opts, "conflict")
    assert len(result["tables"]) == 2 and all(t["valid"] for t in result["tables"])
    # Overlap that survives both checksum layers must be rejected.
    bad = disk[:]
    for lba in (1, len(disk)//sector-1):
        patch_array(bad, sector, lba, lambda b, i: struct.pack_into("<Q", b, i+40, 10*unit))
    check(exe, bad, opts, "unknown")
    check(exe, disk, ["--partition", 3], "degraded")
    print("GPT", sector, "both copies, gaps, truncation, CRC, conflicts, offsets passed", flush=True)


def mbr(exe):
    disk, spec = make_table(512, "dos", "start=2048,size=4096,type=83\n"
                            "start=8192,size=32768,type=5\nstart=10240,size=4096,type=83\n"
                            "start=20480,size=4096,type=83\n")
    original = record()
    for start in [MIB, 5*MIB, 10*MIB]:
        disk[start+85:start+85+len(original)] = original
    _, _, result = check(exe, disk, ["--layout"], "consistent")
    entries = result["tables"][0]["partitions"]
    assert [p["number"] for p in entries] == [1, 5, 6]
    for p, expected in zip(entries, [spec[0], spec[2], spec[3]]):
        assert p["available"] == {"offset": 512*expected["start"], "length": 512*expected["size"]}
    for n, start in ((1, MIB), (5, 5*MIB), (6, 10*MIB)):
        _, c, _ = check(exe, disk, ["--partition", n, "--driver", "lucene"], "consistent", [original])
        assert len(c) == 1 and c[0]["content"][0]["physical"] == start+85
    check(exe, disk, ["--partition", 2], "degraded")
    bad = disk[:]
    pos = 4*MIB
    next_rel = struct.unpack_from("<I", bad, pos+462+8)[0]
    dest = pos + next_rel * 512
    bad[dest+462:dest+478] = bad[pos+462:pos+478]
    check(exe, bad, ["--partition", 6], "unknown")
    check(exe, disk, ["--partition", 1, "--gap", f"{pos}:512"], "unknown")
    print("MBR primary, EBR 5/6, cycle and missing table passed", flush=True)


def filesystem(exe):
    disk, _ = make_table(512, "gpt", "start=2048,size=65536,type=linux\n", 40*MIB)
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / "ext4.img"
        with path.open("xb") as output:
            output.truncate(32*MIB)
        tool("mkfs.ext4", "-q", "-F", "-b", "4096", path)
        body = record()
        original = Path(tmp) / "payload"
        original.write_bytes(body)
        tool("debugfs", "-w", "-f", "-", path, data=f"write {original} /lost\nrm /lost\n".encode())
        disk[MIB:33*MIB] = path.read_bytes()
    _, items, _ = check(exe, disk, ["--driver", "ext4", "--partition", 1], "consistent", [body])
    assert len(items) == 1 and items[0]["content"][0]["physical"] == disk.index(body)
    with tempfile.TemporaryDirectory() as tmp:
        base = Path(tmp)
        s, _, rec = run_job(exe, base, disk, ["--find-volumes", "--driver", "ext4"])
        found = cli(exe, "query", "--work", base / "work", "--job", s["job_id"])["volumes"]
        assert len(found) == 1 and found[0]["span"] == {"offset": MIB, "length": 32*MIB}
        assert sorted(found[0]["matching_partitions"]) == ["gpt/512/backup/1", "gpt/512/primary/1"]
        assert s["volumes"] == 1 and not rec and s["status"] == "completed"
    print("GPT -> ext4 -> deleted data, absolute source address passed", flush=True)


def orphan_volumes(exe):
    import iso9660
    import romfs
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        image = bytearray(b"!" * (4*MIB-1081))
        expected = {}
        # Place the ext magic across a 4 MiB batch boundary. Backup superblocks
        # and misleading signatures in the gaps must not create extra volumes.
        for kind, size, args in (("ext4", 32, ["mkfs.ext4", "-F", "-q", "-b", "1024"]),
                                 ("btrfs", 128, ["mkfs.btrfs", "-q", "-f", "-m", "dup", "-d", "single"]),
                                 ("ntfs", 64, ["mkntfs", "-Q", "-F", "-s", "512", "-c", "4096",
                                               "-p", "0", "-H", "255", "-S", "63"]),
                                 ("xfs", 384, ["mkfs.xfs", "-q", "-f", "-m", "crc=1"])):
            path = root / (kind + ".img")
            with path.open("xb") as out:
                out.truncate(size*MIB)
            tool(*args, path)
            expected[kind] = (len(image), size*MIB)
            image += path.read_bytes()
            image += b"XFSB" + b"\x53\xef" + b"NTFS    " + b"!" * 1539
        optical = iso9660.mini()[0]
        firmware = romfs.mini()[0]
        # The latter has 64 bytes of outer padding. The false anchors
        # after both volumes are inside the authorized search range.
        for name, raw, logical in (("iso9660", optical, len(optical)), ("romfs", firmware, 1984)):
            expected[name] = (len(image), logical)
            image += raw + b"-rom1fs-" + b"CD001" + bytes(881)
    with tempfile.TemporaryDirectory() as tmp:
        base = Path(tmp)
        s, c, r = run_job(exe, base, image, ["--find-volumes", "--window", 65537])
        info = cli(exe, "query", "--work", base / "work", "--job", s["job_id"])
        found = info.get("volumes", [])
        assert not c and not r and s["status"] == "partial" and s["scanned"] == len(image)
        assert info["layout"]["status"] == "unknown"
        got = {item["driver"]["name"]: (item["span"]["offset"], item["span"]["length"]) for item in found}
        assert s.get("volumes") == len(found) == 6 and expected == got, (expected, got)
        assert all("matching_partitions" not in item for item in found)
    with tempfile.TemporaryDirectory() as tmp:
        # A gap intersecting the signature prevents discovery.
        data = image[:40*MIB]
        s, c, r = run_job(exe, Path(tmp), data, ["--find-volumes", "--driver", "ext4",
                                                "--gap", f"{4*MIB-1}:1"])
        assert s["status"] == "partial" and s.get("volumes", 0) == 0 and not c and not r
    print("Orphan ext4, Btrfs, NTFS, XFS, ISO 9660 and ROMFS geometries, recovery disabled, false markers rejected", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Requires the remote lab")
    exe = Path(sys.argv[1]).resolve()
    for size in (512, 4096):
        gpt(exe, size)
    mbr(exe)
    filesystem(exe)
    orphan_volumes(exe)

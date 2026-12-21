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
    assert kind in ("12", "16", "32", "exfat", "exfat4k")
    recipe = Path(__file__).with_name("create-fat.sh")
    raw = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                          "/bin/bash", "-s", "--", kind],
                         input=recipe.read_bytes(), capture_output=True, timeout=180, check=True).stdout
    assert len(raw) == {"12": 1440 << 10, "16": 32 << 20,
                        "32": 96 << 20, "exfat": 64 << 20, "exfat4k": 64 << 20}[kind]
    with tempfile.TemporaryDirectory() as tmp:
        image = Path(tmp) / "volume"
        image.write_bytes(raw)
        image.chmod(0o400)
        tool("fsck.exfat" if kind.startswith("exfat") else "fsck.fat", "-n", image)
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


def exsum(record, width, skip=()):
    value = 0
    for i, byte in enumerate(record):
        if i not in skip:
            value = ((value >> 1) + ((value & 1) << (width-1)) + byte) % (1 << width)
    return value


def sign_group(image, at):
    entries = bytearray(image[at:at+(1+image[at+1])*32])
    for i in range(0, len(entries), 32):
        entries[i] |= 128
    image[at+2:at+4] = exsum(entries, 16, (2, 3)).to_bytes(2, "little")


def sign_boot(image, start, sector=512):
    end = start+11*sector
    checksum = exsum(image[start:end], 32, (106, 107, 112))
    image[end:end+sector] = checksum.to_bytes(4, "little")*(sector//4)


def exfat(exe):
    raw = fixture("exfat")
    opts = ["--include-live", "--allow-partial"]
    def run(src, *other):
        return job(exe, src, *other, driver="exfat")
    four = fixture("exfat4k")
    assert four[108] == 12 and four[109] == 0
    compare(*run(four, *opts), 4096, exfat=True)
    with_prefix = b"!"*73 + four
    compare(*run(with_prefix, *opts, "--read", f"73:{len(four)}"), 4096, exfat=True)
    report, bodies = run(raw, *opts)
    compare(report, bodies, 4096, exfat=True)
    assert report["summary"]["status"] == "completed"
    r, got = run(raw)
    assert sorted(got) == sorted([OLD, DOC, SEG])
    _, scoped = run(raw, *opts, "--directory", "project")
    assert sorted(scoped) == sorted(v for k, v in originals().items() if k.startswith("project/"))
    print("exFAT passed 27 live, 3 deleted", sum(map(len, bodies)), "bytes", flush=True)

    sector = 1 << raw[108]
    unit = sector << raw[109]
    assert sector == 512 and unit == 4096
    table = get(raw, 80, 4)*sector
    table_bytes = get(raw, 84, 4)*sector
    heap = get(raw, 88, 4)*sector
    def address(cluster):
        return heap+(cluster-2)*unit
    root = address(get(raw, 96, 4))
    bitmap_entry, = [x for x in range(root, root+unit, 32) if raw[x] == 0x81]
    upcase_entry, = [x for x in range(root, root+unit, 32) if raw[x] == 0x82]
    upcase = address(get(raw, upcase_entry+20, 4))
    bitmap = address(get(raw, bitmap_entry+20, 4))
    directory = address(get(raw, root+4*32+32+20, 4))
    def group(name):
        anchor = name[:15].encode("utf-16-le")
        idx = raw.index(anchor, directory, directory+unit)-66
        assert raw[idx] in (5, 133) and (idx-directory) % 32 == 0
        return idx
    # Distinguish the volume's UTF-16 table from host case conversion.
    length=get(raw,upcase_entry+24,8)
    assert 512<=length<=2*unit and get(raw,upcase+2*0xe9,2)==0xc9
    assert get(raw,upcase+2*0xc9,2)==0xc9
    for marker,expected,conflict in (("é","é",False),("è","É",True)):
        change=bytearray(raw)
        pos=upcase+2*ord(marker)
        change[pos:pos+2]=expected.encode("utf-16-le")
        check=exsum(change[upcase:upcase+length],32)
        change[upcase_entry+4:upcase_entry+8]=check.to_bytes(4,"little")
        for old,new,upper in (("n00",marker+"00",expected+"00"),("n01","É00","É00")):
            idx=group(old)
            assert change[idx+35]==3
            change[idx+66:idx+72]=new.encode("utf-16-le")
            change[idx+36:idx+38]=exsum(upper.encode("utf-16-le"),16).to_bytes(2,"little")
            sign_group(change,idx)
        r,all_data=run(bytes(change),*opts)
        assert sorted(all_data)==sorted(bodies)
        _,scoped=run(bytes(change),*opts,"--directory","project")
        known=originals()
        keep=[v for k,v in known.items() if k.startswith("project/") and
              (not conflict or k not in ("project/n00","project/n01"))]
        print("exFAT volume table",marker,expected,"authorized",len(scoped),"expected",len(keep),flush=True)
        assert sorted(scoped)==sorted(keep)
        paths=[link["path"] for row in r["candidates"] for link in row["file"].get("links",[])]
        for path in ("project/"+marker+"00","project/É00"):
            assert (path in paths)==(not conflict)
    long = group("deleted segmented.bin")
    start = get(raw, long+52, 4)
    assert raw[long+33] == 3 and address(start) == raw.index(SEG)
    # The corresponding FAT entries of contiguous streams are irrelevant.
    changed = bytearray(raw)
    changed[table+4*start:table+4*start+16] = b"\xf7\xff\xff\xff"*4
    compare(*run(bytes(changed), *opts), unit, exfat=True)
    # One reallocated middle cluster must not disqualify independent pieces.
    reused = bytearray(raw)
    bit = start-2+1
    reused[bitmap+bit//8] |= 1 << (bit % 8)
    result, parts = run(bytes(reused), "--allow-partial")
    assert sorted(parts) == sorted([OLD, DOC, SEG[:unit], SEG[2*unit:]])
    partial = by_name(result, "project/deleted segmented.bin")
    assert partial["grade"] == "partial" and partial["readable"] == len(SEG)-unit
    _, safe = run(bytes(reused))
    assert sorted(safe) == sorted([OLD, DOC])
    # Recalculate the group checksum after changing the valid length,
    # preserving non-zero bytes behind the new end of valid data.
    changed = bytearray(raw)
    valid = 4231
    changed[long+40:long+48] = valid.to_bytes(8, "little")
    sign_group(changed, long)
    result, data = run(bytes(changed))
    assert sorted(data) == sorted([OLD, DOC, SEG[:valid]+bytes(len(SEG)-valid)])
    assert by_name(result, "project/deleted segmented.bin")["content"][-1]["state"] == "known_zero"
    changed[long+40:long+48] = (len(SEG)+1).to_bytes(8, "little")
    sign_group(changed, long)
    assert sorted(run(bytes(changed))[1]) == sorted([OLD, DOC])
    print("exFAT stale FAT ignored, middle cluster reuse and valid length passed", flush=True)

    changed = bytearray(raw)
    changed[long+2] ^= 2
    r, got = run(bytes(changed))
    assert sorted(got) == sorted([OLD, DOC]) and r["summary"]["status"] == "partial"
    changed = bytearray(raw)
    changed[upcase+7] ^= 1
    r, got = run(bytes(changed), *opts, "--directory", "project")
    assert not got and r["summary"]["status"] == "partial"
    assert all(not x["file"].get("links") for x in r["candidates"])
    changed = bytearray(raw)
    name_slot = group("pieces.dat")
    changed[name_slot+36] ^= 1
    sign_group(changed, name_slot)
    r, got = run(bytes(changed), *opts, "--directory", "project")
    assert originals()["project/pieces.dat"] not in got and len(got) == 25
    r, got = run(raw, *opts, "--gap", f"{bitmap}:1")
    assert not got and r["summary"]["status"] == "partial"
    # Main missing, backup valid. A valid but divergent copy is a conflict.
    changed = bytearray(raw)
    changed[0] ^= 1
    r, got = run(bytes(changed), *opts)
    compare(r, got, unit, exfat=True)
    assert r["summary"]["status"] == "partial"
    changed = bytearray(raw)
    backup = 12*sector
    changed[backup+100] ^= 1
    sign_boot(changed, backup)
    r, got = run(bytes(changed), *opts)
    assert not got and r["filesystems"][0]["status"] == "unsupported"
    r, got = run(raw, *opts, "--gap", f"{11*sector}:1", "--gap", f"{23*sector}:1")
    assert not got and r["filesystems"][0]["status"] == "not_matched"
    print("exFAT entry, name, bitmap, up-case, backup, conflict and two damaged boots passed", flush=True)

    # Synthesize a second FAT and paired bitmap. Only the main boot sector
    # controls the active set. The other bitmap deliberately claims SEG.
    pair = bytearray(raw)
    inactive = 100
    inactive_at = address(inactive)
    assert table+2*table_bytes < heap
    assert not pair[bitmap+(inactive-2)//8] & (1 << ((inactive-2) % 8))
    pair[table+4*inactive:table+4*inactive+4] = b"\xff"*4
    pair[bitmap+(inactive-2)//8] |= 1 << ((inactive-2) % 8)
    pair[inactive_at:inactive_at+unit] = pair[bitmap:bitmap+unit]
    second_entry = root+10*32
    assert pair[second_entry] == 0
    pair[second_entry:second_entry+32] = pair[bitmap_entry:bitmap_entry+32]
    pair[second_entry+20:second_entry+24] = inactive.to_bytes(4, "little")
    pair[bitmap_entry+1] = 1
    pair[table+table_bytes:table+2*table_bytes] = pair[table:table+table_bytes]
    pair[table:table+8] = bytes(8)
    pair[inactive_at+bit//8] |= 1 << (bit % 8)
    for bp in (0, backup):
        pair[bp+110] = 2
        sign_boot(pair, bp)
    pair[106] = 1
    compare(*run(bytes(pair), *opts), unit, exfat=True)
    pair[0] ^= 1
    r, got = run(bytes(pair))
    assert not got and r["filesystems"][0]["status"] == "unsupported"
    print("exFAT explicit active pair, stale inactive and missing live selector passed", flush=True)


def main(exe):
    if (not __debug__ or os.getuid() == 0 or os.getenv("DRE_PRIVATE_MOUNT") != "1" or
            os.getenv("DRE_REMOTE_LAB") != "1"):
        raise SystemExit("Requires isolated non-root lab with private namespace")
    for kind in ("12", "16", "32"):
        classic(exe, kind)
    exfat(exe)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())

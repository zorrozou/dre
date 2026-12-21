"""Independent NTFS CLI oracle for generated regular images."""
from pathlib import Path
import hashlib
import os
import re
import sys
import tempfile

from acceptance import run_job
from ext4 import kernel_image, tool


def check(exe, image, expected, *extra, partial=False):
    with tempfile.TemporaryDirectory() as tmp:
        base = Path(tmp).resolve()
        s, candidates, receipts = run_job(exe, base, image, ["--driver", "ntfs", *extra])
        assert all(x["driver"] == "ntfs" for x in candidates)
        got = [(base / "out" / ("job-" + s["job_id"]) / r["file"]).read_bytes() for r in receipts]
        assert sorted(expected) == sorted(got), (s, [len(x) for x in expected], [len(x) for x in got])
        assert (s["status"] == "partial") == partial, s
        return candidates


def layout(source):
    sector = int.from_bytes(source[11:13], "little")
    cluster = sector * source[13]
    mft = cluster * int.from_bytes(source[48:56], "little")
    n = int.from_bytes(source[64:65], "little", signed=True)
    record = cluster * n if n > 0 else 1 << -n
    return mft, cluster, record


def flat(exe, sector):
    with tempfile.TemporaryDirectory() as tmp:
        p = Path(tmp)
        path = p / "ntfs.img"
        with path.open("xb") as out:
            out.truncate(48 << 20)
        tool("mkntfs", "-F", "-Q", "-s", sector, "-c", 4096, path)
        text = b"ABCDEFGH" * 50
        ads = b"sidecar"
        (p / "a").write_bytes(text)
        (p / "b").write_bytes(ads)
        tool("ntfscp", path, p / "a", "/file.txt")
        tool("ntfscp", "-N", "notes", path, p / "b", "/file.txt")
        source = path.read_bytes()
        check(exe, source, [])
        c = check(exe, source, [text, ads], "--include-live")
        assert {x["file"]["key"].get("stream", "") for x in c} == {"", "notes"}
        assert len(next(x for x in c if x["readable"] == 400)["content"]) >= 3
        assert all(x["file"]["links"][0]["path"] == "file.txt" for x in c)
        mft, _, _ = layout(source)
        changed = bytearray(source)
        changed[mft + 510] ^= 1
        c = check(exe, bytes(changed), [text, ads], "--include-live")
        assert all(any(a["result"] == "mirror" for a in x["evidence"]) for x in c)
        print("NTFS sector", sector, "resident fixups, ADS and MFT mirror passed", flush=True)


def bitmap_gaps(exe):
    with tempfile.TemporaryDirectory() as tmp:
        p = Path(tmp)
        image = p / "ntfs.img"
        with image.open("xb") as out:
            out.truncate(48 << 20)
        tool("mkntfs", "-F", "-Q", "-c", 4096, "-s", 512, image)
        data = {f"n{k}": bytes([k])*113 for k in range(16)}
        body = hashlib.shake_256(b"bitmap").digest(24*4096)
        data["n16"] = body
        for name, payload in data.items():
            (p / name).write_bytes(payload)
            tool("ntfscp", image, p / name, "/" + name)
        raw = image.read_bytes()
        def lcn(number, attribute):
            report = tool("ntfscluster", "-I", number, image).decode()
            last = report.split(attribute + " - non-resident")[1]
            return int(re.search(r"^\s+0\s+(\d+)\s+\d+\s*$", last, re.M)[1])
        records = lcn(0, "0xb0")*4096
        clusters = lcn(6, "0x80")*4096
        assert lcn(80, "0x80")*4096 == raw.index(body)
        keep = [data[f"n{i}"] for i in range(17) if not 8 <= i < 16]
        items = check(exe, raw, keep, "--include-live", "--gap", f"{records+9}:1", partial=True)
        assert {int(x["file"]["key"]["object"]) for x in items} == set(range(64, 72)) | {80}
        at = raw.index(body)//4096
        skip = (at+8)//8
        lo = (skip*8-at)*4096
        hi = lo+8*4096
        expected = list(data.values())[:-1] + [body[:lo], body[hi:]]
        items = check(exe, raw, expected, "--include-live", "--gap", f"{clusters+skip}:1",
                      "--allow-partial", partial=True)
        x, = [i for i in items if i["grade"] == "partial"]
        assert [(p["offset"], p["length"]) for p in x["content"]
                if p["state"] == "missing"] == [(lo, hi-lo)]
        assert x["readable"] == 16*4096
        print("NTFS isolated one bitmap byte to eight MFT records or eight data clusters", flush=True)


def compressed(exe, cluster):
    with tempfile.TemporaryDirectory() as tmp:
        p = Path(tmp)
        image = p / "ntfs.img"
        with image.open("xb") as out:
            out.truncate(48 << 20)
        tool("mkntfs", "-F", "-Q", "-C", "-c", cluster, "-s", 512, image)
        unit = 16*cluster
        small = b"ok"
        raw = hashlib.shake_256(b"hi").digest(unit+48)
        content = b"recover!"*(unit//8) + bytes(unit) + raw + small*100
        bodies = {"mixed": content, "tiny": small}
        if cluster == 4096:
            bodies["tail"] = hashlib.shake_256(b"abc").digest(75331)
        for name, payload in bodies.items():
            (p / name).write_bytes(payload)
            tool("ntfscp", image, p / name, "/" + name)
            assert tool("ntfscat", image, "/" + name) == payload
        source = image.read_bytes()
        results = check(exe, source, bodies.values(), "--include-live")
        index = {x["file"]["links"][0]["path"]: x for x in results}
        assert index.keys() == bodies.keys()
        mixed = index["mixed"]
        assert [(p["state"], p["length"]) for p in mixed["content"]] == [
            ("decoded", unit), ("known_zero", unit), ("data", unit), ("decoded", 248)]
        assert all(p["decoding"]["codec"] == "lznt1" for p in mixed["content"][::3])
        if cluster == 4096:
            tail = index["tail"]["content"][-1]["decoding"]
            assert tail["encoded_size"] == 12288 and tail["actual_size"] == 9795
            assert tail["output_sha256"] == hashlib.sha256(bodies["tail"][unit:]).hexdigest()
            direct = mixed["content"][2]["physical"]
            # A one-byte fault in raw data only affects that byte.
            results = check(exe, source, [small, bodies["tail"], content[:unit], bytes(unit),
                                          raw[:21], raw[22:unit], content[3*unit:]], "--include-live", "--allow-partial",
                            "--gap", f"{direct+21}:1", partial=True)
            part, = [x for x in results if x["grade"] == "partial"]
            assert part["readable"] == len(content)-1
            check(exe, source, [small, bodies["tail"]], "--include-live",
                  "--max-expanded", str(2*unit-1), partial=True)
        print("NTFS LZNT1", cluster, "cluster compressed, full sparse, direct, short and resident passed",
              flush=True)


def compressed_unlink(exe):
    image = kernel_image("ntfs-lz")
    unit = 65536
    first = b"after unlink, " * 4681 + b"ab"
    middle = (hashlib.shake_256(b"entropy").digest(512)*8 + bytes(4096))*8
    tail = b"last" * 1961
    full = first + middle + tail
    obj, = check(exe, image, [full])
    assert obj["file"]["status"] == "deleted" and obj["readable"] == 138916
    assert all(p["state"] == "decoded" for p in obj["content"])
    assert [p["decoding"]["encoded_size"] for p in obj["content"]] == [4096, 8192, 4096]
    mft, cluster, size = layout(image)
    rec = mft + int(obj["file"]["key"]["object"]) * size
    attr = rec + int.from_bytes(image[rec+20:rec+22], "little")
    while attr < rec+size and image[attr:attr+4] != b"\x80\0\0\0":
        n = int.from_bytes(image[attr+4:attr+8], "little")
        assert 24 <= n <= size
        attr += n
    assert attr < rec+size and image[attr+32:attr+36] == b"\x48\0\4\0"
    start = attr + 72
    base = int.from_bytes(image[start+2:start+4], "little")
    assert image[start:start+2] == b"\x21\1"
    assert image[start+4:start+17] == bytes([1, 15, 17, 2, 1, 1, 14, 17, 1, 2, 1, 15, 0])
    assert int.from_bytes(image[attr+4:attr+8], "little") == 96 and attr+96 < rec+510
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / "source.img"
        path.write_bytes(image)
        bitmap = tool("ntfscluster", "-I", 6, path).decode()
        lcn, = re.findall(r"^\s+0\s+(\d+)\s+\d+\s*$", bitmap, re.M)
    table = int(lcn)*cluster
    # A synthetic edit moves the second input cluster of the middle unit
    # away, then uses a negative LCN delta to return for the final unit.
    moved = base+21
    assert not image[table+moved//8] & (1 << (moved % 8))
    changed = bytearray(image)
    a, b = cluster*(base+2), cluster*moved
    changed[b:b+cluster] = image[a:a+cluster]
    changed[a:a+cluster] = bytes(cluster)
    changed[start+6:start+20] = bytes([17, 1, 1, 17, 1, 20, 1, 14, 17, 1, 238, 1, 15, 0])
    item, = check(exe, bytes(changed), [full])
    assert [(s["physical"], s["length"]) for s in item["content"][1]["decoding"]["inputs"]] == [
        (cluster*(base+1), cluster), (b, cluster)]
    # Check historical physical allocation with a split middle unit.
    # Only four actual input clusters, not the logical 138916 bytes.
    from allocation import inspect
    alloc = inspect(exe, changed, "ntfs", base*cluster, 22*cluster, "--allocation-history")
    claimed = sorted((e["offset"]-base*cluster, e["length"]) for e in alloc["evidence"]
                     if e["kind"] == "claim")
    assert claimed == [(0, cluster), (cluster, cluster), (3*cluster, cluster), (21*cluster, cluster)], claimed
    assert sum(n for _, n in claimed) == 4*cluster
    print("IX02 NTFS compressed release, four physical clusters including the moved input verified", flush=True)
    # The stored bytes no longer determine the original after reuse.
    used = bytearray(changed)
    used[table + moved//8] |= 1 << (moved % 8)
    for payload, opts in ((bytes(used), []), (bytes(changed), ["--gap", f"{b+17}:1"])):
        item, = check(exe, payload, [first, tail], "--allow-partial", *opts, partial=True)
        assert [(p["offset"], p["length"]) for p in item["content"]
                if p["state"] == "missing"] == [(unit, unit)]
        check(exe, payload, [], *opts, partial=True)
    # A valid data length shorter than the file must not leak stale bytes.
    valid = unit+131
    altered = bytearray(image)
    altered[attr+56:attr+64] = valid.to_bytes(8, "little")
    item, = check(exe, bytes(altered), [full[:valid]+bytes(len(full)-valid)])
    assert item["content"][-1]["reason"] == "beyond initialized data"
    # A malformed LZNT1 header affects only the corresponding frame.
    altered = bytearray(image)
    altered[cluster*(base+1)+1] ^= 0x10
    item, = check(exe, bytes(altered), [first, tail], "--allow-partial", partial=True)
    assert item["content"][1]["state"] == "missing"
    # Exponent, allocated size, compressed length, flags, and impossible alias.
    for delta, value in ((34, 3), (40, 1), (64, 1), (12, 2), (13, 64), (72+8, 0)):
        altered = bytearray(image)
        altered[attr + delta] = value
        assert not check(exe, bytes(altered), [], partial=True)
    print("NTFS LZNT1 138916-byte kernel unlink, split clusters, reuse, gap, initialized bound, "
          "corrupt header and six invalid attributes passed", flush=True)


def mounted(exe):
    image = kernel_image("ntfs")
    large = b"DRE-kernel-data\n" * 8192 + b"EndOfRecord"
    deleted = [large, b"", b"abc"]
    c = check(exe, image, deleted)
    assert all(x["file"]["status"] == "deleted" for x in c)
    assert all(not link["proven"] for x in c for link in x["file"].get("links", []))
    check(exe, image, [], "--directory", "project")
    live = check(exe, image, [b"live"], "--include-live", "--directory", "project")
    active = next(x for x in live if x["file"]["status"] == "live")
    assert {item["path"] for item in active["file"]["links"]} == {"project/alive", "project/active-link"}
    mft, cluster, record = layout(image)
    # The ordinary synthetic volume has one contiguous MFT run. Locate control
    # metadata with ntfscluster, independent from the code under test.
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / "source.img"
        path.write_bytes(image)
        bitmap = tool("ntfscluster", "-I", 6, path).decode()
        lines = re.findall(r"^\s+0\s+(\d+)\s+\d+\s*$", bitmap, re.M)
        assert len(lines) == 1
        lcn = int(lines[0])
    off = image.index(large)
    assert off % cluster == 0
    altered = bytearray(image)
    second = off // cluster + 1
    altered[lcn * cluster + second // 8] |= 1 << (second % 8)
    check(exe, bytes(altered), [large[:cluster], large[2 * cluster:], b"", b"abc"],
          "--allow-partial", partial=True)
    parent = int(active["file"]["links"][0]["parent"].split("-")[0])
    changed = bytearray(image)
    changed[mft + parent * record + 16] ^= 1
    check(exe, bytes(changed), [], "--include-live", "--directory", "project")
    # Damage one record trailer. Other independent records stay readable.
    big = next(x for x in c if x["readable"] == len(large))
    rec = int(big["file"]["key"]["object"])
    broken = bytearray(image)
    broken[mft + rec * record + 510] ^= 1
    check(exe, bytes(broken), [b"", b"abc"], partial=True)
    check(exe, b"_" * 513 + image, deleted, "--read", f"513:{len(image)}")
    print("Linux NTFS3 unlink, hard links, reuse, sequence and torn record passed", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Run on the designated lab with assertions enabled")
    binary = Path(sys.argv[1]).resolve()
    bitmap_gaps(binary)
    for sector in (512, 4096):
        flat(binary, sector)
    for cluster in (512, 1024, 2048, 4096):
        compressed(binary, cluster)
    if os.getenv("DRE_PRIVATE_MOUNT") == "1":
        mounted(binary)
        compressed_unlink(binary)

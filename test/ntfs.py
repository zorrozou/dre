"""Independent NTFS CLI oracle for generated regular images."""
from pathlib import Path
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
    for sector in (512, 4096):
        flat(binary, sector)
    if os.getenv("DRE_PRIVATE_MOUNT") == "1":
        mounted(binary)

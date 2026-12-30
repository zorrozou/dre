"""ET07f. Linux-generated fragmented GZIP, recorded before deletion."""
from pathlib import Path
from tempfile import TemporaryDirectory
import gzip
import json
import os
import re
import subprocess
import sys

from acceptance import digest, run_job
from ext4 import tool
from prior_gzip import LEAVES, TREE, check
from xfsdevices import require_lab


WIDTH = 4096


def make(form="gzip"):
    assert form in ("gzip", "zip")
    generator = Path(__file__).with_name("create-prior-tree.sh")
    p = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                        "/bin/bash", "-s", "--", form], input=generator.read_bytes(),
                       capture_output=True, timeout=180)
    assert p.returncode == 0, p.stderr[-650:]
    header, data = p.stdout.split(b"\n", 1)
    info = json.loads(header)
    assert len(data) == 128 << 20
    before, after = data[:64 << 20], data[64 << 20:]
    blocks = info["locations"]
    assert len(blocks) == len(set(blocks)) == 1536
    assert before != after and all(before[p:p+WIDTH] == after[p:p+WIDTH] for p in blocks)
    member = b"".join(before[p:p+WIDTH] for p in blocks)[:info["length"]]
    assert digest(member) == info["sha256"] and member not in data
    if form == "gzip":
        decoded = gzip.decompress(member)
        assert len(decoded) == 6448056 and decoded.startswith(b"inventory check\n"*10000)
    with TemporaryDirectory() as area:
        path = Path(area)/"copy"
        path.write_bytes(before)
        path.chmod(0o400)
        rows = tool("debugfs", "-R", "dump_extents /lost", path).decode().splitlines()[1:]
        assert path.read_bytes() == before
    index, leaves, physical = [], [], []
    for line in rows:
        level, depth, pos, entries, start, end, at, *rest = map(int, re.findall(r"\d+", line))
        if level < depth:
            (leaves if level+1 == depth else index).append(at*WIDTH)
        else:
            assert start == end == len(physical) and rest == [at, 1]
            physical.append(at*WIDTH)
    assert blocks == physical and index and len(leaves) > 1
    assert len(set(blocks+leaves+index)) == len(blocks+leaves+index)
    # Discard every byte except independently located leaves and payload.
    # Neither the inode nor the journal can help the third observation.
    orphan = bytearray(len(before))
    for p in leaves+blocks:
        orphan[p:p+WIDTH] = before[p:p+WIDTH]
    assert not any(any(orphan[p:p+WIDTH]) for p in index)
    assert member not in orphan
    return before, after, orphan, member, blocks, leaves


def run(exe, img, mode, member, locs, lead=0, gaps=(), expect=True, *, evidence="GZIP member"):
    data = bytes(lead)+img
    flags = [*mode, "--prior-block-size", WIDTH, "--read", f"{lead}:{len(img)}"]
    for pos in gaps:
        flags += ["--gap", f"{lead+pos}:1"]
    with TemporaryDirectory() as t:
        root = Path(t)
        summary, hits, items = run_job(exe, root, data, flags)
        if not expect:
            assert not hits and not items and not summary["written"]
            return
        assert summary["status"] == "completed", summary
        item, = items
        hit, = hits
        assert item["verified"] and item["sha256"] == digest(member)
        output = root/"out"/("job-"+summary["job_id"])/item["file"]
        assert not output.is_symlink() and output.read_bytes() == member
        assert hit["file"]["status"] == "historical" and not hit["file"].get("links")
        assert hit["provenance"] == hit["version"] == "unknown"
        assert [x["physical"] for x in hit["content"]] == [p+lead for p in locs]
        for i, part in enumerate(hit["content"]):
            assert part["state"] == "data" and part["offset"] == i*WIDTH
            assert part["length"] == min(WIDTH, len(member)-i*WIDTH)
        assert any(x["check"] == evidence and x["result"] == "passed" for x in hit["evidence"])
        return hit


def main(exe):
    before, after, orphan, member, blocks, leaves = make()
    for name, view in (("written", before), ("deleted", after)):
        run(exe, view, TREE, member, blocks)
        check(exe, view, ["--driver", "gzip"], [])
        check(exe, view, ["--driver", "ext4", "--method", "raw-tree", "--prior-block-size", WIDTH], [])
        print("ET07f tree", name, len(blocks), len(member), flush=True)
    check(exe, orphan, [*TREE, "--prior-block-size", WIDTH], [])
    check(exe, orphan, ["--driver", "gzip"], [])
    for base in (0, 351):
        candidate = run(exe, orphan, LEAVES, member, blocks, lead=base)
        pages = " ".join(p["reason"] for p in candidate["evidence"] if p["check"] == "prior extent pages")
        assert all(f"{pos}/0/{digest(orphan[pos:pos+WIDTH])}" in pages for pos in leaves)
        assert any(e["check"] == "prior leaf chains" for e in candidate["evidence"])
        print("ET07f orphan", base, len(leaves), len(blocks), len(member), flush=True)
    for pos in (leaves[0], leaves[len(leaves)//2], leaves[-1], blocks[0]+1,
                blocks[700]+3, blocks[-1]+(len(member)-1) % WIDTH):
        run(exe, orphan, LEAVES, member, blocks, lead=351, gaps=(pos,), expect=False)
    for pos in (blocks[13]+3, blocks[-1]+(len(member)-1) % WIDTH):
        changed = bytearray(orphan)
        changed[pos] ^= 1
        run(exe, changed, LEAVES, member, blocks, expect=False)
    print("ET07f withheld", 6, 2, flush=True)


if __name__ == "__main__":
    require_lab()
    assert os.environ.get("DRE_PRIVATE_MOUNT") == "1"
    main(Path(sys.argv[1]).resolve(strict=True))

"""ET08o. Explicitly select one complete inode from a bounded fragment."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from detached_inode import digest
from extmeta import block_size, inode, u16, u32
from inode_map import ATTR, MAP, LIVE, make, on_disk
from inode_pointers import CASES, snapshot
from raw_inode import CLASSIC, raw
from xfsdevices import require_lab

START = "--window-start"
SIZE = "--inode-size"
OFFSET = "--byte-offset"
NUMBER = "--inode"
TABLE = "--inode-table-block"
BLOCK = "--block-size"
PER = "--inodes-per-group"
GROUP = "--group"
PIN = "--sample-sha256"


def reference(path, number, args, claim, record):
    old = os.getenv("DRE_INODE_REFERENCE")
    if not old:
        return
    found = json.loads(subprocess.check_output(
        [sys.executable, "-B", old, path, str(number), *args, "--json"], timeout=15))
    loc = found["source"]
    assert loc["byte_offset"] == claim["byte_offset"] and loc["inode_size"] == claim["inode_size"]
    assert loc["location_source"] == claim["origin"] and loc["geometry_evidence"] == "unverified"
    if "table" in claim:
        assert loc["group"] == claim["group"] and loc["index_in_group"] == claim["index"]
    assert bytes.fromhex(found["raw_hex"]) == record
    print("window reference", claim["origin"], flush=True)


def inspect(exe, path, image, number, prefix, classic):
    offset = inode(image, number)
    block, size, per = block_size(image), u16(image, 1112), u32(image, 1064)
    group, index = divmod(number-1, per)
    table, tail = divmod(offset-index*size, block)
    assert not tail
    data = image[offset:offset+size]
    start = offset-prefix
    chunk = image[start:offset+size+77]
    opts = [LIVE, ATTR, MAP]
    if classic:
        opts.append(CLASSIC)
    expected = raw(exe, data, *opts)
    for by_table in (False, True):
        spec = [SIZE, str(size)]
        pos = dict(origin="manual_byte_offset", byte_offset=offset, relative=prefix, inode_size=size)
        if by_table:
            spec += [BLOCK, str(block), TABLE, str(table), PER, str(per), GROUP, str(group)]
            pos.update(origin="manual_inode_table", group=group, index=index,
                       table=dict(number=number, block_size=block, inodes_per_group=per,
                                  first_block=table, expected_group=group))
        else:
            spec += [OFFSET, str(offset)]
        reference(path, number, spec, pos, data)
        if by_table:
            spec += [NUMBER, str(number)]
        result = raw(exe, chunk, *opts, START, str(start), PIN, digest(chunk), *spec)
        assert result == dict(format="ext4-record-window/1", geometry="unverified", position=pos,
                              window_start=start, window_bytes=len(chunk), window_sha256=digest(chunk),
                              record=expected)
    return size


def bounds(exe, record):
    span = 1 << 20
    size = len(record)
    high = (1 << 63)-1
    for start, prefix, tail in ((0, 0, span-size), (5901, span-size, 0), (high-size, 0, 0)):
        block = b"Q"*prefix+record+b"W"*tail
        opts = [LIVE, START, str(start), OFFSET, str(start+prefix), SIZE, str(size)]
        observed = raw(exe, block, *opts)
        assert observed["position"]["relative"] == prefix
        assert observed["record"]["record_sha256"] == digest(record)
        raw(exe, block+b"x", *opts, fail=True)
    left = 127
    selected = [LIVE, START, str(left), OFFSET, "128", SIZE, str(size)]
    chunk = b"Q"+record+b"Z"
    original = raw(exe, chunk, *selected)
    for data in (b"W"+chunk[1:], chunk[:-1]+b"X"):
        later = raw(exe, data, *selected)
        assert later["record"] == original["record"] and later["window_sha256"] != original["window_sha256"]
        raw(exe, data, *selected, PIN, digest(chunk), fail=True)
    base = [LIVE, START, "0", SIZE, str(size)]
    table = [NUMBER, "19", TABLE, "1", PER, "16", BLOCK, "4096"]
    index = 4096+2*size
    data = bytes(index)+record
    by_table = raw(exe, data, *base, *table)
    assert by_table["record"] == original["record"]
    assert by_table["position"]["group"] == 1 and by_table["position"]["index"] == 2
    variants = [
        (chunk, [*base]), (chunk, [*base, OFFSET, "-1"]), (chunk, [*base, OFFSET, "3"]),
        (chunk, [LIVE, START, "0", OFFSET, "1"]), (chunk, [LIVE, SIZE, str(size), OFFSET, "1"]),
        (chunk, [LIVE, START, "2", SIZE, str(size), OFFSET, "1"]),
        (chunk, [LIVE, START, "0", SIZE, "193", OFFSET, "1"]),
        (chunk, [LIVE, START, str(high-size+1), SIZE, str(size), OFFSET, str(high-size+1)]),
        (chunk, [*base, OFFSET, "1", OFFSET, "1"]),
        (chunk, [*base, OFFSET, "1", GROUP, "1"]),
        (chunk, [*base, OFFSET, "1", NUMBER, "19"]),
        (data, [*base, *table, OFFSET, str(index)]), (data, [*base, *table, GROUP, "0"]),
        (data, [*base, *table, GROUP, "1", GROUP, "1"]), (data[:-1], [*base, *table]),
    ]
    for i, value in enumerate(("4294967296", str(high), "17", "1000")):
        changed = list(table)
        changed[2*i+1] = value
        variants.append((data, [*base, *changed]))
        variants.append((data, [*base, *table[:2*i], *table[2*i+2:]]))
    for sample, args in variants:
        raw(exe, sample, *args, fail=True)
    print("ET08o edges", 3, 2, 1, len(variants)+5, flush=True)


def volume(exe, data, ids, classic=False):
    total = 0
    with TemporaryDirectory() as td:
        path = Path(td)/"image"
        if os.getenv("DRE_INODE_REFERENCE"):
            path.write_bytes(data)
            path.chmod(0o400)
        for i, n in enumerate(ids):
            total += inspect(exe, path, data, n, (0, 1, 513)[i%3], classic)
        if path.exists():
            assert path.read_bytes() == data
    return total


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    if len(sys.argv) > 2:
        old = Path(sys.argv[2]).resolve(strict=True)
        p = subprocess.run([old, "ext4-record", "--raw-linux", LIVE, START, "0"],
                           input=b"", capture_output=True, timeout=10)
        assert p.returncode and b"window-start" in p.stderr and not p.stdout
        print("window prior entry unavailable", flush=True)
    for kind in ("small", "legacy", "inline", "inline-large"):
        size = 0
        for block in (1024, 2048, 4096):
            image, truth = (make if kind.startswith("inline") else on_disk)(block, kind)
            nums = sorted({int(i) for i, _, _ in truth})
            ids = [nums[0], nums[len(nums)//2], nums[-1]]
            size += volume(exe, image, ids)
            if block == 1024 and kind == "small":
                off = inode(image, ids[-1])
                bounds(exe, image[off:off+u16(image, 1112)])
        print("ET08o volume", kind, 9, size, flush=True)
    size = 0
    for kind in CASES:
        data, ids = snapshot(kind+"-linked")
        for source in (data[:64 << 20], data[64 << 20:]):
            size += volume(exe, source, [ids["large"]], True)
    print("ET08o classic", 18, size, flush=True)

"""ET08s. Check the entire active HTree before trusting a directory filter."""
from hashlib import sha256
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from directory import changed, exercise, identity, make
from extmeta import crc, fix_inode, inode, inode_seed, put16, put32, u16, u32
from index_root import CHECK, FILTER, LIVE, index_roundtrip, root_position, selected, sign_root
from selectfiles import Job
from xfsdevices import require_lab


def physical(image, number, size, indexes):
    with TemporaryDirectory() as td:
        src = Path(td)/"copy"
        src.write_bytes(image)
        src.chmod(0o400)
        blocks = [int(subprocess.check_output(["debugfs", "-R", f"bmap <{number}> {i}", src],
                                              stderr=subprocess.DEVNULL, timeout=15))*size
                  for i in indexes]
        assert all(0 < b <= len(image)-size for b in blocks)
        assert len(set(blocks)) == len(blocks) and src.read_bytes() == image
        return blocks


def sign_node(data, at, size, number):
    p = data[at:at+size]
    end = 8+8*u16(p, 10)
    assert end <= size-8
    put32(data, at+size-4, crc(p[:end]+p[-8:-4]+bytes(4), inode_seed(data, number)))


def samples(raw, size, number, root, nodes, pages):
    first, second = nodes[:2]
    for pos in (first, second):
        yield changed(raw, pos+size-1)
    # Re-sign each structural error. Inspect both an early and a late
    # branch. The first entry inherits the lower bound of its parent.
    for pos, offset, value in (
            (first, 0, 1), (first, 4, size-4), (first, 4, size | 1 << 24),
            (first, 12, 0), (first, 12, pages), (first, 12, 0x10000001),
            (first, 12, u32(raw, root+36)), (first, 12, u32(raw, root+44)),
            (first, 12, u32(raw, first+20)), (second, 12, u32(raw, first+12)),
            (first, 16, u32(raw, first+24)+2), (second, 16, 0),
            (first, 8+8*(u16(raw, first+10)-1), u32(raw, root+40)+2)):
        data = bytearray(raw)
        put32(data, pos+offset, value)
        sign_node(data, pos, size, number)
        yield data
    for offset, value in ((8, u16(raw, second+8)-1), (10, 0), (10, u16(raw, second+10)-1)):
        data = bytearray(raw)
        put16(data, second+offset, value)
        sign_node(data, second, size, number)
        yield data
    for depth in (0, 2):
        data = bytearray(raw)
        data[root+30] = depth
        sign_root(data, root, size, number)
        yield data


def aliased(raw, size, number, root, pages):
    # Linux can spill these extents to an external mapping block. Find
    # its actual rightmost extent and re-sign the mapping we changed.
    base = inode(raw, number)+40
    pos = base
    seed = inode_seed(raw, number)
    for depth in range(u16(raw, base+6), -1, -1):
        count, limit = u16(raw, pos+2), u16(raw, pos+4)
        assert u16(raw, pos) == 0xf30a and 0 < count <= limit and u16(raw, pos+6) == depth
        end = pos+12+12*limit
        if pos != base:
            assert crc(raw[pos:end], seed) == u32(raw, end)
        last = pos+12*count
        if depth:
            pos = (u32(raw, last+4)+(u16(raw, last+8) << 32))*size
    length = u16(raw, last+4)
    assert u32(raw, last)+length == pages and 0 < length < 32768
    data = bytearray(raw)
    if count < limit or length == 1:
        if length > 1:
            put16(data, last+4, length-1)
            put16(data, pos+2, count+1)
            last += 12
        put32(data, last, pages-1)
        put16(data, last+4, 1)
        put16(data, last+6, 0)
        put32(data, last+8, root//size)
    else:
        # Two existing extents suffice even when the table is full.
        short, long = sorted((last-12, last), key=lambda a: u16(raw, a+4))
        data[short+6:short+12] = raw[long+6:long+12]
    if pos == base:
        fix_inode(data, number)
    else:
        put32(data, end, crc(data[pos:end], seed))
    return data


def salvage(exe, image, target, outside, *extra):
    with TemporaryDirectory() as td:
        j = Job(exe, Path(td), "ext4", bytes(image))
        report, _ = j.run(LIVE, *extra, "--list-only", "--save-index")
        assert report["summary"]["status"] == "partial"
        files = {c["file"]["key"]["object"]: c["file"] for c in report["candidates"]}
        assert not any(link["proven"] for link in files[target].get("links", []))
        assert any(link["proven"] and link["path"] == "other.bin" for link in files[outside]["links"])
        opts = LIVE, *extra, "--from-index", report["summary"]["index_id"]
        empty, output = j.run(*opts, *FILTER)
        assert not output and empty["summary"]["reused_index"] == opts[-1]
        for obj, body in ((target, CHECK), (outside, b"outside")):
            doc, output = j.run(*opts, "--object", obj)
            assert output == [body]
            receipt, = doc["receipts"]
            assert receipt["verified"] and receipt["sha256"] == sha256(body).hexdigest()
        assert (j.root/"source").read_bytes() == image


def check(exe, previous, size):
    raw, truth = make(size, "parent-nodes")
    expected = truth | {("11", "2", b"lost+found")}
    args = "--max-candidates", "32768"
    doc, _ = exercise(exe, raw, *args, retry=True)
    assert doc["status"] == "completed" and identity(doc) == expected
    root, number = root_position(doc)
    target, = [no for no, _, name in truth if name == b"keep-0143.bin"]
    outside, = [no for no, _, name in truth if name == b"other.bin"]
    pages = u32(raw, inode(raw, number)+4)//size
    assert raw[root+30] == 1 and u16(raw, root+34) >= 2
    indexes = [u32(raw, root+36+8*i) for i in range(u16(raw, root+34))]
    check_root, *nodes = physical(raw, number, size, [0]+indexes)
    assert check_root == root
    assert all(u16(raw, pos+10) > 2 for pos in nodes[:2])
    leaves = {p["offset"] for p in doc["pages"] if p["owner"] == str(number) and p["kind"] == "leaf"}
    assert len(leaves) == pages-1-len(nodes) and not leaves.intersection(nodes)
    row, = [item for item in doc["entries"] if item["object"] == target]
    wanted = doc["pages"][row["page"]]["offset"]
    assert wanted in leaves
    selected(exe, raw, True)
    index_roundtrip(exe, previous, raw)
    gap = "--gap", f"{nodes[-1]+16}:1"
    if previous:
        selected(previous, changed(raw, nodes[-1]+size-1), True)
        selected(previous, raw, True, *gap)
        print("prior accepted node faults", size, 2, flush=True)
    for i, bad in enumerate(samples(raw, size, number, root, nodes, pages), 1):
        selected(exe, bad, False)
    overlap = aliased(raw, size, number, root, pages)
    selected(exe, overlap, False)
    mapped, _ = exercise(exe, overlap, *args)
    assert any("overlapping indexed directory blocks" in r["reason"] for r in mapped["issues"])
    selected(exe, raw, False, *gap)
    reduced, _ = exercise(exe, raw, *args, *gap, retry=True)
    assert reduced["status"] == "partial" and any("incomplete directory index" in v["reason"]
                                                  for v in reduced["issues"])
    assert identity(reduced) == {x for x in expected if x[1] != str(number)}
    salvage(exe, raw, target, outside, *gap)
    # Only a missing leaf loses its own links. Neither state may change
    # the visibility of an unrelated inode outside the damaged subtree.
    other = min(leaves-{wanted})
    selected(exe, raw, True, "--gap", f"{other}:1")
    lost = "--gap", f"{wanted}:1"
    leaf_doc, _ = exercise(exe, raw, *args, *lost)
    missing = {(v["object"], str(number), bytes.fromhex(v["name_hex"]))
               for v in doc["entries"] if v["page"] == row["page"]}
    assert leaf_doc["status"] == "partial" and identity(leaf_doc) == expected-missing
    with TemporaryDirectory() as td:
        j = Job(exe, Path(td), "ext4", raw)
        report, output = j.run(LIVE, *FILTER, *lost)
        assert not output
        active = {link["path"] for obj in report["candidates"] for link in obj["file"].get("links", [])
                  if link["proven"]}
        assert any(x.startswith("archive/") for x in active)
        assert "archive/keep-0143.bin" not in active and (j.root/"source").read_bytes() == raw
    print("ET08s nodes", size, len(expected), i+2, 2, 2, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    for block in (1024, 2048, 4096):
        check(exe, prior, block)

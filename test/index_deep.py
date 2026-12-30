"""ET08t. A real two-level large_dir tree, identity, gaps and saved selection."""
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from directory import changed, exercise, make
from extmeta import fix_super, inode, put32, u16, u32
from index_nodes import aliased, physical, sign_node
from index_root import CHECK, DIGEST, FILTER, LIVE, root_position, selected
from selectfiles import Job
from xfsdevices import require_lab


def padding(image, doc, owner, truth):
    # Count records within another entry's padding independently. They can
    # duplicate a current name after a leaf split, never a second file.
    hits = []
    for p in doc["pages"]:
        if p["owner"] != str(owner) or p["kind"] != "leaf":
            continue
        off, end = p["offset"], p["offset"]+1024-12
        while off < end:
            n = u16(image, off+4)
            assert n >= 8+image[off+6] and n % 4 == 0 and off+n <= end
            for loc in range(off+((11+image[off+6]) & ~3), off+n-7, 4):
                no, length, width = u32(image, loc), u16(image, loc+4), image[loc+6]
                if no and width and 8+width <= length <= off+n-loc and length % 4 == 0 and image[loc+7] == 1:
                    name = image[loc+8:loc+8+width]
                    if (str(no), str(owner), name) in truth:
                        hits.append((str(no), str(owner), b"archive/"+name))
            off += n
    return hits


def inventory(exe, image, truth, slack):
    with TemporaryDirectory() as td:
        j = Job(exe, Path(td), "ext4", image)
        report, _ = j.run(LIVE, "--list-only", "--save-index")
        key = report["summary"]["index_id"]
        active = [(item["file"]["key"]["object"], link["parent"], link["path"].encode())
                  for item in report["candidates"] for link in item["file"].get("links", [])
                  if link["proven"]]
        expected = {(n, p, name if p == "2" else b"archive/"+name)
                    for n, p, name in truth if name != b"archive"}
        assert set(active) == expected and len(active) == len(expected), (len(active), len(expected))
        hints = [(item["file"]["key"]["object"], link["parent"], link["path"].encode())
                 for item in report["candidates"] for link in item["file"].get("links", [])
                 if not link["proven"]]
        assert not hints and all(item in expected for item in slack)
        assert report["summary"]["status"] == "completed"
        result, data = j.run(LIVE, "--from-index", key, *FILTER)
        assert data == [CHECK] and result["summary"]["reused_index"] == key
        r, = result["receipts"]
        assert r["verified"] and r["sha256"] == DIGEST
        assert (j.root/"source").read_bytes() == image
        print("ET08t names", len(expected), len({n for n, _, _ in expected}), len(data[0]), flush=True)


def check(exe):
    size = 1024
    image, truth = make(size, "parent-deep")
    assert u32(image, 1024+96) & 0x4000
    args = ("--max-candidates", "32768")
    # Without live entries the page inventory fits its separate budget.
    doc, _ = exercise(exe, image, *args, retry=True, live=False)
    root, owner = root_position(doc)
    pages = u32(image, inode(image, owner)+4)//size
    assert image[root+30] == 2 and doc["status"] == "completed"
    slack = padding(image, doc, owner, truth)
    assert doc["suppressed_names"] == len(truth)+1+len(slack) and not doc.get("entries")
    stripes, _ = exercise(exe, image, *args, live=False, members=True)
    assert stripes == doc
    top = [u32(image, root+36+8*i) for i in range(u16(image, root+34))]
    assert len(top) >= 2
    start, *upper = physical(image, owner, size, [0]+top)
    assert start == root
    mid = [u32(image, p+12+8*i) for p in upper for i in range(u16(image, p+10))]
    assert len(mid) > u16(image, root+32) and not set(mid).intersection(top)
    branch = physical(image, owner, size, [mid[0], mid[-1]])
    leaves = {p["offset"] for p in doc["pages"] if p["owner"] == str(owner) and p["kind"] == "leaf"}
    assert len(leaves)+len(upper)+len(mid)+1 == pages
    assert not leaves.intersection(upper+branch)
    print("large directory", len(upper), len(mid), len(leaves), "padding", len(slack), flush=True)
    inventory(exe, image, truth, slack)
    selected(exe, image, True)
    for loc in (upper[0], upper[-1], *branch):
        selected(exe, changed(image, loc+size-1), False)
        selected(exe, image, False, "--gap", f"{loc+16}:1")
    for where, alternate in ((upper[-1], mid[0]), (branch[-1], top[0]),
                             (branch[-1], u32(image, branch[0]+12))):
        data = bytearray(image)
        put32(data, where+12, alternate)
        sign_node(data, where, size, owner)
        selected(exe, data, False)
    data = bytearray(image)
    put32(data, 1024+96, u32(data, 1024+96) & ~0x4000)
    fix_super(data)
    selected(exe, data, False)
    data = aliased(image, size, owner, root, pages)
    selected(exe, data, False)
    reduced, _ = exercise(exe, data, *args, live=False)
    assert reduced["status"] == "partial"
    assert any("overlapping indexed directory blocks" in i["reason"] for i in reduced["issues"])
    print("ET08t depth", size, 2, 4, 4, 3, 1, 1, flush=True)


if __name__ == "__main__":
    require_lab()
    check(Path(sys.argv[1]).resolve())

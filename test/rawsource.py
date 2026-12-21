"""Create a new, ordinary ext4 image and independent mapping transcript."""
import re

from ext4 import tool
from lucene import make


def make_sparse(root, count=1536, block=4096, tail=117):
    image = root/"prior"
    original = root/"source"
    with image.open("xb") as output:
        output.truncate(48 << 20)
    tool("mkfs.ext4", "-q", "-F", "-b", block, image)
    parts = [b"A"*(block-27)]
    for i in range(1, count):
        parts.extend((bytes(block), bytes([i%249+1])*(block if i+1 < count else block-tail)))
    body = make(b"BlockTreeTermsDict", 9, b"".join(parts))
    original.write_bytes(body)
    tool("debugfs", "-w", "-R", f"write {original} /lost", image)
    check = root/"readback"
    tool("debugfs", "-R", f"dump /lost {check}", image)
    assert check.read_bytes() == body
    rows = tool("debugfs", "-R", "dump_extents /lost", image).decode().splitlines()[1:]
    nodes, extents = [], []
    for line in rows:
        level, depth, nth, entries, start, end, physical, *rest = map(int, re.findall(r"\d+", line))
        if level != depth:
            nodes.append((physical, depth-level-1, start, end))
        else:
            assert start == end and start == 2*len(extents) and rest == [physical, 1]
            extents.append(physical)
    assert len(extents) == count and len(nodes) >= 1
    disk = image.read_bytes()
    assert body not in disk
    assert len(set([a[0] for a in nodes]+extents)) == len(nodes)+len(extents)
    recovered = bytearray()
    for i, location in enumerate(extents):
        if i:
            recovered += bytes(block)
        recovered += disk[location*block:(location+1)*block]
    assert recovered[:len(body)] == body
    return disk, body, nodes, extents

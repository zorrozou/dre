"""ET08v. Count checked source bytes and exercise a much shorter journal."""
from pathlib import Path
import sys

from directory import make, exercise, identity
from directoryhistory import HISTORY
from dirsequence import releases
from extmeta import u32
from historical import physical_pages
from index_branches import LIMIT, positions, verify
from index_root import root_position
from xfsdevices import require_lab


def measure(exe, previous, size):
    raw, truth = make(size, "parent-node-history")
    counts = []
    doc, _ = exercise(exe, raw, HISTORY, *LIMIT, measurements=counts)
    assert doc["status"] == "completed" and identity(doc) == truth | {("11", "2", b"lost+found")}
    blocks, nodes, _, _, _ = verify(raw, size, doc, {n for _, _, n in truth if n.startswith(b"removed-")})
    if previous:
        old, _ = exercise(previous, raw, HISTORY, *LIMIT, measurements=counts)
        assert old == doc
        print("paired bytes", size, len(blocks), counts[1], counts[0], counts[1]-counts[0], flush=True)
        first, step = u32(raw, 1024+20), u32(raw, 1024+32)
        groups = [(b-first)//step for b in blocks]
        hits = sum(a == b for a, b in zip(groups, groups[1:]))
        # A checked historical map and its descriptor for each of three
        # orders. Verify the reduction independently of the final total.
        assert hits > 0 and counts[1]-counts[0] == hits*6*size
    print("ET08v complete", size, len(identity(doc)), len(nodes), len(releases(doc)), flush=True)


def limited(exe, previous):
    raw, truth = make(4096, "parent-history-wrapped")
    log = physical_pages(raw)
    assert len(log) == 1024
    base, _ = exercise(exe, raw, *LIMIT)
    where, owner = root_position(base)
    pages = positions(raw, 4096, owner)
    assert where == pages[0]*4096 and len(pages) > 512
    expected = {x for x in truth if not x[2].startswith(b"removed-")} | {("11", "2", b"lost+found")}
    assert base["status"] == "completed" and identity(base) == expected
    result, _ = exercise(exe, raw, HISTORY, *LIMIT, retry=True)
    assert result["status"] == "partial" and result.get("issues")
    assert not releases(result) and identity(result) == expected
    if previous:
        before, _ = exercise(previous, raw, HISTORY, *LIMIT)
        assert result == before
    print("ET08v incomplete", len(log), len(expected), len(releases(result)), flush=True)


if __name__ == "__main__":
    require_lab()
    program = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    for s in (1024, 2048, 4096):
        measure(program, prior, s)
    limited(program, prior)

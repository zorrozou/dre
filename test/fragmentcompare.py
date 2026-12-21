"""Score known non-hole bytes separately from EOF slack and unknown gaps."""
import json
import os
from pathlib import Path
import stat
import sys

from acceptance import digest
from fragments import ALL, PARTS, ask, expected_parts
from historical import BLOCK, original


def score(exe, root, case):
    data = original(case)
    base = root/("pages-"+case)
    expected = json.loads((base/"truth.json").read_text())
    image = (base/"image").read_bytes()
    assert digest(image) == expected["image"]
    assert digest(data) == expected["truth"]["former"]["digest"]
    old = base/"old-aggressive"
    inventory = json.loads((old/"inventory.json").read_text())
    assert inventory["exit"] == 0
    known = expected_parts(case, image)
    old_blocks = set()
    per_leaf = []
    for item in inventory["items"]:
        if item.get("role") != "payload" or item.get("alias"):
            continue
        path = old/"out"/item["name"]
        assert path.resolve().is_relative_to((old/"out").resolve())
        info = path.lstat()
        assert stat.S_ISREG(info.st_mode) and info.st_size <= len(data)+BLOCK
        body = path.read_bytes()
        assert digest(body) == item["digest"]
        found = set()
        for pos in known:
            n = min(BLOCK, len(data)-pos)
            if body[pos:pos+n] == data[pos:pos+n]:
                found.add(pos)
        per_leaf.append(len(found))
        old_blocks.update(found)
    assert sorted(per_leaf) == ([17] if case == "small" else [43, 340])
    s, _, items, parts = ask(exe, image, *PARTS)
    assert len(items) == len(per_leaf) and parts == known
    assert set(known) == old_blocks == set(parts)
    target_bytes = sum(min(BLOCK, len(data)-pos) for pos in known)
    assert all(parts[pos].startswith(data[pos:pos+BLOCK]) for pos in known)
    assert s["written"] == len(known)*BLOCK
    _, progress, _, full = ask(exe, image, *PARTS, *ALL)
    assert full == {0: data} and progress["suppressed_fragments"] == len(items)
    print("ET03", case, "old range counts", sorted(per_leaf), "DRE", len(parts),
          "confirmed data", target_bytes, "unscored tail", s["written"]-target_bytes)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getuid() == 0:
        raise SystemExit("isolated remote lab required")
    for name in ("small", "multi"):
        score(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve(strict=True), name)

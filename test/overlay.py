"""Independent merged-tree oracle and raw ext4 layer failures. Lab only."""
from pathlib import Path
import json
import os
import re
import subprocess
import sys
import tempfile

from acceptance import digest
from ext4 import tool
from storage import storage_job


def images(root):
    recipe = Path(__file__).with_name("create-overlay-image.sh")
    p = root / "disk.img"
    with p.open("xb") as out:
        result = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation",
                                 "private", "/bin/bash", "-s"],
                                input=recipe.read_bytes(), stdout=out, stderr=subprocess.PIPE,
                                timeout=180)
    if result.returncode:
        raise RuntimeError(result.stderr.decode()[-1000:])
    assert p.stat().st_size == 64 << 20
    p.chmod(0o400)
    return p, result.stderr.decode()


def oracle(lines):
    expected, = [json.loads(s[11:]) for s in lines.splitlines() if s.startswith("DRE-MERGED ")]
    assert len(expected) == 9 and expected["cfg/alias"] == expected["cfg/linked"]
    assert not {"cfg/remove", "mask", "tree/old"} & expected.keys()
    return expected


def merged_job(exe, manifest, members, ports, *extra):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        order = root / "layers.json"
        order.write_text(json.dumps(manifest))
        order.chmod(0o400)
        spec = dict(members=[dict(id="order", path=str(order)), *members],
                    target="order", views=[], attachments=ports)
        return storage_job(exe, root, spec, ["--driver", "overlay", "--include-live", *extra])


def check(r, bodies, expected):
    found = {}
    objects = {c["id"]: c for c in r.get("candidates") or []}
    assert len(objects) == len(r.get("candidates") or [])
    for receipt, data in zip(r.get("receipts") or [], bodies, strict=True):
        x = objects[receipt["candidate_id"]]
        assert x["driver"] == "overlay" and x["file"]["status"] == "live"
        assert x["grade"] == "mapped" and not x["file"].get("unresolved")
        for link in x["file"]["links"]:
            if link["visibility"] != "visible":
                continue
            assert link["proven"] and link["layer"] == x["file"]["metadata_layer"]
            assert link["path"] not in found
            found[link["path"]] = digest(data)
    assert found == expected, (found.keys(), expected.keys(), r["filesystems"])
    return {link["path"]: x for x in objects.values() for link in x["file"]["links"]
            if link["visibility"] == "visible"}


def view(exe, img, *extra, hole=None, absent=False):
    mode = dict(format="dre-overlay/1", mode="trusted", layers=[
        dict(id="rw", member="disk", root="upper"), dict(id="base", member="disk", root="base")])
    member = dict(id="backing", path=str(img), role="ext4")
    if hole is not None:
        member["gaps"] = [dict(offset=hole, length=1)]
    members = [member]
    ports = [dict(id="disk", view="backing", role="ext4")]
    if absent:
        mode["layers"][0]["member"] = "other"
        members.append(dict(id="gone", missing_bytes=64 << 20, role="ext4"))
        ports.append(dict(id="other", view="gone", role="ext4"))
    return merged_job(exe, mode, members, ports, *extra)


def verify(exe, p, lines):
    expected = oracle(lines)
    subprocess.run(["go", "test", "-race", "-count=1", "./internal/fs/ext4"],
                   env=dict(os.environ, DRE_OVERLAY_FIXTURE=str(p)), check=True, timeout=90)
    r, bodies = view(exe, p)
    paths = check(r, bodies, expected)
    assert len(bodies) == 8
    assert paths["cfg/alias"]["id"] == paths["cfg/linked"]["id"]
    attr = paths["cfg/mode"]
    assert attr["file"]["metadata_layer"] == "rw" and attr["file"]["data_layer"] == "base"
    assert attr["readable"] == 32771
    assert paths["cfg/replace"]["file"]["data_layer"] == "rw"
    assert all(piece["source_id"] == "backing" for piece in attr["content"])
    hidden = {link["path"] for x in r["candidates"] for link in x["file"]["links"]
              if link["visibility"] == "hidden"}
    assert hidden == {"tree/old", "cfg/replace", "cfg/mode", "cfg/remove", "mask"}, hidden
    assert all(x["disposition"] == "withheld" for x in r["candidates"]
               if x["file"].get("unresolved"))
    for name in ("cfg", "tree"):
        check(*view(exe, p, "--directory", name),
              {k: v for k, v in expected.items() if k.startswith(name+"/")})
    # One unreadable byte in an external xattr block invalidates the upper
    # inventory. That is different from an empty writable layer.
    stat = tool("debugfs", "-R", "stat /upper/cfg/mode", p)
    at = int(re.search(rb"File ACL:\s+(\d+)", stat)[1])
    assert at > 0
    for opts in [dict(hole=at*4096+60), dict(absent=True)]:
        bad, outputs = view(exe, p, "--allow-partial", **opts)
        assert not outputs and bad["filesystems"][0]["status"] == "partial"
        assert bad.get("candidates") and all(c["disposition"] == "withheld" for c in bad["candidates"])
    # Rewrite an isolated copy, preserving the same name and size but
    # changing the backing inode generation with a valid inode checksum.
    altered = p.with_name("reused.img")
    altered.write_bytes(p.read_bytes())
    oldgen = int(re.search(rb"Generation:\s+(\d+)", tool("debugfs", "-R", "stat /base/cfg/mode", p))[1])
    tool("debugfs", "-w", "-R", "sif /base/cfg/mode generation "+str(oldgen ^ 1), altered)
    current = tool("debugfs", "-R", "stat /base/cfg/mode", altered)
    assert int(re.search(rb"Generation:\s+(\d+)", current)[1]) == oldgen ^ 1
    filtered = {k:v for k,v in expected.items() if k != "cfg/mode"}
    changed, items = view(exe, altered, "--allow-partial")
    check(changed, items, filtered)
    assert len(items) == 7
    print("OverlayFS ext4 passed kernel vs offline 9 names, 8 files, 5 hidden, "
          "metacopy 32771, stale origin, opaque, whiteout and missing layer", flush=True)


if __name__ == "__main__":
    if (os.getuid() == 0 or os.environ.get("DRE_REMOTE_LAB") != "1" or
            os.environ.get("DRE_PRIVATE_MOUNT") != "1"):
        raise SystemExit("Requires non-root remote private mount lab")
    with tempfile.TemporaryDirectory() as tmp:
        verify(sys.argv[1], *images(Path(tmp).resolve()))

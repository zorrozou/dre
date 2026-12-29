"""ET09. Independent ext4 allocation truth from e2fsprogs on fresh lab images."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory

from ext4 import CURRENT_EXT4, tool
from extgdt import run
from restart import Job


def inventory(image):
    text = tool("dumpe2fs", image).decode()
    features = re.search(r"^Filesystem features:\s+(.*)$", text, re.M)[1].split()
    refs = {}

    def add(name, blocks):
        refs.setdefault(name, set()).update(blocks)

    for label, a, b in re.findall(
            r"(superblock|Group descriptors|Reserved GDT blocks) at (\d+)(?:-(\d+))?", text):
        add("growth" if label.startswith("Reserved") else "headers", range(int(a), int(b or a)+1))
    for a, b in re.findall(r"Inode table at (\d+)(?:-(\d+))?", text):
        add("tables", range(int(a), int(b or a)+1))
    for row in tool("dumpe2fs", "-g", image).decode().splitlines():
        if row and row[0].isdigit():
            block, inode, table = map(int, row.split(":")[4:])
            add("tables", [block, inode, table])

    def blocks(key):
        return list(map(int, tool("debugfs", "-R", "blocks "+key, image).split()))

    if "resize_inode" in features:
        add("resize", set(blocks("<7>")) - refs.get("growth", set()))
    for role, n in re.findall(
            r"^((?:Journal|Orphan file|User quota|Group quota|Project quota) inode):\s+(\d+)", text, re.M):
        add(role, blocks("<"+n+">"))
    for folder in ("/", "/lost+found", "/docs", "/prior"):
        add("directories", blocks(folder))
    for name, count in (("/docs/ordinary", 14), ("/prior/ordinary", 1)):
        # debugfs blocks includes single-indirect pages on ext2 and ext3.
        # bmap returns the physical block of each logical payload block.
        data = {int(tool("debugfs", "-R", f"bmap {name} {i}", image)) for i in range(count)}
        all_blocks = set(blocks(name))
        assert len(data)==count and 0 not in data and data <= all_blocks
        add("payload", data)
        add("index", all_blocks-data)
    assert len(set().union(*refs.values())) == sum(map(len, refs.values())), "overlapping independent roles"
    for feature, name in (("has_journal", "Journal inode"), ("orphan_file", "Orphan file inode"),
                          ("resize_inode", "growth"), ("quota", "User quota inode")):
        if feature in features:
            assert refs.get(name), (name, sorted(refs))
    return {name: sorted(values) for name, values in refs.items()}


def upgrade(exe, previous, root, name, spec, original, old_version=None):
    current, old = (CURRENT_EXT4, old_version or "15") if name == "ext4" else ("5", "4")
    j = Job(exe, None, root / ("upgrade-" + name), spec, ("--driver", name, "--include-live"))
    plans, indices = {}, {}
    for binary, version in ((previous, old), (exe, current)):
        j.exe = binary
        plan = j.plan("--list-only", "--save-index")
        j.call("run", plan)
        report = j.report(plan)
        assert report["filesystems"][0]["driver"] == dict(name=name, version=version)
        plans[version] = plan
        indices[version] = report["summary"]["index_id"]
    assert indices[old] != indices[current] and plans[old]["id"] != plans[current]["id"]
    for binary, foreign in ((previous, current), (exe, old)):
        j.exe = binary
        j.call("resume", plans[foreign], fail=True)
        j.call("run", j.plan("--from-index", indices[foreign]), fail=True)
        assert not list(j.out.iterdir())
    for binary, own in ((previous, old), (exe, current)):
        j.exe = binary
        p = j.plan("--from-index", indices[own])
        j.call("run", p)
        r = j.report(p)
        assert r["summary"]["reused_index"] == indices[own]
        assert sorted(j.files(p, r)) == sorted(original)
    print("ET09 upgrade", name, old, current, "both directions", len(original), sum(map(len, original)), flush=True)


def check_versions(exe, previous, root, image, body, lower):
    disk = dict(id="data", path=str(image))
    upgrade(exe, previous, root, "ext4", dict(members=[disk], target="data"), [body, lower])
    order = root / "order"
    layers = [dict(id="rw", member="disk", root="docs"), dict(id="base", member="disk", root="prior")]
    raw = json.dumps(dict(format="dre-overlay/1", mode="trusted", layers=layers)).encode()
    order.write_bytes(raw)
    order.chmod(0o400)
    members = [dict(id="order", path=str(order)), dict(disk, role="ext4")]
    spec = dict(members=members, target="order", attachments=[dict(id="disk", view="data", role="ext4")])
    upgrade(exe, previous, root, "overlay", spec, [body])
    assert order.read_bytes() == raw


def journal_gap(exe, root, image, block, expected):
    location = tool("debugfs", "-R", "imap <8>", image).decode()
    row = re.search(r"located at block (\d+), offset (0x[0-9a-fA-F]+)", location)
    pos = int(row[1])*block + int(row[2], 16)
    source = dict(id="data", path=str(image), gaps=[dict(offset=pos, length=1)])
    job = Job(exe, None, root / "unknown", dict(members=[source], target="data"),
              ("--driver", "ext4", "--method", "normal", "--include-live"))
    p = job.plan()
    job.call("run", p)
    report = job.report(p)
    assert sorted(job.files(p, report)) == sorted(expected)
    assert report["summary"]["status"] == "partial"
    assert any(i["check"] == "ext4 system allocation" and i["result"] == "incomplete"
               for i in report["filesystems"][0]["issues"])
    print("ET09 unknown journal reservation, preserved", len(expected), flush=True)


def sample(exe, block, options, kind="ext4"):
    with TemporaryDirectory() as path:
        root = Path(path).resolve()
        image = root / "volume.img"
        src = root / "source"
        (src / "docs").mkdir(parents=True)
        body = hashlib.shake_256(b"ordinary-data").digest(13*block+213)
        (src / "docs" / "ordinary").write_bytes(body)
        lower = b"different earlier body"
        (src / "prior").mkdir()
        (src / "prior" / "ordinary").write_bytes(lower)
        with image.open("xb") as out:
            out.truncate(48 << 20)
        args = ["-O", options] if options else []
        tool("mkfs."+kind, "-q", "-F", "-b", block, "-g", 2048, "-N", 768, "-d", src, *args, image)
        image.chmod(0o400)
        raw = image.read_bytes()
        refs = inventory(image)
        indexes = refs.pop("index")
        if kind in ("ext2", "ext3"):
            assert len(indexes) == 1
        (root / "truth.json").write_text(json.dumps(refs))
        subprocess.run(["go", "test", "-race", "-count=1", "-v", "-run", "^TestSystemBlockInventory$",
                        "./internal/fs/ext4"], env=dict(os.environ, DRE_EXT4_SYSTEM_BLOCKS=str(root)),
                       check=True, timeout=120)
        report, delivered = run(exe, raw, "--include-live")
        assert sorted(delivered) == sorted([body, lower]) and report["summary"]["status"] == "completed", report["filesystems"]
        mapped = set()
        for x in report["candidates"]:
            for span in x["file"]["runs"]:
                assert span["state"] == "data" and span["physical"] % block == 0
                for i in range(0, span["length"], block):
                    mapped.add((span["physical"] + i)//block)
        assert mapped == set(refs["payload"]) and not mapped.intersection(indexes)
        if "Journal inode" in refs:
            journal_gap(exe, root, image, block, [body, lower])
        if kind == "ext4" and (previous := os.environ.get("DRE_BEFORE_EXT_SYSTEMS")):
            check_versions(exe, previous, root, image, body, lower)
        assert image.read_bytes() == raw
        print("ET09", kind, block, options or "default", sum(map(len, refs.values())), len(indexes), len(body)+len(lower), flush=True)


if __name__ == "__main__":
    if not __debug__ or os.environ.get("DRE_REMOTE_LAB") != "1" or os.geteuid() == 0:
        raise SystemExit("requires the unprivileged remote lab")
    os.environ["LC_ALL"] = "C"
    for block, features in [(1024, ""), (2048, "sparse_super2"), (4096, "quota,project"),
                            (1024, "^sparse_super,^resize_inode"), (4096, "^has_journal,^orphan_file")]:
        sample(sys.argv[1], block, features)
    sample(sys.argv[1], 1024, "", "ext2")
    sample(sys.argv[1], 4096, "", "ext3")

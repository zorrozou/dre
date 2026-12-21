"""Offline Btrfs fixtures. All member paths are created in this run."""
from pathlib import Path
import hashlib
import os
import subprocess
import sys
import tempfile

from ext4 import tool


def blank(path, size=192 << 20):
    with path.open("xb") as output:
        output.truncate(size)


def source_tree(root):
    src = root / "source"
    expected = {}
    for directory, key in (("docs", b"one"), ("older/docs", b"two")):
        parent = src / directory
        parent.mkdir(parents=True)
        for name, body in {
            "report": hashlib.shake_256(key).digest(87301),
            "short": key * 73, "empty": b"", "long": key * (129 * 1024)
        }.items():
            (parent / name).write_bytes(body)
            expected[directory + "/" + name] = body
        os.link(parent / "report", parent / "other")
    return src, expected


def format_single(root, src, *options):
    image = root / "volume.img"
    blank(image)
    tool("mkfs.btrfs", "-q", "-f", "-n", 16384, "-s", 4096, "-m", "dup",
         "-d", "single", "-r", src, "--subvol", "ro:older", *options, image)
    tool("btrfs", "check", "--readonly", "--check-data-csum", image)
    image.chmod(0o400)
    return image


def layout(root):
    east, west = root / "east", root / "west"
    blank(east)
    blank(west)
    tool("mkfs.btrfs", "-q", "-f", "-m", "raid1", "-d", "raid1", east, west)
    for member in east, west:
        member.chmod(0o400)
    subprocess.run(["go", "test", "-race", "-count=1", "-v", "./internal/fs/btrfs"],
                   env=dict(os.environ, DRE_BTRFS_FIXTURE=str(root)),
                   timeout=120, check=True)
    print("Btrfs layout passed single+DUP, subvolumes, RAID1, unavailable and conflicting copies")


def main(exe):
    if os.environ.get("DRE_REMOTE_LAB") != "1" or os.getuid() == 0:
        raise SystemExit("Requires non-root isolated remote lab")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        src, expected = source_tree(root)
        image = format_single(root, src)
        layout(root)


if __name__ == "__main__":
    main(sys.argv[1])

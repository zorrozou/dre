"""Fresh, isolated fixtures for the public driver conformance harness."""
import json
import os
from pathlib import Path
import subprocess
import tempfile

import btrfsset
import cramfs
import erofs
import ext4
import f2fs
import fat
import hfsplus
import iso9660
import jffs2
import overlay
import squashfs
import udf
import romfs


def main():
    if (os.geteuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1" or
            os.getenv("DRE_PRIVATE_MOUNT") != "1"):
        raise RuntimeError("remote unprivileged private lab only")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        def write(driver, data, member="data.data"):
            here = root / driver
            here.mkdir(exist_ok=True)
            path = here / member
            with path.open("xb") as output:
                output.write(data)
            path.chmod(0o400)

        for driver in ("ext4", "xfs", "ntfs"):
            write(driver, ext4.kernel_image(driver))
        write("fat", fat.fixture("12"))
        write("exfat", fat.fixture("exfat4k"))
        write("f2fs", f2fs.kernel("checksummed"))
        write("hfsplus", hfsplus.patched(hfsplus.image("binary"), True))
        write("iso9660", iso9660.mini()[0])
        write("romfs", romfs.mini()[0])
        write("udf", udf.bridge()[0])
        write("jffs2", jffs2.mini()[0])
        write("erofs", erofs.mini()[0])
        write("cramfs", cramfs.make(cramfs.originals(4096), 4096, "big", "-z", "-p", "-i", "prefix"))
        write("squashfs", squashfs.make({"docs/body": b"abc" * 13000,
                                         **{str(i): bytes([i])*19 for i in range(10)}}))
        first, second = btrfsset.pair(root, "raid1")
        write("btrfs", first)
        write("btrfs", second, "second.btrfs")
        del first, second
        (root / "images").unlink()
        p, lines = overlay.images(root)
        overlay.oracle(lines)
        layers = [dict(id="rw", member="disk", root="upper"),
                  dict(id="base", member="disk", root="base")]
        write("overlay", json.dumps(dict(format="dre-overlay/1", mode="trusted",
                                         layers=layers)).encode())
        p.rename(root / "overlay" / "disk.ext4")
        subprocess.run(["go", "test", "-count=1", "-v", "-run", "^TestDriverFixtures$",
                        "./pkg/dre"], check=True, timeout=300,
                       env=dict(os.environ, DRE_DRIVER_FIXTURES=str(root)))


if __name__ == "__main__":
    main()

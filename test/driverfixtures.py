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


def fixtures(root):
    """Use writer-side originals. OverlayFS supplies hashes from the kernel mount."""
    def write(driver, data, member="data.data"):
        here = root / driver
        here.mkdir(exist_ok=True)
        path = here / member
        with path.open("xb") as output:
            output.write(data)
        path.chmod(0o400)

    truth = {}
    for driver in ("ext4", "xfs", "ntfs"):
        write(driver, ext4.kernel_image(driver))
        truth[driver] = {"project/alive": b"live"}
    truth["xfs"]["project/shared-live"] = b"M" * (1 << 20)
    truth["ntfs"]["project/active-link"] = b"live"
    write("fat", fat.fixture("12"))
    write("exfat", fat.fixture("exfat4k"))
    write("f2fs", f2fs.kernel("checksummed"))
    write("hfsplus", hfsplus.patched(hfsplus.image("binary"), True))
    truth["fat"], truth["exfat"] = fat.originals(), fat.originals()
    truth["f2fs"] = f2fs.truth()
    truth["f2fs"]["archive/alias"] = truth["f2fs"]["item"]
    truth["hfsplus"] = {(hfsplus.PREFIX + path, stream): body
                        for (path, stream), body in hfsplus.truth(True, True).items()}
    for name, make in (("iso9660", iso9660.mini), ("romfs", romfs.mini),
                       ("udf", udf.bridge), ("jffs2", jffs2.mini), ("erofs", erofs.mini)):
        raw, truth[name], *_ = make()
        write(name, raw)
    truth["cramfs"] = cramfs.originals(4096)
    write("cramfs", cramfs.make(truth["cramfs"], 4096, "big", "-z", "-p", "-i", "prefix"))
    truth["squashfs"] = {"docs/body": b"abc"*13000, **{str(i): bytes([i])*19 for i in range(10)}}
    write("squashfs", squashfs.make(truth["squashfs"]))
    truth["squashfs"]["also"] = truth["squashfs"]["docs/body"]
    first, second = btrfsset.pair(root, "raid1")
    write("btrfs", first)
    write("btrfs", second, "second.btrfs")
    truth["btrfs"] = btrfsset.original()
    for prefix in ("home/", "before/"):
        truth["btrfs"][prefix+"other"] = truth["btrfs"][prefix+"report"]
    del first, second
    (root / "images").unlink()
    p, lines = overlay.images(root)
    truth["overlay"] = overlay.oracle(lines)
    layers = [dict(id="rw", member="disk", root="upper"),
              dict(id="base", member="disk", root="base")]
    write("overlay", json.dumps(dict(format="dre-overlay/1", mode="trusted",
                                     layers=layers)).encode())
    p.rename(root / "overlay" / "disk.ext4")
    (root / "overlay" / "disk.ext4").chmod(0o400)
    return truth


def main():
    if (os.geteuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1" or
            os.getenv("DRE_PRIVATE_MOUNT") != "1"):
        raise RuntimeError("remote unprivileged private lab only")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        fixtures(root)
        subprocess.run(["go", "test", "-count=1", "-v", "-run", "^TestDriverFixtures$",
                        "./pkg/dre"], check=True, timeout=300,
                       env=dict(os.environ, DRE_DRIVER_FIXTURES=str(root)))


if __name__ == "__main__":
    main()

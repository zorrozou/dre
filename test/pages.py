"""Compare page surveys on four disposable volumes with independent offsets."""
from pathlib import Path
import hashlib
import json
import mmap
import os
import subprocess
from tempfile import TemporaryDirectory

from ext4 import tool
from rawsource import make_sparse


def exercise(root, kind, image, signature, pos, wanted):
    sizes = [1024, 2048, 4096, 8192, 16384, 32768, 65536]
    rows = []
    total = image.stat().st_size
    assert total % max(sizes) == 0
    with image.open("rb") as fd, mmap.mmap(fd.fileno(), 0, access=mmap.ACCESS_READ) as data:
        digest = hashlib.sha256(data).hexdigest()
        n = -1
        while True:
            n = data.find(signature, n+1)
            if n < 0:
                break
            at = n-pos
            for b in sizes:
                if at >= 0 and at%b == 0 and at+b <= total:
                    rows.append([at, b])
        assert all([x, b] in rows for x, b in wanted), (kind, wanted, rows[:20])
    data = dict(name=kind, file=str(image), sizes=sizes, pos=pos, literal=signature.hex(), wanted=rows)
    manifest = root/(kind+".json")
    manifest.write_text(json.dumps(data))
    image.chmod(0o400)
    p = subprocess.run(["go", "test", "-count=1", "-run", "^TestFormattedPages$", "-v", "./examples/pages"],
                       env=dict(os.environ, DRE_PAGES=str(manifest)), check=True, timeout=90,
                       stdout=subprocess.PIPE, text=True)
    assert "--- PASS: TestFormattedPages" in p.stdout
    with image.open("rb") as f:
        assert hashlib.file_digest(f, "sha256").hexdigest() == digest
    print("ET07 pages", kind, total, "bytes", len(rows), "hits", len(wanted), "known locations, seven sizes", flush=True)


def volume(path, size):
    with path.open("xb") as output:
        output.truncate(size << 20)


if __name__ == "__main__":
    assert __debug__ and os.geteuid() != 0 and os.environ.get("DRE_REMOTE_LAB") == "1"
    with TemporaryDirectory() as d:
        root = Path(d)
        disk, body, nodes, extents = make_sparse(root)
        assert len(nodes) >= 6 and nodes[0][1] == 1 and nodes[0][2] == 0
        exercise(root, "ext4", root/"prior", b"\x0a\xf3", 0, [(n*4096, 4096) for n, *_ in nodes])
        volume(root/"xfs", 384)
        tool("mkfs.xfs", "-q", "-f", "-d", "agcount=4", "-b", "size=4096", root/"xfs")
        sb = tool("xfs_db", "-r", "-c", "sb 0", "-c", "p agcount agblocks blocksize", root/"xfs")
        info = {r.split()[0]:int(r.split()[-1]) for r in sb.decode().splitlines() if " = " in r}
        assert info["agcount"] == 4
        stride = info["agblocks"]*info["blocksize"]
        exercise(root, "xfs", root/"xfs", b"XFSB", 0, [(i*stride, 4096) for i in range(4)])
        volume(root/"ntfs", 48)
        tool("mkntfs", "-F", "-Q", "-s", 512, "-c", 4096, root/"ntfs")
        with (root/"ntfs").open("rb") as f:
            boot = f.read(512)
        cluster = int.from_bytes(boot[11:13], "little")*boot[13]
        locations = [cluster*int.from_bytes(boot[i:i+8], "little") for i in (48, 56)]
        exercise(root, "ntfs", root/"ntfs", b"FILE", 0, [(x, 1024) for x in locations])
        volume(root/"btrfs", 192)
        tool("mkfs.btrfs", "-q", "-f", "-s", 4096, "-n", 16384, "-m", "dup", "-d", "single", root/"btrfs")
        exercise(root, "btrfs", root/"btrfs", b"_BHRfS_M", 64, [(x, 4096) for x in (64 << 10, 64 << 20)])

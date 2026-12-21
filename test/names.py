"""Check on-disk names against independent kernel creation and scoped export."""
from pathlib import Path
import hashlib
import os
import subprocess
import sys

from fat import job

UNIX = ("ext4", "xfs", "btrfs")
PLAIN = ["\ufffd-real.txt", "e\u0301.txt", "\u00e9.txt", "中💾.txt"]
ALIAS = "~dre-"+hashlib.sha256(b"old-\xff").hexdigest()[:24]
EXTRA = {b"old-\xff/child.bin": b"untrusted parent", b"project/\xfe.dat": b"untrusted leaf",
         b"project/a:b": b"colon", b"project/a\\b": b"backslash", b"project/x\nx": b"line",
         b"project/"+b"\xff"*255: b"max", b"old-\xff/lev/\xe0": b"two substitutions",
         b"old-\xff/alias.bin": b"literal parent"}


def exercise(exe, driver):
    recipe = Path(__file__).with_name("create-names.sh")
    raw = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                          "/bin/bash", "-s", "--", driver],
                         input=recipe.read_bytes(), check=True, stdout=subprocess.PIPE).stdout
    def run(*args):
        return job(exe, raw, "--include-live", *args, driver=driver)
    report, bodies = run()
    def links(candidate):
        return candidate["file"].get("links", [])
    paths = [link for x in report["candidates"] for link in links(x)]
    ordinary = [f"ordinary-{i}".encode() for i in range(len(PLAIN))]
    assert all(any(link["proven"] and link["path"]=="project/"+name
                   and "original" not in link for link in paths) for name in PLAIN), (driver,paths)
    _, scoped = run("--directory", "project")
    assert sorted(scoped) == ordinary, (driver, scoped)
    if driver in UNIX:
        assert sorted(bodies)==sorted(ordinary+list(EXTRA.values())), (driver,bodies)
        seen = {}
        for candidate in report["candidates"]:
            for link in links(candidate):
                if "original" not in link:
                    continue
                assert not link["proven"] and link["original"]["encoding"]=="bytes"
                original=b"/".join(bytes.fromhex(k) for k in link["original"]["components_hex"].split("/"))
                assert original in EXTRA and original not in seen, link
                seen[original] = candidate["id"]
                if original==b"old-\xff/child.bin":
                    assert link["path"]==ALIAS+"/child.bin"
                assert any(r["candidate_id"]==candidate["id"] and
                           r["sha256"]==hashlib.sha256(EXTRA[original]).hexdigest() for r in report["receipts"])
        assert set(seen)==set(EXTRA)
        another, scoped = run("--directory",ALIAS)
        assert scoped == [b"literal parent"], (driver,scoped)
        assert another["receipts"][0]["candidate_id"]==seen[b"old-\xff/alias.bin"]
    print("names", driver, len(PLAIN), "verified Unicode paths,",
          len(EXTRA) if driver in UNIX else 0, "raw links and grants verified", flush=True)


if __name__=="__main__":
    assert os.environ.get("DRE_REMOTE_LAB")==os.environ.get("DRE_PRIVATE_MOUNT")=="1"
    for kind in UNIX+("ntfs", "fat", "exfat"):
        exercise(sys.argv[1], kind)

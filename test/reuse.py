"""Check recovery against pre-deletion Linux FIEMAP, independently of DRE."""
from pathlib import Path
import os
import sys
import tempfile

from acceptance import run_job
from ext4 import kernel_image


def blocks(runs):
    mapping = {}
    for at, start, size in runs:
        assert at % 4096 == start % 4096 == size % 4096 == 0 and size > 0
        for off in range(0, size, 4096):
            assert at+off not in mapping
            mapping[at+off] = start+off
    assert set(mapping) == set(range(0, len(mapping)*4096, 4096))
    return mapping


def check(exe, fs):
    truth = {}
    image = kernel_image(fs+"-reuse", truth)
    old = blocks(truth["original"])
    new = blocks(truth["successor"])
    second = set(new.values())
    contested = {offset for offset, pos in old.items() if pos in second}
    assert 0 < len(contested) < len(old)
    size1, size2 = len(old)*4096, len(new)*4096
    # Check the content at recorded disk offsets even though both files
    # were released. A fresh-looking allocation bitmap alone is insufficient.
    for offset, pos in old.items():
        assert image[pos:pos+4096] == (b"B" if offset in contested else b"A")*4096
    for pos in second:
        assert image[pos:pos+4096] == b"B"*4096
    for allow in [False, True]:
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            args = ["--driver", fs] + (["--allow-partial"] if allow else [])
            s, c, r = run_job(exe, base, image, args)
            assert s["status"] == "partial" and len(c) == 2, s
            victim = next(item for item in c if item["file"]["size"] == size1)
            successor = next(item for item in c if item["file"]["size"] == size2)
            assert victim["grade"] == "partial" and successor["grade"] == "mapped"
            assert any(e["check"] == "post-deletion reuse" and e["result"] == "conflict"
                       for e in victim["evidence"])
            assert victim["readable"] == size1-len(contested)*4096
            reported = set()
            for extent in victim["content"]:
                for delta in range(0, extent["length"], 4096):
                    offset = extent["offset"]+delta
                    if extent["state"] == "missing":
                        reported.add(offset)
                    else:
                        assert extent["state"] == "data" and extent["physical"]+delta == old[offset]
            assert reported == contested
            old_delivered = set()
            new_delivered = 0
            for receipt in r:
                payload = (base / "out" / ("job-"+s["job_id"]) / receipt["file"]).read_bytes()
                if receipt["candidate_id"] == victim["id"]:
                    assert allow and payload == b"A"*len(payload)
                    for i in range(0, len(payload), 4096):
                        at = receipt["logical"]["offset"]+i
                        assert at not in old_delivered and at not in contested
                        old_delivered.add(at)
                else:
                    assert receipt["candidate_id"] == successor["id"] and payload == b"B"*size2
                    new_delivered += 1
            assert new_delivered == 1 and old_delivered == (set(old) - contested if allow else set())
    print("Reuse", fs, "older bytes", size1, "withheld", len(contested)*4096,
          "later bytes", size2, "verified against FIEMAP", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("Requires the isolated test lab")
    for fs in ["ext4", "xfs"]:
        check(Path(sys.argv[1]).resolve(), fs)

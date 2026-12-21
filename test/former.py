"""Project usage onto the offset space of a pre-format file."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

from acceptance import cli, run_job
from allocation import checked

OLD_ID = "01234567-89ab-cdef-1234-000000000123"
FORMATS = ("ext4", "xfs", "ntfs", "fat", "exfat")


def generate(name):
    script = Path(__file__).with_name("create-former.sh")
    with tempfile.TemporaryFile() as image:
        proc = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                               "/bin/bash", "-s", "--", name], input=script.read_bytes(),
                              stdout=image, stderr=subprocess.PIPE, timeout=180)
        lines = proc.stderr.decode().splitlines()
        assert proc.returncode == 0, lines[-5:]
        runs = json.loads(next(s for s in lines if s.startswith("DRE-MAP original ")).split(maxsplit=2)[2])
        inode = next(s for s in lines if s.startswith("DRE-OBJECT ")).split()[1]
        image.seek(0)
        return image.read(), runs, inode


def check(exe, name, raw, runs, inode):
    # Neither the FIEMAP oracle nor the payload searches call a DRE parser.
    size = sum(n for x, y, n in runs)
    assert len(raw) == 384 << 20 and len(runs) > 1 and size >= 324 << 20
    key = dict(volume=OLD_ID, object=inode)
    spec = dict(key=key, size=size,
                extents=[dict(offset=x, physical=y, length=n) for x, y, n in reversed(runs)])
    start = min(y for x, y, n in runs)
    end = max(y+n for x, y, n in runs)
    length = 2951 if name == "fat" else 11417
    body = hashlib.shake_256(b"past").digest(length)
    pos = raw.index(body)
    assert raw.count(body) == 1
    kept = next(at for x, y, n in runs if (at := raw.find(b"Q"*4096, y, y+n)) >= 0)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        path = root/"prior"
        path.write_text(json.dumps(spec))
        opts = ["--driver", name, "--prior-file", path, "--max-read", 256 << 20]
        s, _, _ = run_job(exe, root, raw, opts)
        assert not list((root/"out").iterdir())
        plan = json.loads((root/"plan").read_text())
        assert plan["request"]["prior_file"]["extents"] == spec["extents"][::-1]
        assert plan["request"]["allocation_history"] and "+prior-file/1" in plan["algorithm"]
        r = cli(exe, "query", "--work", root/"work", "--job", s["job_id"])
        a = checked(r, name, start, end-start)
        bad = ["plan", "--source", root/"source", "--work", root/"work",
               "--output", root/"out", *opts]
        for extra in (["--allow-partial"], ["--include-live"], ["--inspect-allocation", "0:1"],
                      ["--read", f"0:{end-1}"], ["--driver", "gzip"]):
            cli(exe, *bad, *extra, fail=True)
        spec["extents"][0]["offset"] = 0
        path.write_text(json.dumps(spec))
        cli(exe, *bad, fail=True)
        spec["extents"] = [dict(offset=0, length=size, physical=0, secret="unknown field")]
        path.write_text(json.dumps(spec))
        cli(exe, *bad, fail=True)
        plan["request"]["prior_file"]["key"]["object"] += "0"
        (root/"plan").write_text(json.dumps(plan))
        cli(exe, "resume", "--plan", root/"plan", "--approve", s["job_id"], fail=True)

    p = a["prior"]
    assert p["key"] == key and p["size"] == size
    counts = dict(current_use=0, history_use=0, verify_content=0, unknown=0)
    expected_offset = 0
    past, current = 0, 0
    for seg in p["segments"]:
        x, y, n, k = (seg[f] for f in ("offset", "physical", "length", "disposition"))
        assert x == expected_offset and n > 0 and seg["segment"] >= 0
        expected_offset += n
        counts[k] += n
        # Recompute the inverse mapping independently for every reported byte span.
        assert any(lo <= x and x+n <= lo+sz and y-phy == x-lo for lo, phy, sz in runs)
        ref = a["segments"][seg["segment"]]
        assert ref["offset"] <= y < y+n <= ref["offset"] + ref["length"]
        delta = min(y+n, pos+length)-max(y, pos)
        if delta > 0:
            assert k == "history_use" and ref["allocation"] == "free", (name, seg, ref)
            assert any(a["evidence"][i]["kind"] in ("claim", "release", "write")
                       and a["evidence"][i]["confirmed"] for i in ref["references"])
            past += delta
        delta = min(y+n, kept+4096)-max(y, kept)
        if delta > 0:
            assert k == "current_use", (name, seg, ref)
            current += delta
    assert expected_offset == size and current == 4096 and past == length, (name, current, past, pos)
    assert all(p[k+"_bytes"] == v for k, v in counts.items())
    assert p["verify_content_bytes"] > 0
    print("IX02 former", name, "runs", len(runs), "past", past, "current", current,
          "read", s["read_bytes"], counts, flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("isolated remote lab required")
    for name in FORMATS:
        check(Path(sys.argv[1]).resolve(), name, *generate(name))

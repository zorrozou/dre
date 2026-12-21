"""Dense envelope checks, bounded reads, ambiguous tails and actual restart."""
from pathlib import Path
import os
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import zlib

from binary import trial
from acceptance import digest
from lucene import make
from restart import Job, compare
from storage import striped


def data(n):
    return [make(b"BlockTreeTermsDict", i, bytes([i%251])*213) for i in range(n)]


def scale(exe):
    for count in (31, 128, 512, 513, 1024):
        originals = data(count)
        image = b"".join(originals)
        s, found, rec = trial(exe, image, ["lucene"], "--directory", "no-prior-path")
        assert len(image) == 256*count
        assert not rec and s["status"] == "completed" and len(found) == count
        for i, c in enumerate(found):
            assert c["region"] == dict(offset=256*i, length=256)
            assert c["format_header"]["version"] == i and c["grade"] == "verified"
        assert s["read_bytes"] <= 5*len(image)
        print("VL03 dense", count, "source", len(image), "read", s["read_bytes"], flush=True)


def publish(exe, worker):
    with TemporaryDirectory() as name:
        root = Path(name)
        originals = data(513)
        image = b"".join(originals)
        source = root/"image"
        source.write_bytes(image)
        source.chmod(0o400)
        spec = dict(members=[dict(id="input", path=str(source))], target="input")
        job = Job(exe, worker, root/"all", spec, ["--driver", "lucene"])
        p = job.plan()
        assert "+lucene/3" in p["algorithm"]
        subprocess.run([exe, "run", "--plan", job.root/(p["id"]+".json"), "--approve", p["id"]],
                       check=True, timeout=180, stdout=subprocess.PIPE)
        r = job.report(p)
        assert r["summary"]["status"] == "completed" and job.files(p, r) == originals
        assert r["summary"]["read_bytes"] <= 7*len(image)
        assert source.read_bytes() == image
        print("VL03 published", len(originals), "bytes", len(image), "read", r["summary"]["read_bytes"], flush=True)
        blocked = job.plan("--max-read", 3*len(image))
        job.call("run", blocked, fail=True)
        status = job.report(blocked)
        assert status["summary"]["status"] == "budget_exhausted"
        assert not status.get("receipts") and not job.output(blocked).exists()
        job.call("resume", blocked, fail=True)
        assert job.report(blocked) == status


def mixed(exe, worker):
    with TemporaryDirectory() as name:
        root = Path(name)
        originals = [make(b"BlockTreeTermsDict", i, bytes([i%251])*981) for i in range(1024)]
        original_hashes = [digest(x) for x in originals]
        image = b"".join(originals)
        spec = striped(root, image, 512, 4)
        keep = [2, 63, 64, 65, 890, 1023]
        opts = ["--driver", "lucene", "--driver", "gzip", "--window", 251]
        for i in keep:
            opts += ["--match-sha256", original_hashes[i]]
        def build(label, stop=False):
            job = Job(exe, worker, root/label, spec, opts)
            p = job.plan()
            if stop:
                checkpoint = job.stop(p, "validation-batch", second=True)
                assert len(checkpoint["candidates"]) == 64 and not checkpoint.get("receipts")
                job.call("resume", p)
            else:
                job.call("run", p)
            r = job.report(p)
            assert r["summary"]["status"] == "completed" and len(r["candidates"]) == len(originals)
            assert job.files(p, r) == [originals[i] for i in keep]
            job.call("resume", p)
            compare(job.report(p), r)
            return r
        first, second = build("direct"), build("stopped", True)
        compare(second, first)
        for i in keep:
            parts = first["candidates"][i]["content"]
            assert [x["source_id"] for x in parts] == ["disk-"+str((2*i+j)%4) for j in range(2)]
        print("VL03 striped 1024, stop after 64, 6 exact selected files, 2 source pieces each", flush=True)


def tails(exe):
    raw = b"".join(data(16))
    fake = struct.pack(">IIQ", 0xc02893e8, 0, 0)*3000
    long = make(b"Lucene90CompoundData", 9, fake)
    _, items, receipts = trial(exe, long+raw, ["lucene"])
    assert len(items) == len(receipts) == 17 and receipts[0]["sha256"] == digest(long)
    outer = long+fake+struct.pack(">II", 0xc02893e8, 0)
    outer += struct.pack(">Q", zlib.crc32(outer))
    _, items, receipts = trial(exe, outer+raw, ["lucene"])
    assert len(items) == 18 and len(receipts) == 16
    assert all(c["grade"] == "ambiguous" and c["disposition"] == "withheld" for c in items[:2])
    assert [c["region"]["length"] for c in items[:2]] == [len(long), len(outer)]
    print("VL03 one valid after 3000 decoys, both valid ends after 6000 decoys withheld", flush=True)


if __name__ == "__main__":
    assert __debug__ and os.environ.get("DRE_REMOTE_LAB") == "1" and os.getuid() != 0
    exe, worker = [Path(arg).resolve() for arg in sys.argv[1:]]
    scale(exe)
    tails(exe)
    mixed(exe, worker)
    publish(exe, worker)

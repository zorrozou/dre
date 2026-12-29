"""BM01a. Make disposable, separately packaged inputs and scoring keys.

Use generate() from a designated non-root lab. No device paths, original
images, vendor software or recovery executable are accepted as inputs.
"""
import gzip
from hashlib import file_digest, sha256
import json
import os
from pathlib import Path
from secrets import randbelow, token_bytes, token_hex
import subprocess
import sys
from tempfile import TemporaryDirectory

from md import START, header
from parity import encode
from xfsdevices import require_lab

MIB = 1 << 20
BLOCK = 4096
TASKS = {
    "B01": "Recover deleted regular files. Exclude current files.",
    "B02": "Locate a volume without a partition table and export its live regular files.",
    "B03": "Export complete GZIP members as stored, including repeated physical occurrences.",
    "B04": "Export live regular files below inbox, retaining names. Exclude other directories.",
    "B05": "Identify a degraded Linux MD set and export complete GZIP members in logical order.",
}


def stamp(body):
    return dict(bytes=len(body), sha256=sha256(body).hexdigest())


def measure(path):
    with path.open("rb") as f:
        return dict(bytes=os.fstat(f.fileno()).st_size, sha256=file_digest(f, "sha256").hexdigest())


def put(path, body):
    with path.open("xb") as f:
        f.write(body)
    path.chmod(0o400)
    return stamp(body)


def write_record(path, value):
    return put(path, json.dumps(value, sort_keys=True, separators=(",", ":")).encode()+b"\n")


def volume(case):
    # No user-supplied paths in debugfs input. Work only on a new
    # ordinary file in the current generator's private scratch directory.
    with TemporaryDirectory() as td:
        d = Path(td)
        disk = d/"image"
        with disk.open("xb") as f:
            f.truncate(32*MIB)
        subprocess.run(["mkfs.ext4", "-q", "-F", "-b", str(BLOCK), "image"],
                       cwd=d, check=True, timeout=30)
        names = ["entry-"+token_hex(5) for _ in range(3)]
        rows = [("inbox/"+n, token_bytes(length)) for n, length in
                zip(names, (71, 8901, 47243), strict=True)]
        commands = ["mkdir /inbox", "mkdir /elsewhere"]
        assert len(set(names)) == len(names)
        sources = list(rows)
        if case != "B02":
            sources.append(("elsewhere/"+names[1], token_bytes(8901)))
        for i, (where, data) in enumerate(sources):
            put(d/str(i), data)
            commands.append(f"write {i} /{where}")

        def edit(lines):
            subprocess.run(["debugfs", "-w", "-f", "-", "image"], cwd=d, check=True,
                           input=("\n".join(lines)+"\n").encode(), capture_output=True, timeout=30)

        edit(commands)
        for where, data in sources:
            # debugfs can exit successfully even if an individual command failed.
            probe = subprocess.run(["debugfs", "-R", "cat /"+where, "image"], cwd=d,
                                   capture_output=True, timeout=20, check=True)
            assert probe.stdout == data
        if case == "B01":
            edit(["rm /"+where for where, _ in rows])
            listing = subprocess.run(["debugfs", "-R", "ls -p /inbox", "image"], cwd=d,
                                     capture_output=True, timeout=20, check=True).stdout
            assert b"entry-" not in listing and b"/../" in listing
        inner = disk.read_bytes()
        assert all(inner.count(data) == 1 for _, data in sources)
    answer = dict(targets=[dict(path=p, **stamp(data)) for p,data in rows],
                  excluded=[stamp(data) for _,data in sources[len(rows):]])
    if case == "B02":
        at = (1+randbelow(16))*MIB
        answer["range"] = dict(offset=at, volume=inner[1128:1144].hex(), **stamp(inner))
        return [bytes(at)+inner+bytes(3017)], answer
    return [inner], answer


def members(case, absent=None):
    size = 6*MIB if case == "B05" else MIB
    first = gzip.compress(token_bytes(256501), mtime=0)
    second = gzip.compress(token_bytes(181903), mtime=0)
    actual = [first, second] if case == "B05" else [first, second, first]
    raw = bytearray(size)
    targets = []
    at = 4097+randbelow(3072)
    for blob in actual:
        assert gzip.decompress(blob)
        targets.append(dict(offset=at, **stamp(blob)))
        raw[at:at+len(blob)] = blob
        at += len(blob)+61+randbelow(1231)
    answer = dict(targets=targets, excluded=[])
    if case == "B03":
        damaged = bytearray(gzip.compress(token_bytes(23677), mtime=0))
        damaged[-8] ^= 1
        raw[at:at+len(damaged)] = damaged
        answer["excluded"].append(stamp(damaged))
        assert len(raw) == size
        return [raw], answer

    # Three-disk RAID5 with a missing member. Only two regular files
    # leave this function. No member is assembled or attached as a device.
    unit = 65536
    blocks = encode(raw, 5, 2, 3, unit)
    missing = randbelow(3) if absent is None else absent
    assert missing in range(3)
    slots = [(missing+2)%3, (missing+1)%3]
    identity = token_bytes(16)
    disks = []
    for slot in slots:
        cell = blocks[slot]
        span = len(cell)+2*MIB
        pos, meta = header(slot, level=5, layout=2, unit=unit, ident=identity,
                           span=span, data=len(cell))
        buf = bytearray(span)
        buf[pos:pos+len(meta)] = meta
        buf[START:START+len(cell)] = cell
        disks.append(buf)
    answer.update(logical=stamp(raw), slots=slots, missing=missing, array=identity.hex())
    return disks, answer


def generate(root, *, absent=None):
    require_lab()
    root.mkdir(mode=0o700)
    public, private = root/"inputs", root/"answers"
    public.mkdir(mode=0o700)
    private.mkdir(mode=0o700)
    catalog, answers = [], []
    for case, task in TASKS.items():
        if case in ("B01","B02","B04"):
            data, truth = volume(case)
        else:
            data, truth = members(case, absent)
        files = []
        for body in data:
            name = token_hex(12)+".img"
            files.append(dict(name=name, **put(public/name, body)))
        catalog.append(dict(case=case, task=task, inputs=files))
        answers.append(dict(case=case, **truth))
        del body, data
    manifest = write_record(public/"cases.json", dict(schema="dre-cases/1", cases=catalog))
    key = write_record(private/"key.json", dict(schema="dre-answers/1", manifest=manifest,
                                                cases=answers))
    # Record both pins separately before giving just inputs/ to an operator.
    return dict(manifest=manifest["sha256"], key=key["sha256"])


if __name__ == "__main__":
    require_lab()
    if len(sys.argv) != 2:
        raise SystemExit("expected one new lab directory")
    print(json.dumps(generate(Path(sys.argv[1])), sort_keys=True))

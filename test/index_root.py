"""ET08p. Active HTree roots, leaf trailers and directory authority."""
import json
from acceptance import cli
from indexed import deny
from hashlib import sha256
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from directory import changed, exercise, identity, make
from extmeta import crc, inode_seed, put32, u16, u32
from selectfiles import Job
from xfsdevices import require_lab

CHECK = b"ok-0143"
DIGEST = sha256(CHECK).hexdigest()
LIVE = "--include-live"
FILTER = ("--directory", "archive", "--match-sha256", DIGEST)


def root_position(report):
    root, = [p for p in report["pages"] if p["kind"] == "index-root" and p["state"] == "active"]
    return root["offset"], int(root["owner"])


def sign_root(data, at, size, no):
    page = data[at:at+size]
    end = 32+8*u16(page, 34)
    put32(data, at+size-4, crc(page[:end]+page[-8:-4]+bytes(4), inode_seed(data, no)))


def samples(raw, at, size, number):
    # The index tail has its own reserved word and checksum. A valid
    # index must still refer to every leaf exactly once at depth zero.
    assert raw[at+30] == 0 and u16(raw, at+34) > 1
    yield changed(raw, at+size-1)
    for where, value in ((0, number+4), (12, number), (36, 0), (36, 0x10000001),
                         (36, u32(raw, at+44)), (36, u16(raw, at+34)+1)):
        bad = bytearray(raw)
        put32(bad, at+where, value)
        sign_root(bad, at, size, number)
        yield bad


def selected(exe, image, wanted, *extra):
    with TemporaryDirectory() as td:
        j = Job(exe, Path(td), "ext4", bytes(image))
        report, outputs = j.run(LIVE, *FILTER, *extra)
        assert outputs == ([CHECK] if wanted else []), (wanted, len(outputs))
        if wanted:
            receipt, = report["receipts"]
            assert receipt["verified"] and receipt["sha256"] == DIGEST
        else:
            assert not any(link["proven"] and link["path"].startswith("archive/")
                           for obj in report["candidates"] for link in obj["file"].get("links", []))
        assert (j.root/"source").read_bytes() == image


def index_roundtrip(exe, previous, image):
    with TemporaryDirectory() as td:
        root = Path(td)
        j = Job(previous or exe, root, "ext4", bytes(image))
        if previous:
            old = j.plan(LIVE, *FILTER)
            path = root/"before.json"
            path.write_text(json.dumps(old))
            listing, _ = j.run(LIVE, "--list-only", "--save-index")
            key = listing["summary"]["index_id"]
            j.exe = exe
            assert old["filesystems"] != j.plan(LIVE, *FILTER)["filesystems"]
            cli(exe, "run", "--plan", path, "--approve", old["id"], fail=True)
            deny(j, LIVE, "--from-index", key, *FILTER)
            assert not list(j.out.iterdir())
        current, _ = j.run(LIVE, "--list-only", "--save-index")
        index = current["summary"]["index_id"]
        report, data = j.run(LIVE, "--from-index", index, *FILTER)
        assert report["summary"]["reused_index"] == index and data == [CHECK]
        assert (root/"source").read_bytes() == image


def root_case(exe, previous, size):
    image, truth = make(size, "parent-index")
    report, _ = exercise(exe, image, retry=True)
    start, owner = root_position(report)
    known = truth | {("11", "2", b"lost+found")}
    expected = {x for x in known if not x[2].startswith(b"removed-")}
    assert identity(report) == expected
    assert report["status"] == "completed", report.get("issues")
    selected(exe, image, True)
    index_roundtrip(exe, previous, image)
    # A valid converted root can retain a stale leaf signature outside
    # its used hash entries. Include both that shape and a clean tail.
    for marker in (True, False):
        b = bytearray(image)
        end = start+size
        assert start+32+8*u16(b, start+34) <= end-12
        b[end-12:end-4] = b"\0\0\0\0\x0c\x00\x00\xde" if marker else bytes(8)
        sign_root(b, start, size, owner)
        current, _ = exercise(exe, b)
        assert current["status"] == "completed" and identity(current) == expected
        if previous:
            older, _ = exercise(previous, b)
            assert identity(older) == expected
            warning = any("directory checksum mismatch" in x["reason"] for x in older.get("issues", []))
            assert marker == warning
            print("index prior", size, int(marker), int(warning), flush=True)
    for i, bad in enumerate(samples(image, start, size, owner), 1):
        selected(exe, bad, False)
    selected(exe, image, False, "--gap", f"{start+108}:1")
    print("ET08p root", size, len(expected), 2, i+1, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    for block in (1024, 2048, 4096):
        root_case(exe, prior, block)

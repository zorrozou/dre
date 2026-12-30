"""XF03n. A repair warning survives listing, selection, indexing and restart."""
from hashlib import sha256
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from fsranges import fingerprint
from ext4 import kernel_image
from xfs import REPORT, FRAGMENTS, LOST
from xfsbackup import field
from xfsdevices import CURRENT_XFS, require_lab, write_at
from xfsphases import ACTIVE, CURRENT, HISTORY, RAW
from xfsrefcount import reseal
from xfs_shared_retire import read, spec, task
from xfsthin_stack import OPTIONS, resume


SUBTREE = ("--directory", "project")
TAG = "NEEDSREPAIR"
MARK = "XFS repair state"


def checked(sb, extra=0):
    h = bytearray(sb)
    assert h[:4] == b"XFSB" and not h[219] & 16
    h[219] |= 16 | extra
    reseal(h, 224)
    return h


def warning(report):
    assert report["summary"]["status"] == "partial"
    fs, = report["filesystems"]
    assert TAG in fs["probe"]["reason"] and fs["status"] == "partial"
    issue, = [v for v in fs["issues"] if v["check"] == MARK]
    assert issue["result"] == "incomplete" and issue["reason"] == fs["probe"]["reason"]
    for c in report.get("candidates") or ():
        f = c["file"]
        assert f["evidence"].count(issue) == 1 and c["evidence"].count(issue) == 1
        assert f["links"] and all(not l["proven"] and TAG in l["reason"] for l in f["links"])


def selection(exe, prior, root, doc, want):
    j = task(exe, root/"index", doc)
    src = j.plan("--list-only", "--save-index", *OPTIONS[:2])
    idx = j.call("run", src)["index_id"]
    saved = j.preserve(src)
    listing = saved[0]
    warning(listing)
    assert not saved[2] and len(listing["candidates"]) == 6
    assert all(c["grade"] == "listed" and c["readable"] == 0 for c in listing["candidates"])
    item, = [c for c in listing["candidates"] if c["file"]["size"] == 4]
    n = item["file"]["key"]["object"]
    count = 0
    for prefix in ((), ("--from-index", idx)):
        base = (*prefix, "--include-live")
        for selector in ((), ("--candidate", item["id"]), ("--object", n),
                         ("--object", n, "--match-sha256", sha256(b"live").hexdigest())):
            r, data = read(j, *base, *selector, *SUBTREE)
            assert not data and not r.get("receipts")
            warning(r)
            if prefix:
                assert r["summary"]["reused_index"] == idx
            count += 1
            r, data = read(j, *base, *selector)
            assert sorted(data) == (sorted(want) if not selector else [b"live"])
            warning(r)
        r, data = read(j, *prefix, "--include-live", "--match-sha256", sha256(REPORT).hexdigest())
        assert data == [REPORT]
        warning(r)
    assert j.preserve(src) == saved and count == 8
    print("XF03n selection", count, len(listing["candidates"]), flush=True)
    if prior:
        j.exe = prior
        earlier = j.plan("--list-only", "--save-index", *OPTIONS[:2])
        old = j.call("run", earlier)["index_id"]
        assert old != idx and src["id"] != earlier["id"]
        assert earlier["filesystems"] == [dict(name="xfs", version="43")]
        assert src["filesystems"] == [dict(name="xfs", version=CURRENT_XFS)]
        for binary, foreign, index in ((exe, earlier, old), (prior, src, idx)):
            j.exe = binary
            j.call("resume", foreign, fail=True)
            plan = j.plan("--from-index", index, "--include-live", *SUBTREE)
            j.call("run", plan, fail=True)
            assert not j.output(plan).exists()
        j.exe = exe
        assert j.preserve(src) == saved
        print("repair upgrade", 43, CURRENT_XFS, 4, flush=True)


def unsupported(exe, root, src, image, head):
    sector = len(head)
    count = 0

    def deny(method, why, *opts):
        nonlocal count
        flags = ("--method", method) if method else ()
        j = task(exe, root/("refused-" + str(count)), spec(src))
        r, parts = read(j, *flags, *opts)
        fs, = r["filesystems"]
        assert not parts and not r.get("candidates")
        assert fs["status"] == "unsupported" and why in fs["probe"]["unsupported"], (method, fs)
        count += 1

    for m in ("current", "user-xattr", "link-target", "physical-inodes", "physical-search",
              "before-truncate", "residue", "residue-trim", "released"):
        deny(m, TAG, "--include-live")
    deny("backup", "checksummed primary")
    bad = bytearray(head)
    bad[224] ^= 1
    write_at(src, 0, bad)
    deny(None, "checksum mismatch")
    deny("backup", TAG)
    for extra in (0x40, 0x80):
        write_at(src, 0, checked(image[:sector], extra))
        deny(None, "exchange" if extra == 0x40 else "unknown incompatible")
    stride = field(image, 4) * field(image, 84)
    secondary = image[stride:stride+sector]
    write_at(src, 0, bytes(sector))
    write_at(src, stride, checked(secondary))
    deny("backup", "conflicting checksummed secondary")
    others = [stride * i for i in range(2, field(image, 88))]
    for offset in others:
        write_at(src, offset, checked(image[offset:offset+sector]))
    deny("backup", TAG)
    for offset in others:
        write_at(src, offset, image[offset:offset+sector])
    write_at(src, stride, secondary)
    write_at(src, 0, head)
    assert count == 16
    print("XF03n refused", count, flush=True)


def exercise(exe, prior, root, name, image):
    src = root/"image"
    src.write_bytes(image)
    src.chmod(0o400)
    sector = field(image, 102, 2)
    main = name == "xfs"
    live = ACTIVE if main else ACTIVE[:1]
    fragments = FRAGMENTS if main else []
    expected = sorted(LOST + live + fragments)
    doc = spec(src)
    _, bodies = read(task(exe, root/"intact", doc), *CURRENT, *SUBTREE)
    assert sorted(bodies) == sorted(live)
    head = checked(image[:sector])
    write_at(src, 0, head)
    before = fingerprint(doc)
    if prior:
        j = task(prior, root/"before", doc)
        old, bodies = read(j, *OPTIONS)
        assert sorted(bodies) == expected
        assert sum(l["proven"] for c in old["candidates"] for l in c["file"]["links"]) == len(live)
        for flags in (CURRENT, ("--include-live", *SUBTREE)):
            _, held = read(j, *flags)
            assert sorted(held) == sorted(live)
        print("old repair", name, len(live), sum(map(len, live)), flush=True)
    j = task(exe, root/"marked", doc)
    report, parts = read(j, *OPTIONS)
    assert sorted(parts) == expected
    warning(report)
    for flags, target in ((RAW, live), ((*HISTORY, "--allow-partial"), LOST + fragments),
                          (("--include-live", *SUBTREE), []), ((), LOST)):
        r, data = read(j, *flags)
        assert sorted(data) == sorted(target)
        warning(r)
    assert fingerprint(doc) == before
    print("XF03n recover", name, field(image, 4), sector, len(report["candidates"]),
          len(parts), sum(map(len, parts)), flush=True)
    if main:
        selection(exe, prior, root, doc, LOST + live)
        resume(exe, root, doc, report, parts, tag="XF03n")
        assert fingerprint(doc) == before
        unsupported(exe, root, src, image, head)
    write_at(src, 0, image[:sector])
    assert src.read_bytes() == image


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    for name in ("xfs", "xfs-small", "xfs-large"):
        with TemporaryDirectory() as td:
            exercise(exe, prior, Path(td), name, kernel_image(name))

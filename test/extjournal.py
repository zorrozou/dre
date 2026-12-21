"""Real, unmounted ext4/JBD2 pairs. No paths or devices accepted by the creator."""
import hashlib
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

from acceptance import cli
from allocation import checked
from extmeta import block_size, crc, fix_super
from mdread import graph
from storage import MIB, storage_job

SIZE, LOG = 64*MIB, 16*MIB
ROLE = "ext4-journal"
HISTORY = ("--method", "journal")


def create(bs):
    script = Path(__file__).with_name("create-extlog.sh")
    with tempfile.TemporaryFile() as tmp:
        p = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                            "/bin/bash", "-s", "--", str(bs)],
                           input=script.read_bytes(), stdout=tmp, stderr=subprocess.PIPE, timeout=90)
        assert p.returncode == 0, p.stderr[-500:]
        assert tmp.tell() == SIZE + LOG
        tmp.seek(0)
        return tmp.read(SIZE), tmp.read()


def truth():
    files = {name: hashlib.shake_256(name.encode()).digest(n)
             for name, n in (("alpha", 15099), ("brief", 93), ("live", 4111))}
    files["sparse"] = b"anchor"+bytes(32768-6)+b"finish"
    return files


def member(root, name, body, **kw):
    path = root/name
    path.write_bytes(body)
    path.chmod(0o400)
    return dict(id=name, path=str(path), **kw)


def manifest(root, data, log, raid=False, log_gap=None, data_gap=None, missing=False, sliced=False):
    if raid:
        spec = graph(root, [data, data], SIZE, span=SIZE+2*MIB, level=1, unit=0, layout=0,
                     holes={0: [(4096, 8192)], 1: [(20480, 512)]})
    else:
        m = member(root, "fs", data)
        if data_gap is not None:
            m["gaps"] = [dict(offset=data_gap, length=73)]
        spec = dict(members=[m], views=[], target="fs")
    if log is not None or missing:
        view = "log"
        if missing:
            m = dict(id=view, role=ROLE, missing_bytes=LOG)
        else:
            if sliced:
                log = b"pad"*9+log+b"trailer"
                spec["views"].append(dict(id="part", kind="slice", inputs=["log"],
                                          offset=27, length=LOG))
                view = "part"
            m = member(root, "log", log, role=ROLE)
            if log_gap is not None:
                m["gaps"] = [dict(offset=log_gap, length=1)]
        spec["members"].append(m)
        spec["attachments"] = [dict(id="wal", role=ROLE, view=view)]
    return spec


def job(exe, data, log, *options, **kw):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        spec = manifest(root, data, log, **kw)
        return storage_job(exe, root, spec, ["--driver", "ext4", *options])


def check_deleted(r, bodies, log, *, sliced=False, raid=False):
    files = truth()
    del files["live"]
    assert sorted(files.values()) == sorted(bodies), [len(b) for b in bodies]
    assert len(r["receipts"]) == len(r["candidates"]) == 3
    assert r["filesystems"][0]["status"] == "completed"
    contents = {row["candidate_id"]: b for row, b in zip(r["receipts"], bodies, strict=True)}
    found = {}
    for c in r["candidates"]:
        name, = [n for n, b in files.items() if contents[c["id"]] == b]
        found[name] = c
        assert c["grade"] == "mapped" and c["file"]["status"] == "deleted"
        assert c["file"]["key"]["snapshot"].startswith("jbd2-")
        assert any(e["check"] == "external journal" and e["result"] == "bound" and
                   "member wal" in e["reason"] for e in c["evidence"])
        for part in c["file"]["runs"]:
            if part["state"] != "data":
                assert name == "sparse" and part["state"] == "known_zero"
                continue
            assert part["member"] == ("wal" if name == "brief" else "data")
        if name == "brief":
            assert [p["length"] for p in c["file"]["runs"]] == [60, 33]
            for z in c["content"]:
                assert z["source_id"] == "log"
                a, p, n = z["offset"], z["physical"]-(27 if sliced else 0), z["length"]
                assert log[p:p+n] == files[name][a:a+n]
        elif not raid:
            assert all(z.get("source_id") == "fs" for z in c["content"]
                       if z["state"] == "data")
    return found


def be(raw, at):
    return struct.unpack_from(">I", raw, at)[0]


def change(raw, at):
    b = bytearray(raw)
    b[at] ^= 1
    return b


def change_jbd(log, sb, off, value=None):
    buf = bytearray(log)
    if value is None:
        buf[sb+off] ^= 1
    else:
        struct.pack_into(">I", buf, sb+off, value)
    struct.pack_into(">I", buf, sb+252, 0)
    struct.pack_into(">I", buf, sb+252, crc(buf[sb:sb+1024]))
    return bytes(buf)


def faults(exe, data, log, alternate, found):
    bs = block_size(data)
    sb = bs
    assert be(log, sb) == 0xc03b3998
    assert be(log, sb+64) == 1
    assert data[1128:1144] == log[sb+256:sb+272]
    assert data[1232:1248] == log[1128:1144] == log[sb+48:sb+64]
    old = bytearray(data)
    old[1232:1248] = alternate[1128:1144]
    fix_super(old)
    commit = max(pos for pos in range(0, LOG, bs)
                 if be(log, pos) == 0xc03b3998 and be(log, pos+4) == 2)
    for label, main, other, kw in [
            ("none", data, None, {}),
            ("declared missing", data, None, dict(missing=True)),
            ("mismatched pair", data, alternate, {}),
            ("mismatched user", bytes(old), alternate, {}),
            ("truncated", data, log[:-1], {}),
            ("external ext4 CRC", data, change(log, 2044), {}),
            ("jbd2 CRC", data, change(log, sb+252), {}),
            ("bad JBD2 identity", data, change_jbd(log, sb, 48), {}),
            ("foreign owner", data, change_jbd(log, sb, 256), {}),
            ("multiple owners", data, change_jbd(log, sb, 64, 2), {}),
            ("pending replay", data, change_jbd(log, sb, 28, 4), {}),
            ("wrong first", data, change_jbd(log, sb, 20, 1), {}),
            ("commit checksum", data, change(log, commit+16), {}),
            ("log read gap", data, log, dict(log_gap=sb+400))]:
        r, b = job(exe, main, other, *HISTORY, **kw)
        assert not b, (label, [len(x) for x in b])
        fs, = r["filesystems"]
        assert fs["status"] == "partial" and any(
            e["check"] == "external journal" for e in fs["issues"]), (label, fs)
        if label == "mismatched user":
            assert "user" in fs["issues"][0]["reason"]
    # Even when the wrong log was attached, the unrelated current file survives.
    r, b = job(exe, data, alternate, "--include-live")
    assert truth()["live"] in b and truth()["alpha"] not in b and truth()["sparse"] not in b
    assert all("snapshot" not in c["file"]["key"] for c in r["candidates"])
    # Independent physical reads in the data member cannot be replaced by
    # the bytes from the same offset of the companion device.
    at = found["alpha"]["file"]["runs"][0]["physical"]
    r, b = job(exe, data, log, *HISTORY, "--allow-partial", data_gap=at+33)
    x, = [c for c in r["candidates"] if c["file"]["size"] == 15099]
    assert x["readable"] == 15099-73 and sum(map(len, b)) == 47966-73
    assert [(p["offset"],p["length"]) for p in x["content"] if p["state"]=="missing"] == [(33,73)]
    assert truth()["brief"] in b
    print("ET05 14 journal faults, independent live file and 73-byte primary loss")


def roles(exe, data, log):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        manifest_path = root/"manifest"
        spec = manifest(root, data, log)
        work, out = root/"work", root/"out"
        work.mkdir()
        out.mkdir()
        def reject(*extra):
            manifest_path.write_text(json.dumps(spec))
            cli(exe, "plan", "--storage", manifest_path, "--work", work, "--output", out,
                "--driver", "ext4", *extra, fail=True)
            assert not list(work.iterdir()) and not list(out.iterdir())
        reject("--allocation-member", "wal", "--inspect-allocation", "0:1024")
        reject("--driver", "lucene")
        spec["attachments"][0]["role"] = "metadata"
        spec["members"][1]["role"] = "metadata"
        reject()
        spec["members"][1]["role"] = ROLE
        spec["attachments"][0]["role"] = ROLE
        spec["members"].append(member(root, "other", log, role=ROLE))
        spec["attachments"].append(dict(id="other-wal", role=ROLE, view="other"))
        reject()
    print("ET05 refused journal as allocation domain, carving target, wrong role or duplicate logs")


def allocation(exe, data, log, alternate, start):
    opts = ["--inspect-allocation", f"{start}:4096"]
    r, b = job(exe, data, log, *opts, "--allocation-history")
    a = checked(r, "ext4", start, 4096)
    assert not b and a["status"] == "completed" and a["free_bytes"] == 4096
    assert any(x["kind"] == "release" and x["source"].startswith("JBD2 transaction")
               and data[1232:1248].hex() in x["at"]["timeline"]
               for x in a["evidence"]), a["evidence"]
    r, b = job(exe, data, alternate, *opts, "--allocation-history")
    a = checked(r, "ext4", start, 4096)
    assert not b and a["free_bytes"] == 4096 and a["status"] == "partial"
    assert any(x["kind"] == "history_unknown" for x in a["evidence"])
    assert not any(x["kind"] == "release" for x in a["evidence"])
    r, b = job(exe, data, alternate, *opts, "--max-read", 262144)
    a = checked(r, "ext4", start, 4096)
    assert a["status"] == "completed" and a["free_bytes"] == 4096
    print("ET05 primary free block and logged release, mismatch withheld only history")


def main(exe):
    for bs in (1024, 2048, 4096):
        data, log = create(bs)
        r, b = job(exe, data, log, *HISTORY)
        found = check_deleted(r, b, log)
        assert sum(map(len, b)) == 47966
        print("ET05", bs, "three deletions", sum(map(len,b)), "bytes, inline offsets verified on log")
    alternate = create(4096)[1]
    roles(exe, data, log)
    allocation(exe, data, log, alternate, found["alpha"]["file"]["runs"][0]["physical"])
    faults(exe, data, log, alternate, found)
    r, b = job(exe, data, log, *HISTORY, sliced=True)
    check_deleted(r, b, log, sliced=True)
    r, b = job(exe, data, log, *HISTORY, raid=True)
    check_deleted(r, b, log, raid=True)
    print("ET05 external slice and MD RAID1 with secondary journal")


if __name__ == "__main__":
    if (not __debug__ or os.environ.get("DRE_REMOTE_LAB") != "1" or
            os.environ.get("DRE_PRIVATE_MOUNT") != "1" or os.geteuid() == 0):
        raise SystemExit("Use the designated lab as its unprivileged test user")
    main(Path(sys.argv[1]).resolve())

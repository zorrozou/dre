"""Real, unmounted ext4/JBD2 pairs. No paths or devices accepted by the creator."""
import hashlib
import json
import os
import re
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

from acceptance import cli, digest
from allocation import checked
from extmeta import block_size, crc, fix_super, fix_inode, inode, inode_seed, put16, put32, u32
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


def check_deleted(r, bodies, log, *, sliced=False, raid=False, names=True):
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
        if names:
            link, = c["file"]["links"]
            assert link["path"] == "logs/"+name, link
            assert not link["proven"] and link["visibility"] == "deleted"
            assert link["reason"].startswith("inline directory inode"), link
        assert c["grade"] == "mapped" and c["file"]["status"] == "deleted"
        assert c["file"]["key"]["snapshot"].startswith("jbd2-")
        assert any(e["check"] == "external journal" and e["result"] == "bound" and
                   "member wal" in e["reason"] for e in c["evidence"])
        assert any(e["check"]=="external terminal inode" and e["result"]=="matched" for e in c["evidence"])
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


def hints(c):
    return [x for x in c["file"].get("links", [])
            if x["reason"].startswith("inline directory inode")]


def break_inline(data, log, parent, seq, pos, fault):
    # The new directory page still has a valid inode checksum and JBD2
    # data + descriptor checksums. Only directory semantics are wrong.
    bs = block_size(data)
    buf = bytearray(log)
    target, off = divmod(inode(data, parent), bs)
    base = pos*bs+off
    assert u32(buf, base+32) & 0x10000000
    assert u32(buf, base+40) == 2
    if fault == "parent":
        put32(buf, base+40, 9)
    elif fault == "span":
        put16(buf, base+48, 60)  # first area only contains 56 bytes
    else:
        raise AssertionError(fault)
    put16(buf, base+124, 0)
    put16(buf, base+130, 0)
    chk = crc(buf[base:base+512], inode_seed(data, parent))
    put16(buf, base+124, chk & 65535)
    put16(buf, base+130, chk >> 16)
    seed = crc(log[bs*2+48:bs*2+64])
    desc = max(at for at in range(pos)
               if be(buf, at*bs) == 0xc03b3998 and be(buf, at*bs+4) == 1 and be(buf, at*bs+8) == seq)
    tag = desc*bs+12
    for _ in range(desc+1, pos):
        tag += 16 if be(buf, tag+4)&2 else 32
    assert be(buf, tag) == target
    tag_seed = crc(struct.pack(">I", seq), seed)
    struct.pack_into(">I", buf, tag+12, crc(buf[pos*bs:(pos+1)*bs], tag_seed))
    end = (desc+1)*bs
    struct.pack_into(">I", buf, end-4, 0)
    struct.pack_into(">I", buf, end-4, crc(buf[desc*bs:end], seed))
    return bytes(buf)


def inline_names(exe):
    data, log = create("names")
    r, b = job(exe, data, log, *HISTORY)
    files = check_deleted(r, b, log, names=False)
    a = files["alpha"]
    names = hints(a)
    assert {x["path"] for x in names} == {"logs/renamed-after-sync", "logs/second-link-to-alpha"}
    assert len(a["file"]["links"]) == len(names) == 2
    assert all(not x["proven"] for x in names)
    assert hints(files["brief"])[0]["path"] == "logs/brief"
    assert hints(files["sparse"])[0]["path"] == "logs/sparse"
    parent, seq, pos = map(int, re.findall(r"\d+", names[0]["reason"]))
    target = int(a["file"]["key"]["snapshot"].split("-")[1], 16)
    assert target > seq, (target, seq)
    # The incoming plan can require a proven directory, which these
    # historical names cannot provide.
    r, b = job(exe, data, log, *HISTORY, "--directory", "logs")
    assert not b and r["summary"]["delivered"] == 0
    for fault in ["parent","span"]:
        changed = break_inline(data, log, parent, seq, pos, fault)
        r, b = job(exe, data, changed, *HISTORY)
        bad = check_deleted(r, b, changed, names=False)
        assert not hints(bad["alpha"]) and not hints(bad["brief"])
        # This file is tied to an earlier point in the same journal.
        assert hints(bad["sparse"])[0]["path"] == "logs/sparse"
    for shift in [100, 144]:
        data2 = change(data, inode(data, parent)+shift)
        fix_inode(data2, parent)
        r, b = job(exe, data2, log, *HISTORY)
        bad = check_deleted(r, b, log, names=False)
        assert not any(hints(c) for c in bad.values())
    print("ET08 inline directory, two aliases after rename, older name isolated, grant, parent,"
          " crossing, generation and birth checked")



def terminal(exe, data, log, found):
    # UUID, generation, timestamps and link count are insufficient to pair
    # independent members. Keep every inode valid, damage one instance only.
    samples = truth()
    del samples["live"]
    for name in ("alpha","brief","sparse"):
        key = found[name]["file"]["key"]
        number = int(key["object"])
        pos = inode(data,number)
        size = struct.unpack_from("<H",data,1024+88)[0]
        assert size == 512
        body = samples[name]
        option = f"{number}:{key['generation']}:{len(body)}:{digest(body)}"
        expected = sorted(v for n,v in samples.items() if n!=name)
        for byte in (2,152,size-1):
            changed = change(data,pos+byte)
            fix_inode(changed,number)
            r,b = job(exe,changed,log,*HISTORY)
            assert sorted(b)==expected,(byte,name,list(map(len,b)))
            rejected, = [c for c in r["candidates"] if c["file"]["key"]["object"]==str(number)]
            assert any(e["check"]=="external terminal inode" and e["result"]=="conflict"
                       for e in rejected["evidence"])
            if name!="brief":
                rr,x = job(exe,changed,log,*HISTORY,"--expect-extent-sha256",option)
                assert not x and any(e["check"]=="external terminal inode" and e["result"]=="conflict"
                                     for e in rr["filesystems"][0]["issues"])
    print("ET05a.2 terminal slot",block_size(data),"nine individual mismatches, six matching digests excluded",flush=True)



def terminal_restarts(exe,data,log,found):
    from restart import Job, compare

    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    # An apparently good plaintext digest must never revive an excluded
    # inode. Exercise the neighbouring slots after a killed scan as well.
    number = int(found["alpha"]["file"]["key"]["object"])
    buf = change(data,inode(data,number)+152)
    fix_inode(buf,number)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = manifest(root,bytes(buf),log,raid=True,sliced=True)
        ref = None
        for stage in ("direct","probe","filesystem-batch","validated","writing","published"):
            j = Job(exe,Path(worker),root/stage,spec,("--driver","ext4"))
            plan = j.plan(*HISTORY,"--allow-partial")
            if stage=="direct":
                j.call("run",plan)
            else:
                j.stop(plan,stage)
                j.call("resume",plan)
            report = j.report(plan)
            assert sorted(j.files(plan,report))==sorted(truth()[k] for k in ("brief","sparse"))
            if ref is None:
                ref = report
            compare(report,ref)
            j.call("resume",plan)
            compare(j.report(plan),ref)
    print("ET05a.2 RAID1, sliced journal, conflicting slot isolated across five exits",flush=True)


def main(exe):
    inline_names(exe)
    for bs in (1024, 2048, 4096):
        data, log = create(bs)
        r, b = job(exe, data, log, *HISTORY)
        found = check_deleted(r, b, log)
        terminal(exe,data,log,found)
        assert sum(map(len, b)) == 47966
        for name in ("alpha","sparse","brief"):
            key = found[name]["file"]["key"]
            body = truth()[name]
            option = f"{key['object']}:{key['generation']}:{len(body)}:{digest(body)}"
            result,files = job(exe,data,log,*HISTORY,"--expect-extent-sha256",option)
            assert files==([] if name=="brief" else [body])
            if files:
                assert result["receipts"][0]["sha256"]==digest(body)
        print("ET06b.4 external",bs,"two extents, inline excluded")
        print("ET05", bs, "three deletions", sum(map(len,b)), "bytes, inline offsets verified on log")
    terminal_restarts(exe,data,log,found)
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

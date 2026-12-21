"""Controlled Linux MD metadata, written without an array or block device."""
import copy
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

from acceptance import cli, digest

MIB = 1 << 20
DEVICE = 8 * MIB
START = MIB
USABLE = 6 * MIB
UUID = bytes.fromhex("11223344556677889abcdef0fedcba98")


def put(b, offset, fmt, *values):
    struct.pack_into("<" + fmt, b, offset, *values)


def seal(b, size, offset):
    put(b, offset, "I", 0)
    padded = b[:size] + bytes(-size % 4)
    total = sum(v for v, in struct.iter_unpack("<I", padded))
    put(b, offset, "I", (total + (total >> 32)) % 2**32)


def header(index, version="1.2", events=37, level=5, count=3, roles=None,
           unit=65536, layout=2, ident=UUID, clean=True, flags=0, data=USABLE,
           span=DEVICE, start=None, generation=1, dev_id=None, component=None,
           recovery=None, reshape=None):
    component = data if component is None else component
    b = bytearray(4096)
    roles = list(range(count)) if roles is None else roles
    if version == "0.90":
        at = (span // 65536 - 1) * 65536
        ids = struct.unpack(">4I", ident)
        put(b, 0, "13I", 0xa92b4efc, 0, 90, 3, 0, ids[0], 1700000000+generation,
            level, component//1024, len(roles), count, 9, 0)
        put(b, 52, "3I", *ids[1:])
        put(b, 128, "6I", 1700000010, int(clean), count, count, 0, len(roles)-count)
        put(b, 156, "QQI", events, events, 0xffffffff)
        put(b, 256, "II", layout, unit)
        for i, slot in enumerate(roles):
            put(b, 512+i*128, "5I", i, 8, i*16+1, slot, 6 if slot < count else 0)
        b[3968:] = b[512+128*index:640+128*index]
        seal(b, 4096, 152)
        return at, b
    at = {"1.0": (span//4096-2)*4096, "1.1": 0, "1.2": 4096}[version]
    start = (0 if version == "1.0" else START) if start is None else start
    put(b, 0, "3I", 0xa92b4efc, 1, flags)
    b[16:32] = ident
    b[32:40] = b"dre-test"
    put(b, 64, "QiiQII", 1700000000+generation, level, layout, component//512, unit//512, count)
    if reshape is not None:
        level2, pos, delta, layout2, chunk2, shift = reshape
        put(b, 100, "iQiIIi", level2, pos, delta, layout2, chunk2//512, shift//512)
    put(b, 128, "4QI", start//512, data//512, at//512, 0 if recovery is None else recovery//512, index)
    b[168:184] = (100 + (index if dev_id is None else dev_id)).to_bytes(16, "big")
    put(b, 192, "3QII", 1700000010, events, 2**64-1 if clean else 0, 0, len(roles))
    put(b, 256, "H"*len(roles), *roles)
    seal(b, 256+len(roles)*2, 216)
    return at, b


def disk(root, name, number, version="1.2", damage=False, **params):
    path = root / name
    at, b = header(number, version, **params)
    if damage:
        b[202] ^= 1
    with path.open("xb") as f:
        f.truncate(params.get("span", DEVICE))
        f.seek(at)
        f.write(b)
    path.chmod(0o400)
    return path


def examine(path):
    proc = subprocess.run(["mdadm", "--examine", path], capture_output=True, text=True,
                          env={**os.environ, "LC_ALL": "C"}, timeout=12)
    if proc.returncode:
        raise RuntimeError((proc.returncode, proc.stderr[-512:]))
    return proc.stdout


def inspect(exe, root, members, extra=(), fail=False):
    with tempfile.TemporaryDirectory(dir=root) as jobdir:
        private = Path(jobdir)
        work, target, plan = private / "work", private / "out", private / "plan"
        work.mkdir()
        target.mkdir()
        plan.write_text(json.dumps(dict(members=members)))
        args = ["plan", "--storage", plan, "--inspect-md", "--work", work,
                "--output", target, *extra]
        p = cli(exe, *args)
        plan.write_text(json.dumps(dict(members=members[::-1])))
        assert p == cli(exe, *args)
        plan.write_text(json.dumps(p))
        job = p["id"]
        auth = ("--plan", plan, "--approve", job)
        s = cli(exe, "run", *auth, fail=fail)
        assert not list(target.iterdir())
        if fail:
            return
        assert s["delivered"] == s["written"] == s["scanned"] == 0
        before = cli(exe, "query", "--work", work, "--job", job)
        assert before["summary"] == s
        assert not before["receipts"] and not before["candidates"]
        cli(exe, "resume", *auth)
        after = cli(exe, "query", "--work", work, "--job", job)
        assert before["md"] == after["md"]
        return s, before["md"]


def metadata(exe):
    for ver in ("0.90", "1.0", "1.1", "1.2"):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            members = []
            for i, number in enumerate([2, 0, 1]):
                path = disk(root, "unrelated-"+str(i), number, ver, roles=[2, 0, 1])
                s = examine(path)
                assert " - correct" in s and "11223344:55667788:9abcdef0:fedcba98" in s
                assert "raid5" in s and "Events : 37" in s
                if ver != "0.90":
                    assert "Active device " + str([2, 0, 1][number]) in s
                    if ver != "1.0":
                        assert "Data Offset : 2048 sectors" in s
                members.append(dict(id="m"+str(i), path=str(path)))
            s, inv = inspect(exe, root, members)
            assert s["status"] == "completed" and s["read_bytes"] == 49152, s
            assert inv["status"] == "consistent" and s["md_arrays"] == 1
            a = inv["arrays"][0]
            assert a["events"] == 37 and a["array"] == UUID.hex() and a["clean"]
            assert a["members"] == ["m2", "m0", "m1"]
            assert a["chunk"] == 65536 and a["layout"] == 2 and a["level"] == 5
            for m in inv["inputs"]:
                valid = [p for p in m["probes"] if p["status"] == "valid"]
                assert len(valid) == 1 and valid[0]["version"] == ver
                r = valid[0]["record"]
                assert r["number"] == [2, 0, 1][int(m["id"][-1])]
                assert r["slot"] == a["members"].index(m["id"])
                assert r["data"]["offset"] == (0 if ver in ("0.90", "1.0") else START)
            inspect(exe, root, members, ["--max-read", 49151], fail=True)
    print("MD 0.90 and 1.x, mdadm, role permutations, 49152-byte inventory, budgets and replay passed", flush=True)


def rejects(exe):
    cases = {
        "old": dict(events=36), "spare": dict(roles=[0,1,65535]),
        "bad": dict(damage=True), "dirty": dict(clean=False),
        "unknown": dict(flags=1 << 28), "reshape": dict(flags=4),
        "rebuilding": dict(flags=2), "clone": dict(dev_id=0),
        "divergent": dict(layout=0), "epoch": dict(generation=2),
        "another": dict(ident=bytes(range(16))), "same-slot": dict(),
        "mixed": dict(), "unreadable": dict(),
    }
    for mode, options in cases.items():
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            paths = [disk(root,"a",0), disk(root,"b",1),
                     disk(root,"c",0 if mode == "same-slot" else 2, **options)]
            if mode == "mixed":
                path = paths[2]
                path.chmod(0o600)
                at, b = header(2, "1.0")
                with path.open("r+b") as stream:
                    stream.seek(at)
                    stream.write(b)
                path.chmod(0o400)
            members = [dict(id=p.name, path=str(p)) for p in paths]
            if mode == "unreadable":
                members[2]["gaps"] = [dict(offset=4120, length=16)]
            before = [digest(p.read_bytes()) for p in paths]
            s, inv = inspect(exe, root, members)
            assert before == [digest(p.read_bytes()) for p in paths]
            assert s["status"] == "partial", (mode,s)
            a = next(x for x in inv["arrays"] if x["array"] == UUID.hex())
            if mode == "another":
                assert len(inv["arrays"]) == 2
            if mode == "mixed":
                assert inv["inputs"][2]["status"] == "ambiguous"
            if mode in ("clone","same-slot","mixed","divergent","epoch"):
                assert a["status"] == "ambiguous" and "c" not in a["members"], (mode, a)
                if mode in ("clone","same-slot"):
                    assert a["members"] == ["","b",""]
            elif mode in ("dirty","reshape","unknown"):
                assert not a["clean"] if mode == "dirty" else a["status"] == "unsupported"
            else:
                assert a["status"] == "degraded" and a["members"] == ["a","b",""], (mode, a)
            if mode in ("old","spare","rebuilding"):
                assert a["excluded"] == ["c"]
            if mode in ("bad","unreadable"):
                assert inv["inputs"][2]["status"] == ("invalid" if mode == "bad" else "unavailable")
    print("MD 14 stale, spare, damage, state, clone, geometry, dual metadata and missing-window cases passed", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.geteuid() == 0:
        raise SystemExit("Requires the isolated non-root lab")
    exe = Path(sys.argv[1]).resolve()
    metadata(exe)
    rejects(exe)

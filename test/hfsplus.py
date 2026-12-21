"""Independent HFS+ / HFSX fixtures, known data forks, resource forks and damage."""
import hashlib
import json
import os
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

from acceptance import cli
from allocation import inspect
from selectfiles import Job

PREFIX = "Box/Folder/"


def u16(b, i):
    return struct.unpack_from(">H", b, i)[0]


def u32(b, i):
    return struct.unpack_from(">I", b, i)[0]


def raw_nodes(raw, fork):
    # Only the controlled fixtures have single-extent trees.
    assert u32(raw, 1024+fork+12) == u32(raw, 1024+fork+20)
    base = u32(raw, 1024+fork+16)*u32(raw, 1064)
    size = u16(raw, base+32)
    node = u32(raw, base+24)
    seen = set()
    while node:
        assert node not in seen
        seen.add(node)
        start = base+node*size
        count = u16(raw, start+10)
        for i in range(count):
            offset = start+u16(raw, start+size-2*(i+1))
            end = start+u16(raw, start+size-2*(i+2))
            dat = offset+2+u16(raw, offset)
            yield offset, dat, end
        node = u32(raw, start)


def relocate(raw, donor="donor", target="single"):
    raw = bytearray(raw)
    files = {}
    for off, key, end in raw_nodes(raw, 272):
        if u16(raw, key) == 2:
            files[raw[off+8:key].decode("utf-16-be")] = key
    src = files[donor]+88
    dst = files[target]+168
    assert raw[dst:dst+80] == bytes(80)
    raw[dst:dst+80] = raw[src:src+80]
    raw[src:src+80] = bytes(80)
    return bytes(raw)


def with_forks(raw):
    raw = relocate(raw)
    raw = relocate(raw, "part055", "twin")
    raw = bytearray(relocate(raw, "B", "A"))
    files = {}
    for off, key, end in raw_nodes(raw, 272):
        if u16(raw, key) == 2:
            files[raw[off+8:key].decode("utf-16-be")] = u32(raw, key+8)
    assert files["B"] == files["A"]+1
    edited = 0
    for off, key, end in raw_nodes(raw, 192):
        if u32(raw, off+4) == files["B"]:
            raw[off+2] = 255
            struct.pack_into(">I", raw, off+4, files["A"])
            edited += 1
    assert edited >= 4
    return bytes(raw)

def checked(raw):
    with tempfile.NamedTemporaryFile() as image:
        image.write(raw)
        image.flush()
        p = subprocess.run(["fsck.hfsplus", "-fn", image.name], capture_output=True,
                           timeout=60, check=True)
        assert b"appears to be OK" in p.stdout+p.stderr


def image(kind):
    if os.getenv("DRE_PRIVATE_MOUNT") != "1" or os.getenv("DRE_REMOTE_LAB") != "1" or os.geteuid() == 0:
        raise RuntimeError("isolated remote lab only")
    recipe = Path(__file__).with_name("create-hfsplus.sh").read_bytes()
    p = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                        "/bin/bash", "-s", "--", kind], input=recipe, capture_output=True,
                       timeout=120, check=True)
    assert len(p.stdout) == 64 << 20 and b"appears to be OK" in p.stderr
    return p.stdout


def patched(raw, binary):
    out = with_forks(raw)
    if binary:
        # The generated names have equal key lengths. Change the binary
        # tree's exact catalog name, corresponding thread and any index copy.
        prior = "Cafz".encode("utf-16-be")
        assert 2 <= out.count(prior) <= 4
        out = out.replace(prior, "Café".encode("utf-16-be"))
    checked(out)
    return out


def truth(binary, forks):
    data = {"empty": b"", "文件-数据": b"archive"*2052, "Cafe\u0301": b"accent",
            "single": b"sample"*81, "twin": b"sample"*81, "Upper": b"UPPER",
            "donor": hashlib.shake_256(b"resource").digest(4129)}
    if binary:
        data["upper"] = b"lower"
        data["Café" if forks else "Cafz"] = b"distinct"
    for j in range(76):
        data[f"part{j:03}"] = bytes([j+1])*(j+11)
    for name in ["A", "B"]:
        data[name] = b"".join(hashlib.shake_256(name.lower().encode()+bytes([j])).digest(
            4096 if j < 36 else 783) for j in range(37))
    known = {}
    if forks:
        for k, dest in [("part055", "twin"), ("donor", "single"), ("B", "A")]:
            known[dest, "resource"] = data[k]
            data[k] = b""
    known.update({(name, ""): body for name, body in data.items()})
    return known


def run(exe, raw, *args, live=True):
    with tempfile.TemporaryDirectory() as tmp:
        a = ["--include-live"] if live else []
        return Job(exe, Path(tmp).resolve(), "hfsplus", raw).run(*a, *args)


def identify(item):
    obj = item["file"]
    link, = obj["links"]
    assert link["path"].startswith(PREFIX)
    return link["path"][len(PREFIX):], obj["key"].get("stream", "")


def match(r, bodies, raw, known):
    items = r["candidates"] or []
    by_id = {c["id"]: c for c in items}
    assert len(items) == len(by_id) == len(known) == len(bodies), (len(items), len(bodies), len(known))
    seen = set()
    for receipt, body in zip(r["receipts"], bodies, strict=True):
        c = by_id[receipt["candidate_id"]]
        key = identify(c)
        assert c["file"]["links"][0]["proven"] and c["grade"] == "mapped" and c["file"]["status"] == "live"
        assert key not in seen and body == known[key], key
        seen.add(key)
        end = 0
        for run in c["file"].get("runs") or []:
            assert run["offset"] == end and run["state"] == "data"
            target = run["physical"]
            n = run["length"]
            assert body[end:end+n] == raw[target:target+n]
            end += n
        assert end == len(body)
    assert seen == known.keys()
    return {identify(c): c for c in items}


def patch(raw, off, new=None):
    changed = bytearray(raw)
    if new is None:
        changed[off] ^= 1
    else:
        changed[off:off+len(new)] = new
    return bytes(changed)


def reject(exe, raw, *flags):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        task = Job(exe, root, "hfsplus", raw)
        plan = task.plan("--include-live", *flags)
        path = root / "plan.json"
        path.write_text(json.dumps(plan))
        cli(exe, "run", "--plan", path, "--approve", plan["id"], fail=True)
        assert not [f for f in task.out.rglob("*") if f.is_file()]


def remove_middle(raw, start):
    # Keep a valid leaf slot table and update its entry count, but delete
    # a middle overflow key. A later independently keyed interval survives.
    base = u32(raw, 1024+192+16)*4096
    page = u16(raw, base+32)
    assert u16(raw, base+14) == 1
    leaf = base+page*u32(raw, base+16)
    rows = [raw[off:end] for off, _, end in raw_nodes(raw, 192) if off != start]
    assert len(rows) == u16(raw, leaf+10)-1
    data = bytearray(raw)
    data[leaf+14:leaf+page] = bytes(page-14)
    struct.pack_into(">I", data, base+20, len(rows))
    struct.pack_into(">H", data, leaf+10, len(rows))
    cursor = 14
    for i, row in enumerate(rows+[b""]):
        struct.pack_into(">H", data, leaf+page-2-2*i, cursor)
        data[leaf+cursor:leaf+cursor+len(row)] = row
        cursor += len(row)
    return bytes(data)


def failures(exe, raw, items, known):
    key = "A", "resource"
    target = items[key]
    cnid = int(target["file"]["key"]["object"])
    ext = [off for off, at, _ in raw_nodes(raw, 192)
           if u32(raw, off+4) == cnid and raw[off+2] == 255 and u32(raw, off+8) == 16]
    assert len(ext) == 1
    partial = remove_middle(raw, ext[0])
    r, bodies = run(exe, partial, "--allow-partial")
    curr = {identify(c): c for c in r["candidates"]}
    assert curr[key]["grade"] == "partial"
    assert curr["A", ""]["readable"] == len(known["A", ""])
    count = 0
    for receipt, b in zip(r["receipts"], bodies, strict=True):
        if receipt["candidate_id"] != target["id"]:
            continue
        off = receipt["logical"]["offset"]
        assert off == (count if count < 16*4096 else count+8*4096)
        assert b == known[key][off:off+len(b)]
        count += len(b)
    assert count == len(known[key])-8*4096
    start = target["file"]["runs"][19]["physical"]
    r, b = run(exe, raw, "--gap", f"{start+100}:73")
    assert len(b) == len(known)-1
    damaged, = [c for c in r["candidates"] if c["grade"] == "partial"]
    assert identify(damaged) == key and damaged["readable"] == len(known[key])-73
    print("HF01 missing overflow 32768 resource remainder", count, "independent data and 73-byte gap", flush=True)

    allocation = u32(raw, 1024+112+16)*4096
    bit = start//4096
    where = allocation+bit//8
    mask = 128 >> (bit%8)
    assert raw[where] & mask
    a = inspect(exe, raw, "hfsplus", 0, len(raw))
    assert a["free_bytes"] == u32(raw, 1024+48)*4096
    clear = patch(raw, where, bytes([raw[where] ^ mask]))
    r, b = run(exe, clear)
    damaged, = [c for c in r["candidates"] if c["grade"] == "partial"]
    assert identify(damaged) == key and damaged["readable"] == len(known[key])-4096
    assert len(b) == len(known)-1
    a = inspect(exe, raw, "hfsplus", start-32768, 65536, "--gap", f"{where}:1")
    assert a["unknown_bytes"] == 8*4096
    print("HF01 free count, one allocation conflict, one byte gap isolated to eight blocks", flush=True)

    rows = {u32(raw, at+8): at for off, at, _ in raw_nodes(raw, 272) if u16(raw, at) == 2}
    thread, = [at for off, at, _ in raw_nodes(raw, 272)
               if u16(raw, at) == 4 and u32(raw, off+2) == cnid]
    stale = patch(raw, thread+7)
    r, b = run(exe, stale)
    assert len(b) == len(known)
    unknown = [identify(c) for c in r["candidates"] if not c["file"]["links"][0]["proven"]]
    assert sorted(unknown) == [("A", ""), ("A", "resource")]
    r, b = run(exe, stale, "--directory", "Box")
    assert len(b) == len(known)-2
    assert known["A", ""] not in b and known[key] not in b
    # Make the resource fork alias the first block of the data fork.
    at = rows[cnid]
    conflict = patch(raw, at+168+16, raw[at+88+16:at+88+20])
    r, b = run(exe, conflict)
    assert len(b) == len(known)-2 and not [c for c in r["candidates"] if identify(c)[0] == "A"]
    protected = patch(raw, at+168+16, struct.pack(">I", 1))
    r, b = run(exe, protected)
    assert len(b) == len(known)-1 and known[key] not in b
    print("HF01 stale thread revoked both directory grants, shared block and system file alias rejected", flush=True)

    cat = u32(raw, 1024+272+16)*4096
    size = u16(raw, cat+32)
    index = cat+u32(raw, cat+16)*size
    leaf = cat+u32(raw, cat+24)*size
    assert raw[index+8] == 0 and raw[leaf+8] == 255
    for where in [cat+23, cat+248, index+19, leaf+7, leaf+size-1, leaf+size-3]:
        reject(exe, patch(raw, where))
    reject(exe, raw, "--gap", f"{leaf+121}:1")
    for where in [1024+3, 1024+6, 1024+40, len(raw)-1024+111]:
        r, b = run(exe, patch(raw, where))
        assert not b and r["filesystems"][0]["status"] == "unsupported"
    print("HF01 six structural faults, missing leaf byte and four header failures stopped delivery", flush=True)


def positive(exe, raw, kind):
    binary = kind == "binary"
    for recipe in [False, True]:
        sample = patched(raw, binary) if recipe else raw
        known = truth(binary, recipe)
        r, bodies = run(exe, sample)
        assert not r["filesystems"][0].get("issues")
        items = match(r, bodies, sample, known)
        assert len(items["A", ""]["file"]["runs"]) == 37
        if recipe:
            assert len(items["A", "resource"]["file"]["runs"]) == 37
            assert items["single", ""]["id"] != items["twin", ""]["id"]
            for name in ["A", "single", "twin"]:
                assert items[name, ""]["file"]["key"]["object"] == items[name, "resource"]["file"]["key"]["object"]
                assert items[name, ""]["id"] != items[name, "resource"]["id"]
            chosen = items["A", "resource"]
            r2, b2 = run(exe, sample, "--candidate", chosen["id"])
            assert b2 == [known["A", "resource"]]
            assert r2["receipts"][0]["candidate_id"] == chosen["id"]
            if binary:
                for name in ("Upper", "upper", "Cafe\u0301", "Café"):
                    tag = items[name, ""]["id"]
                    restricted, one = run(exe, sample, "--candidate", tag)
                    assert one == [known[name, ""]] and restricted["receipts"][0]["candidate_id"] == tag
                both = run(exe, sample, "--object", chosen["file"]["key"]["object"])[1]
                assert sorted(both) == sorted([known["A", ""], known["A", "resource"]])
        print("HF01", kind, "both" if recipe else "plain", len(items),
              "forks", sum(map(len, bodies)), "bytes and physical mappings", flush=True)
    if kind == "plus":
        assert not run(exe, sample, live=False)[1]
        assert not run(exe, sample, "--directory", "box")[1]
        match(*run(exe, sample, "--directory", "Box"), sample, known)
        return sample, items, known


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("enable assertions")
    exe = Path(sys.argv[1]).resolve()
    for name in ("plus", "small", "binary"):
        case = positive(exe, image(name), name)
        if case:
            failures(exe, *case)

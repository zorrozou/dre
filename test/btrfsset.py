"""Compares kernel-created multi-device files and retained snapshot versions."""
from pathlib import Path
import hashlib
import os
import subprocess
import sys
import tempfile

from btrfs import verify
from storage import storage_job

SIZE = 192 << 20


def pair(root, profile):
    recipe = Path(__file__).with_name("create-btrfs-set.sh")
    with (root / "images").open("xb") as stream:
        subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                        "/bin/bash", "-s", "--", profile],
                       input=recipe.read_bytes(), stdout=stream, check=True, timeout=180)
    assert (root / "images").stat().st_size == 2 * SIZE
    with (root / "images").open("rb") as stream:
        return stream.read(SIZE), stream.read(SIZE)


def original(compressed=False):
    expected = {"raw": hashlib.shake_256(b"no-sum").digest(16384)}
    old = hashlib.shake_256(b"first").digest(292011)
    if compressed == "lzo":
        old = (old[:384]*800)[:292011]
    elif compressed:
        old = (old[:4096] * 72)[:292011]
    current = old[:65536] + hashlib.shake_256(b"new").digest(12288) + old[77824:]
    for prefix in ("home/", "before/"):
        expected[prefix + "report"] = old if prefix == "before/" else current
        expected[prefix + "sparse"] = b"A"*4096 + bytes(63*4096) + b"last"
        expected[prefix + "reserved"] = bytes(192*1024)
        expected[prefix + "short"] = b"changed" if prefix == "home/" else b"inline"*9
        for n in (0, 50, 100, 150):
            expected[prefix + ("dir%03d/value" % n)] = bytes([n+1])*23
    expected["before/deleted"] = hashlib.shake_256(b"previous").digest(9123)
    return expected


def run(exe, left, right, *more, missing=None):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        inputs = []
        for i, data in enumerate([left, right]):
            spec = dict(id=("east", "west")[i])
            if data is None:
                spec["missing_bytes"] = SIZE
            else:
                p = root / spec["id"]
                p.write_bytes(data)
                p.chmod(0o400)
                spec["path"] = str(p)
            if i:
                spec["role"] = "btrfs"
            if missing and i in missing:
                spec["gaps"] = [dict(offset=missing[i], length=1)]
            inputs.append(spec)
        manifest = dict(members=inputs, views=[], target="east",
                        attachments=[dict(id="second", role="btrfs", view="west")])
        return storage_job(exe, root, manifest, ["--driver", "btrfs", "--include-live", *more])


def index(report):
    return {link["path"]: item for item in report.get("candidates") or []
            for link in item["file"]["links"]}


def complete(exe, a, b, *extra, prefix="", missing=None, compressed=False):
    r, bodies = run(exe, a, b, *extra, missing=missing)
    expect = original(compressed)
    verify(r, bodies, expect, prefix)
    paths = index(r)
    assert len(paths) == 20
    before, home = paths["before/report"], paths["home/report"]
    old, now = before["file"]["key"], home["file"]["key"]
    assert old["object"] == now["object"] and old["generation"] == now["generation"]
    assert old["snapshot"] != now["snapshot"] and old["tree"] != now["tree"]
    assert before["id"] != home["id"]
    assert "before/deleted" in paths and "home/deleted" not in paths
    assert any(k["result"] == "no-data-checksum" for k in paths["raw"]["evidence"])
    for sub in ["before/", "home/"]:
        s = paths[sub+"sparse"]
        assert [r["length"] for r in s["file"]["runs"]] == [4096, 63*4096, 4]
        assert s["file"]["runs"][1]["state"] == "known_zero"
        assert paths[sub+"reserved"]["file"]["runs"][0]["state"] == "known_zero"
    if b is None:
        assert r["filesystems"][0]["status"] == "partial"
    return paths


def flip(data, position):
    return data[:position] + bytes([data[position] ^ 255]) + data[position+1:]


def provenance(candidate, logical):
    x, = [piece for piece in candidate["content"]
          if piece["offset"] <= logical < piece["offset"] + piece["length"]]
    return x.get("source_id"), x.get("physical", 0)+logical-x["offset"]


def partial(r, bodies, compressed=False):
    idx = index(r)
    expect = original(compressed)
    by_id = {idx[path]["id"]: data for path, data in expect.items()}
    assert len(by_id) == len(expect)
    for receipt, body in zip(r["receipts"], bodies, strict=True):
        a = receipt["logical"]["offset"]
        assert body == by_id[receipt["candidate_id"]][a:a+len(body)]
    assert sum(map(len, bodies)) == sum(idx[k]["readable"] for k in expect)
    return idx


def mirrors(exe, a, b):
    base = complete(exe, a, b)
    complete(exe, b, a)
    complete(exe, a, None)
    complete(exe, b, None)
    complete(exe, a, b, "--directory", "before", prefix="before/")
    current, snapshot = base["home/report"], base["before/report"]
    for at in (0, 65535, 77824, 292010):
        assert provenance(current, at) == provenance(snapshot, at)
    assert provenance(current, 65536) != provenance(snapshot, 65536)
    source = original()
    needle = source["home/report"][65536:65536+4096]
    assert a.count(needle) == b.count(needle) == 1
    x, y = a.index(needle), b.index(needle)
    for left, right, healthy in [(flip(a, x+9), b, y), (a, flip(b, y+9), x)]:
        paths = complete(exe, left, right)
        assert provenance(paths["home/report"], 65536)[1] == healthy
        assert any("rejected 1," in e["reason"] for e in paths["home/report"]["evidence"])
        assert any(e["check"] == "Btrfs replica" and "checksum mismatch" in e["reason"]
                   for e in paths["home/report"]["evidence"])
    # Different physical causes, same logical sector. No cross-version patching.
    r, bodies = run(exe, flip(a, x+11), b, "--allow-partial", missing={1: y+101})
    idx = partial(r, bodies)
    assert idx["home/report"]["readable"] == 292011-4096
    assert idx["before/report"]["readable"] == 292011
    assert [(p["offset"], p["length"]) for p in idx["home/report"]["content"]
            if p["state"] == "missing"] == [(65536, 4096)]
    # No checksum exists to choose a winner. Reject only the divergent sector.
    z = a.index(source["raw"][:4096])
    idx = partial(*run(exe, flip(a, z+17), b, "--allow-partial"))
    assert idx["raw"]["readable"] == 12288
    assert idx["raw"]["file"]["runs"][0]["state"] == "missing"
    rejected = [e for e in idx["raw"]["evidence"] if e["check"] == "Btrfs replica"]
    assert len(rejected) == 2 and all("conflicting contents" in e["reason"] for e in rejected)
    assert len({e["reason"] for e in rejected}) == 2
    print("Btrfs RAID1 passed 18 files, 20 paths, 1527286 bytes, snapshot unlink, "
          "shared extents, mirror recovery, NODATASUM disagreement", flush=True)


def stripes(exe, a, b):
    paths = complete(exe, a, b)
    complete(exe, b, a)
    assert len({p["source_id"] for p in paths["before/report"]["content"]}) == 2
    losses = []
    for survivor in (a, b):
        idx = partial(*run(exe, survivor, None, "--allow-partial"))
        x = idx["before/report"]
        assert 0 < x["readable"] < 292011
        losses.append(x["readable"])
    assert sum(losses) == 292011
    print("Btrfs RAID0 passed both orders and complementary partial bytes", losses, flush=True)


def compressed(exe, a, b, codec="zlib"):
    both = complete(exe, a, b, compressed=True)
    current = both["home/report"]["content"]
    snapshot = both["before/report"]["content"]
    assert [(p["state"], p["length"]) for p in current[:3]] == [
        ("decoded", 65536), ("data", 12288), ("decoded", 53248)]
    assert snapshot[0]["length"] == 131072
    shared = snapshot[0]["decoding"]
    assert shared["codec"] == codec
    if codec == "zstd":
        complete(exe, b, a, compressed=True)
        complete(exe, a, b, "--directory", "before", prefix="before/", compressed=True)
        if before:=os.getenv("DRE_BEFORE_ZSTD"):
            from btrfslzo import baseline
            baseline(*run(Path(before).resolve(),a,b),original(True),"RAID1",codec)
    for n in (0, 2):
        d = current[n]["decoding"]
        assert d["inputs"] == shared["inputs"] and d["output_sha256"] == shared["output_sha256"]
        assert d["output_offset"] == (77824 if n else 0)
    short = both["home/short"]["content"][0]
    assert short["length"] == 7 and short["decoding"]["actual_size"] == 4096

    def location(data):
        single = complete(exe, data, None, compressed=True)
        inputs = single["before/report"]["content"][0]["decoding"]["inputs"]
        assert len(inputs) == 1 and inputs[0]["length"] == 8192
        return inputs[0]["physical"]

    left, right = location(a), location(b)
    # Keep a different sector in each replica. Assembly must precede inflate.
    split = complete(exe, flip(a, left+17), flip(b, right+4096+17), compressed=True)
    parts = split["before/report"]["content"][0]["decoding"]["inputs"]
    assert len(parts) == 2 and len({p["source_id"] for p in parts}) == 2
    # Losing the same input sector in both copies removes only the original
    # slices. The newer uncompressed replacement in the middle remains usable.
    result = run(exe, flip(a, left+17), b, "--allow-partial", missing={1: right+21})
    broken = partial(*result, compressed=True)
    for name, gaps in (("before/report", [(0, 131072)]),
                       ("home/report", [(0, 65536), (77824, 53248)])):
        obj = broken[name]
        assert [(p["offset"], p["length"]) for p in obj["content"]
                if p["state"] == "missing"] == gaps
        assert obj["readable"] == 292011 - sum(n for _, n in gaps)
    print("Btrfs RAID1",codec,"passed 18 files, split replica decode, shared slices, "
          "131072 snapshot loss and 118784 live loss", flush=True)


def lzo(exe, a, b):
    both = complete(exe, a, b, compressed="lzo")
    complete(exe, b, a, compressed="lzo")
    complete(exe, a, b, "--directory", "before", prefix="before/", compressed="lzo")
    if before:=os.getenv("DRE_BEFORE_LZO"):
        from btrfslzo import baseline
        baseline(*run(Path(before).resolve(),a,b),original("lzo"),"RAID1")
    home = both["home/report"]["content"]
    old = both["before/report"]["content"]
    assert len(old) == 72 and all(p["state"] == "decoded" and
            p["decoding"]["codec"] == "lzo1x" for p in old)
    for part in home:
        i = part["offset"]//4096
        if 16 <= i < 19:
            assert part["state"] == "data" and part["offset"]+part["length"] <= 77824
        else:
            assert part["decoding"] == old[i]["decoding"]
    for name in ("home/short", "before/short"):
        short, = both[name]["content"]
        assert short["decoding"]["codec"] == "lzo1x" and short["decoding"]["actual_size"] == 4096
    def location(image):
        single = complete(exe, image, None, compressed="lzo")
        inputs = single["before/report"]["content"][0]["decoding"]["inputs"]
        assert len(inputs)==1 and inputs[0]["physical"]%4096 == 8
        return inputs[0]["physical"]-8
    left,right = location(a),location(b)
    # Lose opposite sides of an independent stream spanning two sectors.
    split = complete(exe,flip(a,left+1),flip(b,right+4096+1),compressed="lzo")
    parts = [p["decoding"]["inputs"] for p in split["before/report"]["content"][:32]]
    assert any(len(x)==2 and len({s["source_id"] for s in x})==2 for x in parts)
    initial = old[0]["decoding"]["inputs"][0]["physical"]-8
    for sec in (0,1):
        result = run(exe,flip(a,left+sec*4096+11),b,"--allow-partial",
                     missing={1:right+sec*4096+15})
        idx = partial(*result,compressed="lzo")
        # Once a header is missing, require the already authenticated prefix
        # to survive, independent replacement and next extent included.
        good = sum(1 for p in old[:32] if all(s["physical"]+s["length"]<=initial+4096*sec
                   for s in p["decoding"]["inputs"]))
        assert (0<good<16) if sec else (good==0)
        for name,lost in (("before/report",131072),("home/report",118784)):
            current = idx[name]
            assert current["readable"] == 292011-lost+good*4096,(name,current["readable"],good)
        print("BT LZO first frame, lost sector",sec,"verified prefix",good*4096,
              "live and snapshot bytes",idx["home/report"]["readable"],
              idx["before/report"]["readable"],flush=True)
    print("BT LZO 18 files, two orders, both degraded views, inline, mixed-member segment and directory passed",flush=True)


def find_members(exe, first, second, profile):
    from btrfs import job
    # The member lengths come from the loop files, not the DRE probe.
    # Mirrors in the middle of either device are not additional members.
    markers = b"!"*29+b"_BHRfS_M"+b"?"*93
    starts = (137, 137+SIZE+len(markers))
    data = b"!"*137 + first + markers + second + b"!"*123
    report, bodies = job(exe, data, "--find-volumes")
    found = report["volumes"]
    assert not bodies and not report.get("candidates")
    assert [x["span"] for x in found] == [dict(offset=k, length=SIZE) for k in starts], found
    assert len({x["probe"]["volume_id"] for x in found}) == 1
    ids = set()
    for item, disk in zip(found, (first, second), strict=True):
        u = disk[65536:65536+4096]
        device_id = int.from_bytes(u[201:209], "little")
        device_uuid = u[267:283].hex()
        assert u[32:48].hex() == item["probe"]["volume_id"]
        assert int.from_bytes(u[112:120], "little") == 2*SIZE
        reason = item["probe"]["reason"]
        assert f"device {device_id} UUID {device_uuid}, device bytes {SIZE}, filesystem bytes {2*SIZE}" in reason
        ids.add((device_id, device_uuid))
    assert len(ids) == 2
    r, out = job(exe, data, "--find-volumes", "--gap", f"{137+65536+12}:1")
    assert not out and [x["span"] for x in r["volumes"]] == [dict(offset=starts[1], length=SIZE)]
    print("BT08", profile, "two 192 MiB member spans, one FSID, two device IDs, damaged primary excluded", flush=True)


def main(exe):
    if (os.getuid() == 0 or os.environ.get("DRE_REMOTE_LAB") != "1" or
            os.environ.get("DRE_PRIVATE_MOUNT") != "1"):
        raise SystemExit("Requires non-root remote private mount lab")
    for profile, check in (("raid1", mirrors), ("xxhash", mirrors), ("raid0", stripes), ("zlib", compressed), ("zstd", compressed), ("lzo", lzo)):
        with tempfile.TemporaryDirectory() as tmp:
            members = pair(Path(tmp).resolve(), profile)
            if profile in ("raid1", "xxhash"):
                find_members(exe, *members, profile)
            if profile == "xxhash":
                for member in members:
                    for at in (65536, 64 << 20):
                        assert int.from_bytes(member[at+196:at+198], "little") == 1
                print("Checking XXH64", flush=True)
            if check is compressed:
                check(exe,*members,codec=profile)
            else:
                check(exe, *members)


if __name__ == "__main__":
    main(sys.argv[1])

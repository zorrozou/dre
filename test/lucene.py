"""Independent CodecUtil envelopes, optional stock Java writer, and legacy comparison."""
import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import zlib

from acceptance import digest, run_job
from binary import packed, trial

# Apache Lucene core 9.12.0, fixed so readers and writers can be reproduced.
CORE = ("de05976be1f68f02865f5a14d6140f195a4b0bccd2a8562dbe326bfe813199df"
        "2a4b63f696e2aeb7b8f96d0b74385fc3cbb057cb2c2e63263ae6886caccf9b9d")


def make(name, version=-7, payload=b""):
    assert len(name) < 256
    head = struct.pack(">IB", 0x3fd76c17, len(name)) + name + struct.pack(">i", version)
    raw = head + payload + struct.pack(">II", 0xc02893e8, 0)
    return raw + struct.pack(">Q", zlib.crc32(raw))


def envelope(data):
    n = data[4]
    assert data[:4] == bytes.fromhex("3fd76c17") and n < 128
    name = data[5:5+n].decode("ascii")
    assert struct.unpack(">IIQ", data[-16:]) == (0xc02893e8, 0, zlib.crc32(data[:-8]))
    return name, struct.unpack_from(">i", data, 5+n)[0]


def header(c, expected, ext=None):
    name, version = envelope(expected)
    h = c["format_header"]
    assert c["codec"] == name and h["name_hex"] == name.encode().hex() and h["version"] == version
    if name == "segments":
        assert h["classification"] == "commit-point" and h["extension_hint"] == "lucene"
    elif ext:
        assert h["classification"] == "exact" and h["extension_hint"] == ext, (name, ext, h)
    else:
        assert h["classification"] == "unknown" and h["extension_hint"] == "lucene", (name, h)


def image_for(src, aligned):
    # The old utility rejects inputs shorter than its selected block size.
    # Use identical complete 64 KiB multiples for all participants.
    image, offsets = packed(src, aligned)
    return image+bytes((-len(image)) % 65536), offsets


def recover(exe, root, src, ext, *, aligned=False, damage=False, only=False, window=4096):
    material = {k: (v[:-1]+bytes([v[-1]^1]) if damage else v) for k, v in src.items()}
    image, offsets = image_for(material, aligned)
    root.mkdir()
    args = ["--driver", "lucene", "--window", window] + (["--outer-only"] if only else [])
    summary, candidates, receipts = run_job(exe, root, image, args)
    got = {}
    found = {}
    delivered = {r["candidate_id"]: r for r in receipts}
    for c in candidates:
        pos = c["region"]["offset"]
        if pos not in offsets:
            continue
        key = offsets[pos]
        assert key not in found
        found[key] = c
        header(c, src[key], ext.get(key))
        if damage:
            assert c["grade"] == "invalid" and c["id"] not in delivered
            continue
        assert c["grade"] == "verified" and c["disposition"] == "complete"
        assert c["region"]["length"] == len(src[key])
        rec = delivered[c["id"]]
        f = root/"out"/("job-"+summary["job_id"])/rec["file"]
        got[key] = f.read_bytes()
        assert got[key] == src[key]
    assert set(found) == set(src), set(src)-set(found)
    if not damage:
        assert got == src
        if only:
            assert len(receipts) == len(src)
    return got, len(candidates)-len(src), len(receipts)-len(got)


def boundaries(exe, root):
    names = [b""] + [bytes([i]) for i in range(128)] + [bytes(range(127)), b"Lucene90FieldsIndexIdx\0x",
             b"../folder", b"Lucene90CompoundData ", b"lucene90CompoundData", b"Lucene900CompoundData",
             b"Lucene90CompoundData\0", b"LUCENE90COMPOUNDDATA", b"segments", b"segments_7"]
    src = {str(i): make(n, [0, -7, 2**31-1, -2**31][i%4]) for i,n in enumerate(names)}
    recover(exe, root/"header", src, {}, window=7)
    recover(exe, root/"header_bad", src, {}, damage=True)
    _, candidates, receipts = trial(exe, src["0"], ["lucene"], "--max-record", 25, "--window", 1)
    assert len(candidates) == len(receipts) == 1 and receipts[0]["logical"]["length"] == 25
    for bad in [b"a"*128, b"\x80", b"a\xff", "中".encode(), "🌎".encode()]:
        _, candidates, receipts = trial(exe, make(bad), ["lucene"])
        assert not candidates and not receipts
    print("VL03 ASCII", len(names), "with 25 byte minimum, signed versions, controls, aliases and invalid names")


def java(root, *args):
    jar = root/"core.jar"
    assert hashlib.sha512(jar.read_bytes()).hexdigest() == CORE
    cmd = ["java", "-ea:org.apache.lucene...", "-Dorg.apache.lucene.store.MMapDirectory.enableMemorySegments=false",
           "-cp", str(jar), str(Path(__file__).with_name("LuceneFixtures.java")), *map(str,args)]
    proc = subprocess.run(cmd, capture_output=True, timeout=90)
    assert proc.returncode == 0, proc.stderr.decode()[-1000:]
    print(proc.stdout.decode().strip(), flush=True)


def load_files(root, private):
    sets = {"plain": {}, "compound": {}, "protocol": {}}
    for key, files in sets.items():
        path = root/(("index-" if private and key != "protocol" else "")+key)
        for f in sorted(path.iterdir()):
            assert f.is_file() and not f.is_symlink() and re.fullmatch("[A-Za-z0-9._-]+", f.name)
            if f.name != "write.lock":
                files[f.name] = f.read_bytes()
    if private:
        truth = [json.loads(line) for line in (root/"manifest.jsonl").read_text().splitlines()]
        assert len([r for r in truth if r["kind"] == "rejected"]) == 5
        verified = set()
        for r in truth:
            if "file" in r:
                key, name = r["file"].split("/")
                key = key.removeprefix("index-")
                data = sets[key][name]
                assert (key, name) not in verified and len(data) == r["size"] and digest(data) == r["sha256"]
                assert envelope(data) == (bytes.fromhex(r["name_hex"]).decode(), r["version"])
                verified.add((key, name))
        assert len(verified) == 221
    assert [len(x) for x in sets.values()] == ([77,11,133] if private else [80,11,133])
    return sets


def legacy(src, fc, dedicated, label):
    from baseline import store_image, run_one
    for aligned in (True, False):
        with TemporaryDirectory() as tmp:
            image, positions = image_for(src, aligned)
            path = store_image(Path(tmp), "input", image, src)
            union = set()
            with contextlib.redirect_stdout(io.StringIO()):
                for block in [0,512,1024,2048,4096,65536]:
                    opts = [] if not block else ["--blocksize", block, "--min-conf", 0]
                    got = run_one(path, "old-"+str(block), [fc, "$INPUT", "--recover", "$OUT", "--json", *opts],
                                  src, lambda _: True)
                    assert got["exit"] == 0, (label, aligned, block, got["exit"], (path.parent/("old-"+str(block))/"stderr").read_text(errors="replace")[-390:])
                    union.update(got["confirmed"])
                other = run_one(path, "dedicated", [dedicated, "--device", "$INPUT", "--out", "$OUT"],
                                src, lambda _: True)
                assert other["exit"] == 0
            assert set(other["confirmed"]) == set(src), other["unconfirmed"][:5]
            assert union <= set(other["confirmed"])
            print("VL03", label, "aligned" if aligned else "shift", "six configurations", len(union),
                  "dedicated", len(other["confirmed"]), "of", len(positions), flush=True)


def exercise(exe, temp, jar_root, sets, label, old=None):
    directory = temp/label
    directory.mkdir()
    protocols = sets.pop("protocol")
    expected = {name: "fdx" for name, b in protocols.items() if envelope(b)[0] == "Lucene90FieldsIndexIdx"}
    for aligned in (True, False):
        recover(exe, directory/("protocol-"+str(aligned)), protocols, expected, aligned=aligned)
    recover(exe, directory/"protocol-bad", protocols, expected, damage=True)
    if old:
        legacy(protocols, *old, "protocol")
    src = {group+"-"+name: data for group, files in sets.items() for name,data in files.items()}
    suffixes = {key: key.rsplit(".",1)[1] for key in src if "." in key}
    if old:
        legacy(src, *old, "index")
    print("VL03", label, "index originals", len(src), "bytes", sum(map(len,src.values())),
          "extension hints", len(suffixes), "commit points", len(src)-len(suffixes))
    verify = []
    for aligned in (True, False):
        for only in (False, True):
            tag = f"aligned-{aligned}-outer-{only}"
            got, inner, extra = recover(exe, directory/tag, src, suffixes, aligned=aligned, only=only,
                                        window=4096 if aligned else 17)
            assert (inner, extra) == ((96 if old else 99), 0 if only else (72 if old else 75))
            print("VL03", label, tag, "inner", inner, "additional receipts", extra, flush=True)
            # The controlled writer provides original filenames. DRE has no
            # directory evidence and can only suggest the conventional type.
            for key, files in sets.items():
                rebuilt = directory/(tag+"-"+key)
                rebuilt.mkdir()
                for name in files:
                    (rebuilt/name).write_bytes(got[key+"-"+name])
                verify.append(rebuilt)
    for aligned in (True, False):
        _, inner, extra = recover(exe, directory/("damaged-"+str(aligned)), src, suffixes,
                                  aligned=aligned, damage=True)
        assert (inner, extra) == ((96, 72) if old else (99, 75))
        print("VL03", label, "CRC errors withheld", len(src), "embedded", inner, extra)
    java(jar_root, "check", *verify)


def dictionary(exe, temp, file, old):
    rows = json.loads(file.read_text())["items"]
    src = {str(j): make(x["codec"].encode("ascii"), version=3, payload=b"identifier test") for j,x in enumerate(rows)}
    ext = {str(j): x["extension"] for j,x in enumerate(rows)}
    assert len(set(src.values())) == 123 and len(set(ext.values())) == 35
    for aligned in (True, False):
        recover(exe, temp/("dictionary-"+str(aligned)), src, ext, aligned=aligned)
    recover(exe, temp/"dictionary-damaged", src, ext, damage=True)
    if old:
        legacy(src, *old, "dictionary")
    print("VL03 exact names 123, extensions 35, both layouts, incorrect CRC withheld", flush=True)


if __name__ == "__main__":
    assert __debug__ and os.environ.get("DRE_REMOTE_LAB") == "1" and os.getuid() != 0
    exe = Path(sys.argv[1]).resolve()
    with TemporaryDirectory() as name:
        temp = Path(name)
        boundaries(exe, temp)
        if os.getenv("DRE_LUCENE"):
            j = Path(os.environ["DRE_LUCENE"]).resolve()
            if len(sys.argv) == 6:
                old = tuple(Path(x).resolve() for x in sys.argv[4:])
                dictionary(exe, temp, Path(sys.argv[3]), old)
                exercise(exe, temp, j, load_files(Path(sys.argv[2]), True), "prior", old)
            else:
                assert len(sys.argv) == 2
                java(j, "create", temp/"source")
                exercise(exe, temp, j, load_files(temp/"source", False), "generated")

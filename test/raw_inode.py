"""ET08n. Decode a raw Linux inode with neither volume nor original number."""
from collections import Counter
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from detached_inode import decode, digest, sample
from extmeta import put16, put32, u16, u32
from inode_details import stamp
from inode_map import ATTR, MAP, LIVE, make, on_disk
from inode_pointers import CASES, snapshot
from xfsdevices import require_lab

RAW = "--raw-linux"
CLASSIC = "--assume-classic"


def raw(exe, b, *opts, fail=False):
    with TemporaryDirectory() as td:
        p = subprocess.run([exe, "ext4-record", RAW, *opts], input=b,
                           capture_output=True, cwd=td, timeout=20)
        assert not list(Path(td).iterdir())
    if fail:
        assert p.returncode and p.stderr and not p.stdout, (opts, p.stdout[:60])
        return
    assert not p.returncode and not p.stderr, (opts, p.stderr[:128])
    return json.loads(p.stdout)


def details(b):
    extra = u16(b, 128) if len(b) > 128 else 0
    end = 128+extra
    fields = dict(extra_size=extra, uid=u16(b, 2)+u16(b, 120)*65536,
                  gid=u16(b, 24)+u16(b, 122)*65536, blocks_hi_word=u16(b, 116),
                  version_low=u32(b, 36), attribute_lo_word=u32(b, 104),
                  attribute_hi_word=u16(b, 118), checksum_lo_word=u16(b, 124),
                  atime=stamp(b, 8, 140, end), ctime=stamp(b, 12, 132, end), mtime=stamp(b, 16, 136, end))
    if end >= 132:
        fields["checksum_hi_word"] = u16(b, 130)
    if end >= 148:
        fields["created"] = stamp(b, 144, 148, end)
    if end >= 156:
        fields["version_high"] = u32(b, 152)
    if end >= 160:
        fields["project_raw"] = u32(b, 156)
    return fields


def compare_old(tool, b, report):
    with TemporaryDirectory() as td:
        path = Path(td)/"record"
        path.write_bytes(b)
        path.chmod(0o400)
        ref = json.loads(subprocess.check_output([sys.executable, "-B", tool, path, "--json"], timeout=20))
        assert path.read_bytes() == b
    source = ref["source"]
    assert source["inode_size"] == len(b) and source["inode_checksum"] == "unverified"
    assert source["geometry_evidence"] == "unverified" and bytes.fromhex(ref["raw_hex"]) == b
    fields = report["fields"]
    assert fields["size"] == ref["derived"]["size_bytes"]
    for k in ("mode", "links", "blocks_lo", "flags", "generation"):
        assert fields[k] == ref["derived"][k]
    if report["mapping"]["state"] == "assumed_classic":
        assert report["mapping"]["classic_words"] == ref["extent_root"]["legacy_pointers"]
    print("raw reference", len(b), fields["kind"], flush=True)


def observe(exe, data, number, classic):
    b = data[1024:]
    opts = [LIVE, MAP, ATTR, "--sample-sha256", digest(b)]
    if classic:
        opts.append(CLASSIC)
    result = raw(exe, b, *opts)
    rich = decode(exe, data, number, LIVE, MAP, ATTR, "--allow-unchecked")
    base = {k: v for k, v in rich["fields"].items() if k not in ("map", "details")}
    assert set(result) == {"format", "driver", "layout", "record_sha256", "record_bytes",
                           "record_check", "location", "allocation", "fields", "details", "mapping"}
    assert result["fields"] == base and result["record_sha256"] == digest(b) and result["record_bytes"] == len(b)
    assert result["layout"] == "assumed_linux" and result["format"] == "ext4-raw-record/1"
    assert result["record_check"] == result["location"] == "unverified" and result["allocation"] == "unknown"
    assert result["details"] == details(b)
    bare = raw(exe, b, LIVE)
    assert bare == {k: v for k, v in result.items() if k not in ("mapping", "details")}
    m, declared = result["mapping"], rich["fields"]["map"]
    if classic:
        assert m == dict(state="assumed_classic", classic_words=list(struct.unpack_from("<15I", b, 40)))
        assert m["classic_words"] == [p["physical"] for p in declared["pointers"]]
        assert raw(exe, b, LIVE, MAP)["mapping"] == dict(state="unknown_layout")
    elif declared["state"] == "inline":
        assert m == dict(state="inline_flag")
    else:
        assert declared["state"] == "root" and m["state"] == "unverified_root"
        assert declared["header"] == m["header"]
        for i, slot in enumerate(declared["slots"]):
            expected = "in_count" if i < m["header"]["entries"] else "outside_count"
            assert m["slots"][i] == dict(slot, state=expected)
    tool = os.getenv("DRE_INODE_REFERENCE")
    if tool:
        compare_old(tool, b, result)
    return m["state"]


def variations(exe, inp):
    opts = LIVE, ATTR, MAP
    # An exact sample digest binds the handed-in bytes. No volume checksum
    # is consulted. A changed low word must remain just an observation.
    original = digest(inp)
    b = bytearray(inp)
    put16(b, 124, u16(b, 124) ^ 1)
    raw(exe, b, *opts, "--sample-sha256", original, fail=True)
    assert raw(exe, b, *opts)["record_check"] == "unverified"
    for off in (116, 118, 124):
        put16(b, off, 0xabcd)
    for n in range(0, 33, 4):
        put16(b, 128, n)
        b[130:160] = b"\xff"*30
        got = raw(exe, b, *opts)
        assert got["details"] == details(b)
    for flags, state in ((0x10000000, "inline_flag"), (0x10080000, "conflicting_flags"),
                         (0x80000, "invalid_header"), (0, "unknown_layout")):
        item = bytearray(inp)
        put32(item, 32, flags)
        item[40:100] = b"Z"*60
        assert raw(exe, item, *opts)["mapping"] == dict(state=state)
    controls = [(), (LIVE, "--allow-unchecked"), (LIVE, "--inode", "14"),
                (LIVE, CLASSIC), (*opts, CLASSIC), (LIVE, "--source", "other")]
    for args in controls:
        raw(exe, inp, *args, fail=True)
    for buf in (b"", inp[:127], inp[:140], inp+b"\0", bytes(256), bytes(65537)):
        raw(exe, buf, *opts, fail=True)
    for offset, value in ((0, 0xa1ff), (128, 1), (128, 0xfffc), (32, 0x800), (32, 0x200000), (108, 1 << 31)):
        item = bytearray(inp)
        (put16 if offset in (0, 128) else put32)(item, offset, value)
        raw(exe, item, *opts, fail=True)
    print("ET08n limits", 9, 4, len(controls)+13, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    if len(sys.argv) > 2:
        old = Path(sys.argv[2]).resolve(strict=True)
        p = subprocess.run([old, "ext4-record", RAW, LIVE], input=b"", capture_output=True, timeout=10)
        assert p.returncode and b"raw-linux" in p.stderr and not p.stdout
        print("raw prior entry unavailable", flush=True)
    totals = Counter()
    for kind in ("small", "legacy", "inline", "inline-old", "inline-large"):
        for size in (1024, 2048, 4096):
            data, truth = (make if kind.startswith("inline") else on_disk)(size, kind)
            ids = sorted({int(i) for i, _, _ in truth} | {2})
            samples = [(n, sample(data, n)) for n in ids]
            del data
            for n, pair in samples:
                totals[observe(exe, pair, n, False)] += 1
            if kind == "small" and size == 4096:
                variations(exe, samples[0][1][1024:])
        print("ET08n batch", kind, totals["unverified_root"], totals["inline_flag"], flush=True)
    for kind in CASES:
        data, ids = snapshot(kind+"-linked")
        n = ids["large"]
        samples = [sample(b, n) for b in (data[:64 << 20], data[64 << 20:])]
        del data
        for pair in samples:
            totals[observe(exe, pair, n, True)] += 1
    print("ET08n complete", sum(totals.values()), totals["unverified_root"], totals["inline_flag"],
          totals["assumed_classic"], flush=True)

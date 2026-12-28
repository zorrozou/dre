"""FC04k. Synthetic opaque packets, optional libogg readback and writer."""
import os
from pathlib import Path
import struct
import subprocess
import sys

from acceptance import digest
from binary import trial
from formatcases import no_export, score
from recordcases import incomplete, restart


def crc(data):
    value = 0
    for octet in data:
        value ^= octet << 24
        for _ in range(8):
            value = ((value << 1) ^ (0x04c11db7 if value >> 31 else 0)) & 0xffffffff
    return struct.pack("<I", value)


def page(flags, serial, seq, data, laces=None, pos=None, version=0):
    if laces is None:
        laces = [255] * (len(data) // 255) + [len(data) % 255]
    if pos is None:
        pos = seq if any(b < 255 for b in laces) else -1
    assert sum(laces) == len(data) and len(laces) <= 255
    raw = struct.pack("<4sBBqIIIB", b"OggS", version, flags, pos, serial, seq, 0, len(laces))
    raw += bytes(laces) + data
    return raw[:22] + crc(raw) + raw[26:]


def samples():
    a = page(2, 41, 0, b"first")
    b = page(2, 42, 0, b"second")
    c = page(4, 41, 1, b"done")
    d = page(4, 42, 1, b"more")
    maximum = page(0, 41, 1, b"Q"*65025, [255]*255)
    continuation = page(1, 41, 2, b"R"*255, [255])
    start = page(2, 90, 0, b"x"*255, [255])
    full = page(5, 90, 1, b"", [0])
    return {
        "one": page(6, 0, 0, b"opaque data"),
        "two": a+c,
        "many": page(6, 0xffffffff, 0, b"abcdef", [0, 1, 2, 0, 3]),
        "continued": start+full,
        "multiple": a+b+d+c,
        "interleaved": a+b+maximum+d+continuation+page(5, 41, 3, b"z!", [1,1]),
        "separate-eos": a+page(4, 41, 1, b"", [], pos=0),
        "terminator": page(6, 213, 0, b"G"*255),
        "false-header": page(6, 901, 0, b"packet-OggS\x00\x04"+bytes(92)),
    }


def reference(tool, items):
    def read(raw):
        packets = subprocess.check_output([tool], input=raw, timeout=12)
        result = {}
        pos = 0
        while pos < len(packets):
            serial, n = struct.unpack_from("<II", packets, pos)
            pos += 8
            result.setdefault(serial, []).append(packets[pos:pos+n])
            pos += n
        assert pos == len(packets)
        return result
    generated = subprocess.check_output([tool, "generate"], timeout=12)
    expected = [bytes((17*j + 31*i) & 255 for j in range(n))
                for i, n in enumerate([17, 255, 0, 65025, 136911, 13])]
    assert read(generated) == {172: expected}
    base = {41: [b"first", b"done"]}
    check = {
        "one": {0: [b"opaque data"]}, "two": base,
        "many": {0xffffffff: [b"", b"a", b"bc", b"", b"def"]},
        "continued": {90: [b"x"*255]},
        "multiple": {**base, 42: [b"second", b"more"]},
        "interleaved": {41: [b"first", b"Q"*65025+b"R"*255+b"z", b"!"], 42: [b"second", b"more"]},
        "separate-eos": {41: [b"first"]}, "terminator": {213: [b"G"*255]},
        "false-header": {901: [b"packet-OggS\x00\x04"+bytes(92)]},
    }
    assert set(check) == set(items)
    for k, raw in items.items():
        assert read(raw) == check[k], k
    print("FC04k libogg", len(items), "sources matched by serial and packet, generated", len(generated), flush=True)
    items["independent"] = generated


def damage(exe):
    a = page(2, 41, 0, b"header")
    b = page(0, 41, 1, b"middle")
    c = page(4, 41, 2, b"last")
    multiple = a+page(2, 42, 0, b"other")+b+c
    for raw in (a, a+b[:-1], a+b[:24], a+b[:-1]+b"\x00"+c, a+c,
                a+page(0, 11, 1, b"unrelated"), a+page(5, 41, 1, b"false continuation"),
                a+page(4, 41, 1, b"a"*255, [255]), a+page(4, 41, 1, b"reserved", version=1),
                a+page(12, 41, 1, b"flags"), a+page(0, 41, 1, b"e"*255, [255], pos=1)):
        incomplete(exe, "ogg", raw, a)
    for raw in (a+b, a+b+c[:-1], a+b+c[:19], a+b+c[:-1]+b"+"):
        incomplete(exe, "ogg", raw, a+b)
    for x in (0, 6, 26, 28, len(c)-1):
        incomplete(exe, "ogg", a+b+c, a+b, "--gap", f"{len(a+b)+x}:1")
    incomplete(exe, "ogg", a+b+c, a+b, "--max-record", len(a+b+c)-1)
    for raw in (a[:-1]+b"+", page(4, 41, 0, b"no start"), page(6, 41, 3, b"sequence"),
                page(7, 41, 0, b"invalid start"), page(6, 41, 0, bytes(255), [255])):
        no_export(exe, "ogg", raw)
    for raw in (multiple, a+b+page(2, 42, 0, b"late")+c,
                a+page(2, 41, 0, b"duplicate")+c, a+page(2, 44, 0, b"b")+c):
        _, candidates, receipts = trial(exe, raw, ["ogg"])
        assert not receipts and all(x["grade"] != "verified" for x in candidates)
    print("FC04k CRC, missing bytes, sequence and group, explicit prefixes only", flush=True)


def boundaries(exe, items):
    raw = items["multiple"]
    off = (4 << 20)-2
    _, rows, got = trial(exe, b"."*off+raw+b".", ["ogg"], "--max-record", len(raw),
                         "--gap", f"{off+len(raw)}:1")
    assert len(rows) == len(got) == 1 and got[0]["sha256"] == digest(raw) and rows[0]["region"]["offset"] == off
    no_export(exe, "ogg", raw, "--directory", "reports")
    no_export(exe, "ogg", items["two"], "--read", f"1:{len(items['two'])-1}")
    inner = items["one"]
    outer = page(6, 2, 0, inner)
    for opts, expected in (([], [inner, outer]), (["--outer-only"], [outer])):
        _, _, got = trial(exe, outer, ["ogg"], *opts)
        assert sorted(x["sha256"] for x in got) == sorted(map(digest, expected))
    print("FC04k nested independent headers, limits, seam and directory restrictions", flush=True)


if __name__ == "__main__":
    assert __debug__ and os.getuid() != 0 and os.getenv("DRE_REMOTE_LAB") == "1"
    exe = Path(sys.argv[1]).resolve()
    items = samples()
    if ref := os.getenv("DRE_LIBOGG"):
        reference(ref, items)
    legacy = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    score(exe, "ogg", items, dict.fromkeys(items, "verified"), legacy)
    damage(exe)
    boundaries(exe, items)
    if worker := os.getenv("DRE_RESTART_TEST"):
        parts = [page(6, 200+i, 0, bytes([i])) for i in range(63)]
        parts += [items["multiple"], items["one"]]
        restart(exe, Path(worker), "ogg", parts, at_checkpoint=64)

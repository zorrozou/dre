"""FC04h. Independently written 7z, RAR4 and RAR5 records, never execute extracted content."""
from pathlib import Path
from random import Random
from tempfile import TemporaryDirectory
import os
import struct
import subprocess
import sys
from zlib import crc32

from acceptance import digest
from binary import trial
from formatcases import no_export, score, seam


def word(n):
    return struct.pack("<I", n)


def seven_number(n):
    for i in range(9):
        if i == 8 or n < 1 << (7+7*i):
            return bytes([(256-(256 >> i)) | (n >> (8*i))]) + n.to_bytes(8, "little")[:i]


def signature(packed, header, delta=0):
    start = struct.pack("<QQI", len(packed)+delta, len(header), crc32(header))
    return b"7z\xbc\xaf'\x1c\x00\x04" + word(crc32(start)) + start + packed + header


def seven(payload, name="member"):
    # One uncompressed stream, a file name, and the CRC of the unpacked data.
    size = seven_number(len(payload))
    pack = b"\x06\x00\x01\x09" + size + b"\x00"
    unpack = b"\x07\x0b\x01\x00\x01\x01\x00\x0c" + size + b"\x0a\x01" + word(crc32(payload)) + b"\x00"
    names = b"\x00" + name.encode("utf-16le") + b"\0\0"
    info = b"\x05\x01\x11" + seven_number(len(names)) + names + b"\x00"
    return signature(payload, b"\x01\x04" + pack + unpack + b"\x08\x00\x00" + info + b"\x00")


R4 = b"Rar!\x1a\x07\x00"
R5 = b"Rar!\x1a\x07\x01\x00"


def head4(kind, flags, body=b""):
    p = struct.pack("<BHH", kind, flags, 7+len(body)) + body
    return struct.pack("<H", crc32(p) % 65536) + p


def file4(payload, name=b"member", wide=False, flags=0):
    p = struct.pack("<IIBIIBBHI", len(payload), len(payload), 3, crc32(payload), 0x58210000,
                    20, 0x30, len(name), 0o100644)
    if wide:
        p += bytes(8)
        flags |= 256
    return head4(0x74, 0x8000 | flags, p+name) + payload


def rar4(*records, flags=0, end=0):
    return R4 + head4(0x73, flags, bytes(6)) + b"".join(records) + head4(0x7b, 0x4000 | end)


def vint(n):
    return bytes([(n & 127) | 128])+vint(n >> 7) if n > 127 else bytes([n])


def head5(kind, flags, body, data=None, extra=b"", padded=False):
    fields = vint(kind) + vint(flags | int(bool(extra)) | (2 if data is not None else 0))
    if extra:
        fields += vint(len(extra))
    if data is not None:
        fields += vint(len(data))
    fields += body + extra
    size = vint(len(fields))
    if padded:
        size = size[:-1] + bytes([size[-1]+128, 0])
    covered = size + fields
    return word(crc32(covered)) + covered + (data or b"")


def file5(data, name=b"member", entry=2, flags=0, extra=b"", stamp=False, padded=False):
    fields = vint(6 if stamp else 4) + vint(len(data)) + vint(0o100644)
    if stamp:
        fields += word(1700000000)
    fields += word(crc32(data)) + vint(0) + vint(1) + vint(len(name)) + name
    return head5(entry, flags, fields, data, extra, padded)


def rar5(*records, flags=0, end=0):
    return R5 + head5(1, 0, vint(flags)) + b"".join(records) + head5(5, 4, vint(end))


def samples():
    items = {"7z": {"empty": signature(b"", b"")}, "rar": {}}
    for n in (11, 127, 128, 510, 4096, 65537):
        b = Random(n).randbytes(n)
        items["7z"]["copy-"+str(n)] = seven(b, "item-"+str(n))
        items["rar"]["four-"+str(n)] = rar4(file4(b))
        items["rar"]["five-"+str(n)] = rar5(file5(b, stamp=True))
    items["rar"]["large-field"] = rar4(file4(b"xyz", wide=True))
    items["rar"]["two-four"] = rar4(file4(b"one"), file4(b"second", b"second.bin"))
    items["rar"]["two-five"] = rar5(file5(b"one"), file5(b"second", b"second.bin"))
    items["rar"]["long-name"] = rar5(file5(b"note", b"n"*186))
    items["rar"]["padded-vint"] = rar5(file5(b"padded", padded=True))
    items["rar"]["extra"] = rar5(file5(b"more", extra=b"\x06\x03\x03"+word(1700000000)))
    return items


def archive_tool(items):
    def read(archive):
        # libarchive seeks back to packed bytes after reading a 7z index.
        with TemporaryDirectory() as tmp:
            p = Path(tmp)/"input"
            p.write_bytes(archive)
            return subprocess.check_output(["bsdtar", "-xOf", p])
    count = 0
    for size in (11, 127, 128, 510, 4096, 65537):
        data = Random(size).randbytes(size)
        for key, variant in [("7z", "copy"), ("rar", "four"), ("rar", "five")]:
            raw = items[key][variant+"-"+str(size)]
            assert read(raw) == data
            count += 1
    for kind in ("four", "five"):
        assert read(items["rar"]["two-"+kind]) == b"onesecond"
        count += 1
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        for n in (1, 3, 97):
            original = b""
            files = []
            for i in range(n):
                name = f"test-{i:04}.txt"
                body = (str(i)+"-独立写入").encode()*157
                (root/name).write_bytes(body)
                original += body
                files.append(name)
            # A seekable output ends at the archive. Standard output can
            # round to a tape block and append unrelated fill bytes.
            output = root/"regular.7z"
            subprocess.run(["bsdtar", "--format", "7zip", "-cf", output, *files], cwd=root, check=True)
            blob = output.read_bytes()
            assert read(blob) == original
            items["7z"]["writer-"+str(n)] = blob
    print("FC04h bsdtar", count, "independent content reads, 3 libarchive output samples", flush=True)


def damage(exe):
    body = b"one independently confirmed member"*37
    examples = (("7z", seven(body)), ("rar", rar4(file4(body))), ("rar", rar5(file5(body))))
    for codec, archive in examples:
        seam(exe, codec, archive, 6)
        pos = archive.index(body) + 17
        want = [archive[:pos], archive[pos+1:]]
        flags = ["--gap", f"{pos}:1"]
        _, c, r = trial(exe, archive, [codec], *flags)
        assert len(c) == 1 and c[0]["grade"] == "partial" and not r
        _, _, r = trial(exe, archive, [codec], "--allow-partial", *flags)
        assert [(item["logical"]["offset"], item["sha256"]) for item in r] == [
            (0, digest(want[0])), (pos+1, digest(want[1]))]
        no_export(exe, codec, archive, "--match-sha256", digest(archive), *flags)
        # The start and end positions are independent of the bytes stored between them.
        changed = bytearray(archive)
        changed[pos] ^= 1
        if codec == "rar":
            no_export(exe, codec, changed, grade="invalid")
        else:
            _, candidates, found = trial(exe, changed, [codec])
            assert candidates[0]["grade"] == "structured" and found[0]["sha256"] == digest(changed)
            no_export(exe, codec, changed, "--match-sha256", digest(archive))
        for at in (8, len(archive)-2):
            copy = bytearray(archive)
            copy[at] ^= 64
            no_export(exe, codec, copy)
        # Keep tape padding outside the record. No stripping of trailing
        # zeros from the original or reliance on the next signature.
        padded = archive.ljust(10240, b"\0")
        _, _, r = trial(exe, padded, [codec])
        assert len(r) == 1 and r[0]["sha256"] == digest(archive)
    for raw in [signature(b"x", b""), signature(b"", b"\x01\xff"),
                signature(b"", b"\x7f\x00"), signature(b"", b"\x01\x00", (1 << 64)-1),
                signature(b"", b"\x01")]:
        no_export(exe, "7z", raw)
    r4 = file4(body)
    r5 = file5(body)
    for raw in (rar4(r4, flags=1), rar4(r4, end=1), rar4(file4(body, flags=1)),
                rar4(r4, head4(0x73, 0, bytes(6))), rar5(r5, flags=1),
                rar5(r5, end=1), rar5(file5(body, flags=8)), rar5(file5(body, flags=16)),
                rar5(file5(body, extra=b"\x05\x02")), rar5(file5(body, extra=b"\x00")),
                rar5(file5(body, name=b"")), rar5(head5(2, 0, b"\x04"+b"\xff"*19)),
                rar5(head5(2, 0, b"\x04\x00")), rar5(head5(7, 4, b"\0")),
                R5 + bytes(4) + b"\x80"*3):
        no_export(exe, "rar", raw)
    service = rar5(file5(b"comment", b"CMT", entry=3), r5)
    _, c, r = trial(exe, service, ["rar"])
    assert c[0]["codec"] == "rar5" and r[0]["sha256"] == digest(service)
    # The second marker is independently valid even when part of a stored payload.
    inner = seven(body)
    outer = rar4(file4(inner))
    _, c, r = trial(exe, outer, ["7z", "rar"])
    assert len(c) == len(r) == 2 and {x["sha256"] for x in r} == {digest(outer), digest(inner)}
    _, _, r = trial(exe, outer, ["7z", "rar"], "--outer-only")
    assert len(r) == 1 and r[0]["sha256"] == digest(outer)
    print("FC04h three one-byte losses, summaries, independent checks, padding, nested and 20 invalid cases")


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.geteuid() == 0:
        raise SystemExit("Use the designated lab")
    exe = Path(sys.argv[1]).resolve()
    items = samples()
    if os.getenv("DRE_ARCHIVE") == "1":
        archive_tool(items)
    for codec, batch in items.items():
        legacy = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
        score(exe, codec, batch, dict.fromkeys(batch, "structured"), legacy)
    damage(exe)
    if worker := os.getenv("DRE_RESTART_TEST"):
        from recordcases import restart
        payloads = [Random(i).randbytes(23+i) for i in range(71)]
        restart(exe, Path(worker), "7z", [seven(b) for b in payloads], at_checkpoint=64)
        blocks = [rar4(file4(b)) if i % 2 else rar5(file5(b)) for i, b in enumerate(payloads)]
        restart(exe, Path(worker), "rar", blocks, at_checkpoint=64)

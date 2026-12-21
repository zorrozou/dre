"""Retained record and invalidation checks using generated images only."""
import os
from pathlib import Path
import sys

from allocation import inspect
from ext4 import kernel_image
from fat import fixture, get, sign_group, SEG, OLD
from ntfs import layout


def events(a):
    return sorted((e["offset"], e["length"]) for e in a["evidence"] if e["kind"] == "claim")


def missing(a):
    return a["status"] == "partial" and any(e["kind"] == "history_unknown" for e in a["evidence"])


def classic(exe, data):
    def ask(raw, at, n, *opts):
        return inspect(exe, raw, "fat", at, n, "--allocation-history", *opts)
    unit = data[13]*512
    off = data.index(SEG[:unit])
    a = ask(data, off, unit*2)
    assert events(a) == [(off, unit)] and missing(a)
    assert a["segments"][0]["unordered"]
    at = data.index(OLD)
    a = ask(data, at-13, len(OLD)+29)
    assert events(a) == [(at, len(OLD))]
    assert ask(data, at, len(OLD))["free_bytes"] == len(OLD)
    first = get(data, 14, 2)*512
    size = get(data, 36, 4)*512
    info = get(data, 48, 2)*512
    backup = get(data, 50, 2)*512
    # The hints in the backup may differ. Do not treat them as a bitmap.
    changed = bytearray(data)
    changed[backup+info+488:backup+info+496] = bytes([255])*8
    assert events(ask(changed, at, len(OLD))) == [(at, len(OLD))]
    for spot in [info, info+484, info+508, backup+67, backup+info, first+size-3]:
        changed = bytearray(data)
        changed[spot] ^= 1
        q = ask(changed, at, len(OLD))
        assert q["free_bytes"] == len(OLD) and not events(q) and missing(q), (spot, q)
    for flag in (4, 8):
        changed = bytearray(data)
        for table in (first, first+size):
            changed[table+7] &= 255 ^ flag
        q = ask(changed, at, len(OLD))
        assert not events(q) and missing(q)
    q = ask(data, at, len(OLD), "--gap", f"{first+size-11}:1")
    assert q["free_bytes"] == len(OLD) and not events(q) and missing(q)
    print("IX02 FAT32 retained first cluster, bounded short entry and nine invalidations passed", flush=True)


def extended(exe, data):
    def ask(raw, start, length):
        return inspect(exe, raw, "exfat", start, length, "--allocation-history")
    at = data.index(SEG)
    entry = data.index("deleted segment".encode("utf-16-le"))-66
    assert data[entry] == 5 and data[entry+33] == 3
    a = ask(data, at, len(SEG))
    assert events(a) == [(at, len(SEG))] and a["free_bytes"] == len(SEG)
    assert a["segments"][0]["unordered"]
    changed = bytearray(data)
    valid = 4231
    changed[entry+40:entry+48] = valid.to_bytes(8, "little")
    sign_group(changed, entry)
    a = ask(changed, at-17, len(SEG)+71)
    assert events(a) == [(at, valid)]
    assert not events(ask(changed, at+valid, 97))
    for spot in (entry+2, entry+66):
        damaged = bytearray(data)
        damaged[spot] ^= 1
        if spot != entry+2:
            sign_group(damaged, entry)
        a = ask(damaged, at, len(SEG))
        assert not events(a) and missing(a)
    changed[entry+56:entry+64] = (1 << 48).to_bytes(8,"little")
    sign_group(changed, entry)
    a = ask(changed, at, len(SEG))
    assert not events(a) and missing(a)
    dirty = bytearray(data)
    dirty[106] |= 2
    a = ask(dirty, at, len(SEG))
    assert not events(a) and missing(a)
    print("IX02 exFAT deleted contiguous 13319 bytes, 4231 initialized, name, dirty and geometry barriers passed", flush=True)


def ntfs(exe, raw):
    data = b"DRE-kernel-data\n"*8192 + b"EndOfRecord"
    at = raw.index(data)
    mft, cluster, size = layout(raw)
    # This fixture has a contiguous bootstrap MFT. Locate the released
    # record independently by its nonresident attribute size.
    attrs = []
    for i in range(24, 48):
        pos = mft+i*size
        if raw[pos:pos+4] != b"FILE" or get(raw, pos+22, 2) != 0:
            continue
        k = pos+get(raw, pos+20, 2)
        while k+64 < pos+size:
            kind, length = get(raw, k, 4), get(raw, k+4, 4)
            if kind == 0xffffffff or length < 24:
                break
            if kind == 128 and raw[k+8] == 1 and get(raw,k+48,8) == len(data):
                attrs.append((pos,k))
            k += length
    (pos,k), = attrs

    def ask(image):
        return inspect(exe, image, "ntfs", at, len(data), "--allocation-history")

    a = ask(raw)
    assert events(a) == [(at,len(data))] and a["free_bytes"] == len(data)
    assert a["segments"][0]["unordered"]
    b = bytearray(raw)
    b[k+56:k+64] = (cluster+11).to_bytes(8,"little")
    assert events(ask(b)) == [(at,cluster+11)]
    for off in (pos+510, pos+22):
        b = bytearray(raw)
        b[off] ^= 1
        a = ask(b)
        assert missing(a) and not events(a)
    print("IX02 NTFS retained nonresident run, initialized end and torn or inconsistent records passed", flush=True)


def main(exe):
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("Requires isolated lab")
    classic(exe, fixture("32"))
    extended(exe, fixture("exfat"))
    ntfs(exe, kernel_image("ntfs"))


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())

"""FLV tag structure, AMF0 bounds and known per-record ends. No playback."""
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from formatcases import no_export, score
from recordcases import incomplete, restart


def ui(n):
    return n.to_bytes(4, "big")


def head(flags=4, extra=b""):
    return b"FLV\x01" + bytes([flags]) + ui(9+len(extra)) + extra + bytes(4)


def tag(kind, blob, time=0, stream=0):
    h = bytes([kind]) + len(blob).to_bytes(3, "big")
    h += ui(time)[1:] + ui(time)[:1] + stream.to_bytes(3, "big")
    return h + blob + ui(11+len(blob))


def name(b):
    return len(b).to_bytes(2, "big") + b


def number(n):
    return b"\0" + struct.pack(">d", n)


def metadata(n, extra=b"", prefix=False, simple=False):
    intro = b"\x02" + name(b"onMetaData")
    if prefix:
        intro = b"\x02" + name(b"@setDataFrame") + intro
    data = b"\x03" if simple else b"\x08" + ui(2)
    data += name(b"duration")+number(1.0)+extra+name(b"filesize")+number(n)+b"\0\0\x09"
    return tag(18, intro+data)


def with_length(flags, body, **kwargs):
    h = head(flags)
    n = len(h+metadata(0, **kwargs)+body)
    result = h+metadata(n, **kwargs)+body
    assert len(result) == n
    return result


def silence(n=401):
    # 8-bit PCM, mono, synthetic silence.
    return b"\x3c" + bytes([128])*n


def samples():
    a = tag(8, silence())
    later = tag(8, silence(515), 50)
    video = tag(9, b"\x12"+bytes(range(65)))
    subtitles = name(b"label")+b"\x02"+name(b"metadata")
    nested = b"\x03"+name(b"filesize")+number(20)+b"\0\0\x09"
    extra = name(b"info")+b"\x0a"+ui(3)+nested+b"\x01\x01\x05"
    return {
        "pcm": head()+a,
        "large": head()+tag(8, silence(65550))+later,
        "more": head(extra=b"extra header")+a+later,
        "metadata": with_length(4, a+later, extra=subtitles),
        "object": with_length(4, tag(8, silence(515)), simple=True),
        "wrapped": with_length(5, a+video+later, prefix=True),
        "nested": with_length(5, video+later, extra=extra),
        "script": with_length(0, b""),
        "avc": head(1)+tag(9, b"\x17\0\0\0\0config")+tag(9, b"\x17\x02\0\0\0", 1000),
        "mixed": head(5)+video+tag(8, b"\xaf\0\x12\x10", 0xffffffff),
        "inner-marker": head(1)+tag(9, b"\x12"+b"bodyFLV\x01"+bytes(26)),
        "many": head()+b"".join(tag(8, silence(i+1), i*100) for i in range(70)),
    }


def independent(tool, items):
    with TemporaryDirectory() as d:
        for k, blob in items.items():
            path = Path(d)/"candidate.bin"
            path.write_bytes(blob)
            value = json.loads(subprocess.check_output([tool, "--Output=JSON", path], timeout=10))
            tracks = value["media"]["track"]
            general = tracks[0]
            label = general.get("Format")
            print("FLV independent", k, label, [t.get("@type") for t in tracks], flush=True)
            assert label == "Flash Video" and int(general["FileSize"]) == len(blob)
            if k != "script":
                expected = {t for flag, t in [(1, "Video"), (4, "Audio")] if blob[4] & flag}
                assert {t["@type"] for t in tracks[1:]} == expected


def boundaries(exe, items):
    a = tag(8, silence())
    b = tag(8, silence(120), 19)
    base = head()+a
    for raw in (head(flags=5)+a, base+b"\x09", base+b[:-2], base+b[:-1]+b"!",
                base+tag(8, silence(), stream=1), base+tag(9, b"\x12abc"),
                base+tag(40, b"filtered"), base+tag(8, b"\xaf\x03bad"),
                base+tag(18, b"\x02\0\x03bad\x0a"+ui(0xffffffff)),
                base+tag(18, b"\x02\0\x03bad"+(b"\x0a"+ui(1))*19+b"\x05")):
        incomplete(exe, "flv", raw, base if raw.startswith(base) else raw)
    for cut in (0, 1, 10, 11, len(b)-1):
        incomplete(exe, "flv", base+b, base, "--gap", f"{len(base)+cut}:1")
    for limit in (len(base), len(base)+3, len(base+b)-1):
        incomplete(exe, "flv", base+b, base, "--max-record", limit)
    for wrong in (1, len(base), len(base)+319):
        bad = head()+metadata(wrong)+a
        incomplete(exe, "flv", bad, bad)
    for raw in [head(), head()[:-1]+b"\x03"+a, head(flags=8)+a, head(flags=1)+a,
                head()+tag(8, silence(), 7), head()+tag(9, b"bad"), head()+a[:-1],
                head()+tag(8, silence(), stream=1), head()+metadata(-1),
                head()+metadata(1.5), head()+metadata(float("nan")), head()+metadata(float("inf")),
                head()+metadata(99, extra=name(b"filesize")+number(50)),
                head(1)+tag(9, b"\x17\x01\x00"), head(1)+tag(9, b"\x97xx"),
                head()+tag(8, b"\xaf\x01"), head(0)+tag(18, b"untyped"),
                head()+tag(8, bytes(1)), head()+a[:-4]+ui(11)]:
        no_export(exe, "flv", raw)
    raw = items["metadata"]
    off = (4 << 20)-2
    _, rows, got = trial(exe, b"-"*off+raw+b"+", ["flv"], "--max-record", len(raw))
    assert len(rows) == len(got) == 1 and got[0]["sha256"] == digest(raw) and rows[0]["region"]["offset"] == off
    no_export(exe, "flv", raw, "--directory", "reports")
    no_export(exe, "flv", raw, "--read", f"1:{len(raw)-1}")
    # A following TIFF, PNG or RIFF begins with a byte whose low five
    # bits alias a tag type. It must not be swallowed as a filtered tag.
    for after in (b"II*\0", b"\x89PNG\r\n\x1a\n", b"RIFF"):
        _, _, got = trial(exe, base+after+bytes(36), ["flv"])
        assert len(got) == 1 and got[0]["sha256"] == digest(base)
    _, _, got = trial(exe, raw+b".", ["flv"], "--gap", f"{len(raw)}:1")
    assert len(got) == 1 and got[0]["sha256"] == digest(raw)
    for opts in ([], ["--allow-partial"]):
        _, candidates, got = trial(exe, raw, ["flv"], "--gap", "317:5", *opts)
        assert len(candidates) == 1 and candidates[0]["grade"] == "partial"
        assert len(got) == (2 if opts else 0)
        if opts:
            assert [(r["logical"]["offset"], r["sha256"]) for r in got] == [
                (0, digest(raw[:317])), (322, digest(raw[322:]))]
    assert not trial(exe, raw, ["flv"], "--gap", "317:5", "--allow-partial",
                     "--match-sha256", digest(raw))[2]
    corrupt = bytearray(raw)
    corrupt[317] ^= 1
    _, rows, got = trial(exe, corrupt, ["flv"])
    assert len(got) == 1 and rows[0]["grade"] == "structured"
    assert not trial(exe, corrupt, ["flv"], "--match-sha256", digest(raw))[2]
    print("FC04l tag and script faults, grants, missing tags, seam and prefixes", flush=True)


if __name__ == "__main__":
    assert __debug__ and os.getuid() != 0 and os.getenv("DRE_REMOTE_LAB") == "1"
    exe = Path(sys.argv[1]).resolve()
    items = samples()
    if tool := os.getenv("DRE_MEDIAINFO"):
        independent(tool, items)
    legacy = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    score(exe, "flv", items, dict.fromkeys(items, "structured"), legacy)
    boundaries(exe, items)
    if worker := os.getenv("DRE_RESTART_TEST"):
        parts = [head()+tag(8, silence(i+23)) for i in range(70)]
        restart(exe, Path(worker), "flv", parts, at_checkpoint=64)

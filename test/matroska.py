"""Matroska EBML limits and independent container-only checks. No player required."""
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import wave
from zlib import crc32

from acceptance import digest
from binary import trial
from formatcases import no_export, score, seam
from recordcases import incomplete, restart

EBML = 0x1A45DFA3
SEG = 0x18538067
INFO = 0x1549A966
TRACKS = 0x1654AE6B
CLUSTER = 0x1F43B675
SEEK = 0x114D9B74


def ui(n):
    return n.to_bytes(max(1, (n.bit_length()+7)//8), "big")


def size(n, width=0):
    if not width:
        width = next(w for w in range(1, 9) if n < (1 << (7*w))-1)
    assert 0 <= n < (1 << (7*width))-1
    return (n | (1 << (7*width))).to_bytes(width, "big")


def el(tag, body, width=0, check=False, opened=False):
    if check:
        body = el(0xbf, struct.pack("<I", crc32(body))) + body
    return ui(tag) + (b"\xff" if opened else size(len(body), width)) + body


def num(tag, value):
    return el(tag, ui(value))


def header(doc=b"matroska", extra=b"", check=False):
    return el(EBML, num(0x4286, 1)+num(0x42f7, 1)+num(0x42f2, 4)+num(0x42f3, 8)+
              el(0x4282, doc)+num(0x4287, 4)+num(0x4285, 2)+extra, check=check)


def info(extra=b"", check=False):
    return el(INFO, el(0x4d80, b"DRE writer")+el(0x5741, b"DRE tests")+
              num(0x2ad7b1, 1000000)+extra, check=check)


def track(number=1, uid=9, lace=1, kind=2, codec=b"A_PCM/INT/LIT", extra=b""):
    audio = el(0xe1, el(0xb5, struct.pack(">d", 16000.0))+num(0x9f, 1)+num(0x6264, 8))
    return el(0xae, num(0xd7, number)+num(0x73c5, uid)+num(0x83, kind)+num(0x9c, lace)+
              el(0x86, codec)+(audio if kind == 2 else b"")+extra)


def block(payload=b"\x80"*144, flags=0x80, number=1, grouped=False):
    return el(0xa1 if grouped else 0xa3, size(number)+b"\0\0"+bytes([flags])+payload)


def cluster(blocks, stamp=0, **opts):
    return el(CLUSTER, num(0xe7, stamp)+blocks, **opts)


def doc(chunks, tracks=None, preface=None, head=None, **opts):
    return (header() if head is None else head) + el(SEG,
            (info() if preface is None else preface)+
            (el(TRACKS, track()) if tracks is None else tracks)+chunks, **opts)


def ref(tag, pos):
    return el(SEEK, el(0x4dbb, el(0x53ab, ui(tag))+el(0x53ac, pos.to_bytes(8, "big"))))


def samples():
    body = cluster(block())
    idx = ref(INFO, 0)
    indexed = ref(INFO, len(idx)) + info()
    gap = el(0xec, bytes(300))
    group = el(0xa0, block(b"\x80"*61, flags=0, grouped=True)+num(0x9b, 16), check=True)
    c1 = cluster(block(), opened=True)
    c2 = cluster(block(b"\x80"*200), stamp=10)
    cues = el(0x1c53bb6b, el(0xbb, num(0xb3, 0)+el(0xb7, num(0xf7, 1)+
              num(0xf1, len(info())+len(el(TRACKS, track()))))))
    return {
        "simple": doc(body),
        "wide-frame": doc(cluster(block(b"\x80"*131072), check=True), width=8),
        "position": doc(body, preface=indexed),
        "checksum": doc(cluster(group, check=True), tracks=el(TRACKS, track(), check=True),
                        preface=info(check=True), head=header(check=True), check=True),
        "large-length": doc(body+cues, width=8),
        "adjacent-clusters": doc(c1+c2),
        "open-final-cluster": doc(c1),
        "padding": doc(body, head=header()+gap, preface=gap+info()+gap),
        "two-tracks": doc(cluster(block()+block(number=251)),
                          tracks=el(TRACKS, track()+track(number=251, uid=19))),
        "fixed": doc(cluster(block(b"\x03"+b"\x80"*168, 0x84))),
        "xiph": doc(cluster(block(b"\x02\xff\x0a\x18"+b"\x80"*(265+24+41), 0x82))),
        "ebml": doc(cluster(block(b"\x03"+size(19)+size(63-5)+size(63+7)+
                                  b"\x80"*(19+14+21+29), 0x86))),
        "subtitle": doc(cluster(el(0xa0, block("目录测试".encode(), 0, grouped=True)+
                                     num(0x9b, 900))), tracks=el(TRACKS, track(kind=17, codec=b"S_TEXT/UTF8"))),
        **{f"wide-{width}":doc(body, width=width) for width in range(3, 8)},
    }


def independent():
    """Produce both DocTypes with independent tools, and demux PCM into WAV."""
    items = {}

    def call(*args):
        return subprocess.check_output(args, timeout=30)

    with TemporaryDirectory() as tmp:
        home = Path(tmp)
        pcm, voice = home/"silence.wav", home/"silence.opus"
        caption = home/"check.srt"
        caption.write_text("1\n00:00:00,000 --> 00:00:00,201\nData recovery\n", encoding="utf-8")
        for count in (1, 2):
            with wave.open(str(pcm), "wb") as stream:
                stream.setnchannels(count)
                stream.setsampwidth(2)
                stream.setframerate(16000)
                stream.writeframes(bytes(32000*count))
            call("opusenc", "--quiet", "--serial", "88", pcm, voice)
            for name, inputs in (("pcm", [pcm]), ("opus", [voice]), ("caption", [pcm, caption])):
                web = name == "opus"
                path = home/(name+str(count)+(".webm" if web else ".mkv"))
                call("mkvmerge", "--quiet", "--deterministic", "899", "--no-date",
                     "-o", path, *inputs)
                data = path.read_bytes()
                assert (b"webm" if web else b"matroska") in data[:64]
                report = json.loads(call("mkvmerge", "-J", path))
                assert len(report["tracks"]) == len(inputs)
                call("mkvinfo", "--all", path)
                if not web:
                    out = path.with_suffix(".wav")
                    call("mkvextract", path, "tracks", f"0:{out}")
                    with wave.open(str(out), "rb") as stream:
                        assert stream.getnchannels() == count and stream.getframerate() == 16000
                        assert stream.readframes(stream.getnframes()) == bytes(32000*count)
                items[path.name] = data
    return items


def damage(exe, items):
    seam(exe, "mkv", items["checksum"], 4)
    ok = cluster(block())
    seg = ui(SEG)
    head = header()
    common = info()+el(TRACKS, track())
    invalid = [
        b"\x00", b"\xff", b"\x81\x80", b"R\xfb\x00",
        header(b"invalid")+el(SEG, common+ok),
        header(extra=num(0x42f2, 4))+el(SEG, common+ok),
        head.replace(b"\x42\xf2\x81\x04", b"\x42\xf2\x81\x03")+el(SEG, common+ok),
        head.replace(b"\x42\xf3\x81\x08", b"\x42\xf3\x81\x01")+el(SEG, common+ok),
        head.replace(b"\x42\x85\x81\x02", b"\x42\x85\x81\x05")+el(SEG, common+ok),
        head+seg+b"\0", head+seg+b"\x01"+b"\xff"*6,
        head+seg+b"\xff", head+el(SEG, b""), head+el(SEG, b"\x40\x01\x80"+common+ok),
        head+el(SEG, common+ok+b"\x81\x80"), head+el(SEG, common+ok+el(0xbf,bytes(4))),
        head+el(SEG, common+el(0xec,b"",opened=True)+ok), doc(b""),
        doc(ok, preface=b""), doc(ok, preface=info()+info()), doc(ok, preface=el(INFO, b"")),
        doc(ok, preface=info(num(0x2ad7b1, 0))),
        doc(ok, preface=info(el(0x4489, struct.pack(">d",float("inf"))))),
        doc(ok, preface=ref(INFO, 0)+info()), doc(ok, preface=ref(INFO,11)+info()),
        doc(ok, preface=ref(TRACKS, len(ref(INFO, 1)))+info()),
        doc(ok, tracks=b""), doc(ok, tracks=el(TRACKS,track()+track(number=2))),
        doc(ok, tracks=el(TRACKS, track()+track(uid=10))),
        doc(ok, tracks=el(TRACKS, track(kind=1))),
        doc(ok, tracks=el(TRACKS, track(lace=2))),
        doc(ok, tracks=el(TRACKS, track(codec=b""))),
        doc(ok, tracks=el(TRACKS, track(extra=num(0xd7, 7)))),
        doc(cluster(block(number=2))), doc(cluster(block(flags=0x10))),
        doc(cluster(block(b""))), doc(cluster(b"")), doc(el(CLUSTER, block())),
        doc(cluster(num(0xe7, 0)+block())), doc(cluster(el(0xa0, block(grouped=True)))),
        doc(cluster(el(0xa0, block(flags=0, grouped=True)*2))),
        doc(cluster(block(b"\1aa", 0x84)), tracks=el(TRACKS, track(lace=0))),
        doc(cluster(block(b"\0abc", 0x84))), doc(cluster(block(b"\1abc", 0x84))),
        doc(cluster(block(b"\1\xff", 0x82))), doc(cluster(block(b"\1\x03abc", 0x82))),
        doc(cluster(block(b"\1\x00abc", 0x82))),
        doc(cluster(block(b"\2"+size(2)+size(61)+bytes(16), 0x86))),
        doc(cluster(block(b"\1"+size(2)+bytes(2), 0x86))),
        doc(cluster(block(b"\1\x00abc", 0x86))),
        doc(cluster(block(b"\1\xff", 0x86))),
        doc(cluster(block()), preface=info(extra=el(0xbf, bytes(4)))),
        doc(ok, preface=el(INFO, el(0xbf, bytes(4))+info())),
    ]
    for i, item in enumerate(invalid):
        try:
            no_export(exe, "mkv", item)
        except AssertionError as exc:
            raise AssertionError(f"unexpected recovery at {i}") from exc
    raw = items["simple"]
    for start in range(0, len(ui(EBML))):
        no_export(exe,"mkv",raw,"--gap",f"{start}:1")
    payload = raw.index(b"\x80"*72)
    gap = payload+3
    for opts in ([], ["--allow-partial"]):
        _, rows, got = trial(exe,raw,["mkv"],"--gap",f"{gap}:5",*opts)
        assert len(rows) == 1 and rows[0]["grade"] == "partial"
        assert len(got) == (2 if opts else 0)
        if opts:
            assert [(x["logical"]["offset"],x["sha256"]) for x in got] == [
                (0,digest(raw[:gap])),(gap+5,digest(raw[gap+5:]))]
    assert not trial(exe,raw,["mkv"],"--gap",f"{gap}:5","--allow-partial","--match-sha256",digest(raw))[2]
    changed=raw[:gap]+b"1"+raw[gap+1:]
    _, rows, got = trial(exe,changed,["mkv"])
    assert rows[0]["grade"] == "structured" and got[0]["sha256"] == digest(changed)
    no_export(exe,"mkv",changed,"--match-sha256",digest(raw))
    # Corrupt a byte in each independent declared CRC scope.
    checked = [doc(ok,check=True),doc(cluster(block(),check=True)),
               doc(ok,tracks=el(TRACKS,track(),check=True)),doc(ok,preface=info(check=True)),
               doc(ok,head=header(check=True)),
               doc(cluster(el(0xa0,block(flags=0,grouped=True),check=True)))]
    for data in checked:
        i = data.index(b"\xbf\x84")+2
        no_export(exe,"mkv",data[:i]+bytes([data[i]^1])+data[i+1:])
    data=checked[1]
    no_export(exe,"mkv",data[:-1]+b"x")
    no_export(exe,"mkv",data,"--gap",f"{len(data)-1}:1")
    # An unspecified Segment size or a clipped last Cluster is not EOF.
    partial=doc(ok,opened=True)
    other=cluster(block(b"\x80"*81),stamp=10)
    many=doc(ok+other)
    cut=len(many)-len(other)
    incomplete(exe,"mkv",partial,partial)
    incomplete(exe,"mkv",partial+b"\x00junk",partial)
    incomplete(exe,"mkv",many[:-1],many[:cut])
    incomplete(exe,"mkv",many,many[:cut],"--max-record",cut)
    no_export(exe,"mkv",doc(cluster(block(),opened=True),opened=True))
    # Do not use a nested marker as a boundary of a larger parent.
    nested=doc(cluster(block(b"a"+raw+b"b")))
    _, rows, got = trial(exe,nested,["mkv"])
    assert {r["sha256"] for r in got}=={digest(raw),digest(nested)}, (rows,got)
    _, rows, got = trial(exe,nested,["mkv"],"--outer-only")
    assert len(got)==1 and got[0]["sha256"]==digest(nested)
    print("FC04n",len(invalid),"invalid structures, 6 CRC levels, gaps, bounds and nested records",flush=True)


if __name__ == "__main__":
    assert __debug__ and os.getuid() != 0 and os.getenv("DRE_REMOTE_LAB") == "1"
    exe = Path(sys.argv[1]).resolve()
    legacy = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    items = samples()
    score(exe, "mkv", items, dict.fromkeys(items,"structured"), legacy)
    damage(exe, items)
    if os.getenv("DRE_MKVTOOLS") == "1":
        other = independent()
        score(exe,"mkv",other,dict.fromkeys(other,"structured"),legacy)
    if worker := os.getenv("DRE_RESTART_TEST"):
        files = [doc(cluster(block(b"\x80"*(n+40)))) for n in range(70)]
        restart(exe, Path(worker), "mkv", files, at_checkpoint=64)

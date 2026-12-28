"""FC04m. Independent LZMA and XZ bytes, framing, limits and carving."""
import lzma
import os
from pathlib import Path
from random import Random
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import zlib

from acceptance import digest
from binary import trial
from formatcases import no_export, score, seam
from recordcases import restart


def alone(data, dictionary=8, known=False):
    out = lzma.compress(data, format=lzma.FORMAT_ALONE,
                        filters=[dict(id=lzma.FILTER_LZMA1, dict_size=dictionary<<20)])
    if known:
        out = out[:5]+struct.pack("<Q",len(data))+out[13:]
    assert lzma.decompress(out,format=lzma.FORMAT_ALONE)==data
    return out


def xz(data, check=4, delta=()):
    filters = [dict(id=lzma.FILTER_DELTA, dist=x) for x in delta]
    filters.append(dict(id=lzma.FILTER_LZMA2,dict_size=1<<20))
    return lzma.compress(data,check=check,format=lzma.FORMAT_XZ,filters=filters)


def samples():
    data = Random(4).randbytes(26491)+b"row number: 11\n"*3100
    one = {
        "8": alone(data), "16": alone(data+b"x",16), "empty": alone(b""),
        "known-8": alone(data[4:],8,True), "known-16": alone(bytes(42851),16,True),
        "one": alone(b"a",16), "zero": alone(bytes(281103)),
        # Header plus 19 known bytes, no marker. Generated with liblzma,
        # repeated by create-noeos.c in the extended verification.
        "markerless": bytes.fromhex("5d00008000130000000000000000381c88cdf09e596f4039a06b041d54c55000"),
    }
    assert lzma.decompress(one["markerless"],format=lzma.FORMAT_ALONE)==b"prefix#name\0prefix#"
    two = {
        "empty": xz(b""), "short": xz(b"\x00"), "none": xz(data,0),
        "crc32": xz(data,1), "crc64": xz(data,4), "sha256": xz(data,10),
        "delta": xz(data,4,[1]), "delta-256": xz(data,1,[256]),
        "chain": xz(data,10,[4,15,113]), "random": xz(Random(501).randbytes(99995)),
        "many": xz(b"run across several chunk boundaries\n"*124501),
    }
    return {"xz":two,"lzma":one}


def recalc(b, start, end):
    struct.pack_into("<I",b,end,zlib.crc32(b[start:end]))


def damage(exe, items):
    body = b"limit-entry"*1200
    for name, raw, width in (("xz",xz(body),6),("lzma",alone(body),5)):
        seam(exe,name,raw,width,len(body))
        no_export(exe,name,raw,"--gap",f"{len(raw)//2}:1")
        no_export(exe,name,raw,"--match-sha256",digest(raw+b"suffix"))
    b = items["xz"]["crc32"]
    index = len(b)-12-4*(1+struct.unpack_from("<I",b,len(b)-8)[0])
    header_end=12+4*(b[12]+1)
    for offset in (6,8,12,13,header_end-1,header_end,header_end+2,index-5,index-1,index+1,index+3,index+4,len(b)-12,len(b)-4,len(b)-1):
        altered=bytearray(b)
        altered[offset]^=1
        no_export(exe,"xz",altered)
    # Recompute valid CRCs so a failing CRC alone doesn't mask bad semantics.
    for offset in (index+1,index+2,index+3):
        altered=bytearray(b)
        altered[offset]^=1
        recalc(altered,index,len(b)-16)
        no_export(exe,"xz",altered,grade="invalid")
    for offset in (len(b)-8,len(b)-3):
        altered=bytearray(b)
        altered[offset]^=1
        struct.pack_into("<I",altered,len(b)-12,zlib.crc32(altered[-8:-2]))
        no_export(exe,"xz",altered,grade="invalid")
    for offset,value in ((13,4),(14,0x80),(15,2),(16,41),(17,1)):
        altered=bytearray(b)
        altered[offset]=value
        recalc(altered,12,header_end-4)
        no_export(exe,"xz",altered)
    for value in (1,1000000):
        no_export(exe,"lzma",items["lzma"]["8"][:5]+struct.pack("<Q",value)+items["lzma"]["8"][13:])
    no_export(exe,"lzma",bytes.fromhex("5d00008000")+bytes(80),grade="unverified")
    no_export(exe,"lzma",items["lzma"]["8"][:13]+b"\x01"+items["lzma"]["8"][14:])
    for k in ("8","known-16","markerless"):
        bad=bytearray(items["lzma"][k])
        bad[-1]^=1
        no_export(exe,"lzma",bad)
    other = lzma.compress(body,format=lzma.FORMAT_XZ,
                           filters=[dict(id=lzma.FILTER_X86),dict(id=lzma.FILTER_LZMA2)])
    no_export(exe,"xz",other,grade="unverified")
    # Two encodings with the same checked plaintext need separate raw hashes.
    exact=bytes.fromhex("fd377a585a0000016922de360200210116000000742fe5a3e004af00115d0020908476c9740b9d090e1ffd772fd7cc0000000000a1037b9f000129b009000000bdc7398e3e300d8b020000000001595a")
    equivalent=bytearray(exact)
    equivalent[29]^=1
    assert lzma.decompress(equivalent)==lzma.decompress(exact)==b"ABCD"*300
    _, rows, files = trial(exe,exact+equivalent,["xz"],"--match-sha256",digest(exact))
    assert len(rows)==2 and all(v["grade"]=="verified" for v in rows)
    assert [x["sha256"] for x in files]==[digest(exact)]
    for noise in ("9800","a000"):
        buf=bytes.fromhex("5d0000000100000002000000000000000000000000000000"+noise)+bytes(72)
        _, rows, files = trial(exe,buf,["lzma"])
        assert not rows and not files
    left,right=items["xz"]["crc32"],items["xz"]["sha256"]
    _,c,r=trial(exe,left+bytes(12)+right+b"tail",["xz"])
    assert [x["region"]["offset"] for x in c]==[0,len(left)+12]
    assert [x["sha256"] for x in r]==[digest(left),digest(right)]
    print("FC04m header, inner lengths, checksum, index, footer, filters, known sizes, padding and gaps",flush=True)


def main(exe, legacy):
    groups=samples()
    for kind, sampleset in groups.items():
        grades={k:("verified" if kind=="xz" and k not in ("empty","none") else "structured") for k in sampleset}
        score(exe,kind,sampleset,grades,legacy)
    damage(exe,groups)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        for kind in groups:
            batch=[(xz if kind=="xz" else alone)(b"test-file"+bytes([i])*(i+14)) for i in range(70)]
            restart(exe,Path(worker),kind,batch,at_checkpoint=64)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    main(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None)

"""Test single Zstandard frames, including frames far larger than filesystem units."""
import os
from pathlib import Path
from random import Random
import sys

from formatcases import score, seam, no_export
from binary import trial
from acceptance import digest


def basic():
    # Literal, run-length, and single compressed block, all in one frame.
    plain = b"abcDDDxyz"
    frame = bytes.fromhex("28b52ffd20091800006162631a0000442d00001878797a00")
    items = {"mixed":frame,
             "empty":bytes.fromhex("28b52ffd2000010000"),
             "empty-crc":bytes.fromhex("28b52ffd240001000099e9d851")}
    # Known and omitted content sizes. Small payloads use every legal field width.
    for index,head in enumerate(("2001","210001","22000001","230000000001","a001000000",
                                 "e00100000000000000","0000","0068")):
        items["width-"+str(index)]=bytes.fromhex("28b52ffd"+head+"09000061")
    assert len(plain)==frame[5]
    return items


def reference():
    from zstd import Reference
    ref=Reference()
    for key,raw in basic().items():
        expected = b"abcDDDxyz" if key=="mixed" else b"a" if key.startswith("width") else b""
        assert ref.decode(raw,32)==expected
    items={}
    size=0
    for known in (False,True):
        for check in (False,True):
            for level in (1,7):
                origin=Random((known<<16)+(check<<10)+level)
                fragment=origin.randbytes(15873)
                data=(fragment+b"recoverable"*538)*19+origin.randbytes(15337)
                raw=ref.encode(data,level,known,check)
                assert bool(raw[4]&4)==check and ref.decode(raw,len(data))==data
                items[f"frame-{int(known)}-{int(check)}-{level}"]=raw
                size=len(data)
    # Raw input above 1 MiB and matches referring back more than 2 MiB.
    piece=Random(5681).randbytes(2222333)
    data=piece+piece+piece
    body=ref.encode(data,13)
    assert len(piece)<len(body)<len(data)//2 and ref.decode(body,len(data))==data
    items["history"]=body
    # Repeated compaction of bounded history with and without a declared size.
    plain=(b"Zstandard-alternating-A-and-B"*4000+piece[:38017])*140
    for known in (False,True):
        raw=ref.encode(plain,1,known)
        assert ref.decode(raw,len(plain))==plain
        items["long-"+str(int(known))]=raw
    print("FC04b libzstd",ref.version,"expanded",len(plain),"long bytes, history",len(body),len(data),flush=True)
    return items,size,len(plain)


def run(exe,legacy):
    items=basic()
    if os.getenv("DRE_FRAME_LIBS")=="1":
        extra,size,large=reference()
        items.update(extra)
        for known in (0,1):
            body=extra[f"frame-{known}-1-1"]
            seam(exe,"zstd",body,4,size)
            no_export(exe,"zstd",body[:-1]+bytes([body[-1]^1]),grade="invalid")
            no_export(exe,"zstd",extra[f"long-{known}"],"--max-expanded",large-1,grade="unverified")
            no_export(exe,"zstd",body,"--gap",f"{len(body)//2}:73",grade="unverified")
            plain=extra[f"frame-{known}-0-7"]
            _,c,r=trial(exe,plain+body,["zstd"],"--match-sha256",digest(plain))
            assert len(r)==1 and r[0]["sha256"]==digest(plain)
    grades={k:"verified" if b[4]&4 else "structured" for k,b in items.items()}
    score(exe,"zstd",items,grades,legacy)
    for seq,grade in [
        ("21010109000061","unverified"), ("006909000061","unverified"),
        ("280109000061","invalid"), ("2001070000","invalid"),
        ("200209000061","invalid"),("2001010000","invalid")]:
        no_export(exe,"zstd",bytes.fromhex("28b52ffd"+seq),grade=grade)
    # Size and grammar cannot make a checksum-free payload certain.
    different=bytearray(items["mixed"])
    different[9] ^= 1
    _,c,r=trial(exe,different,["zstd"])
    assert len(r)==1 and c[0]["grade"]=="structured"
    assert not trial(exe,different,["zstd"],"--match-sha256",digest(items["mixed"]))[2]
    print("FC04b dictionary, window, reserved, size and changed checksum-free content passed",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Use the designated lab")
    run(Path(sys.argv[1]).resolve(), Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)

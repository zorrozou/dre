"""Fixed public BM03 drill. Answers are produced before either recovery run."""
from hashlib import sha256
import gzip
import struct
import zlib

MIB=1<<20
SIZE=8*MIB+16384
MAGIC=b"\x1f\x8b\x08"


def digest(b):
    return sha256(b).hexdigest()


def member(number):
    # A single DEFLATE stored block, fixed GZIP header and little-endian trailer.
    # Never depend on a particular compressor release, clock or OS byte.
    body=(f"Meeting agenda {number:03d}\n".encode())*(43+number*13)
    n=len(body)
    out=MAGIC+bytes(6)+b"\xff"+struct.pack("<BHH",1,n,n^65535)+body+struct.pack("<II",zlib.crc32(body),n)
    assert n<65536 and gzip.decompress(out)==body
    return out


def fixture():
    image=bytearray(SIZE)
    answers={}
    bad=[]
    # Two distinct positions with equal content, and two adjacent members.
    offsets=[97,65537,MIB-2,MIB+9341,3*MIB+97,4*MIB-1,4*MIB+8073,
             5*MIB,5*MIB+len(member(7)),6*MIB-3,7*MIB+203,8*MIB-1]
    for i,off in enumerate(offsets):
        payload=member(3 if i==10 else i)
        assert not any(image[off:off+len(payload)])
        image[off:off+len(payload)]=payload
        answers[off]=payload
    broken=bytearray(member(19))
    broken[-8]^=1
    truncated=member(20)[:-5]
    for off,b in ((2*MIB+19,broken),(SIZE-len(truncated),truncated)):
        assert off>0 and not any(image[off:off+len(b)])
        image[off:off+len(b)]=b
        bad.append(off)
        try:gzip.decompress(b)
        except (EOFError,OSError):pass
        else:raise AssertionError("control should be unreadable as a complete member")
    assert len(image)==SIZE and image.count(MAGIC)==len(answers)+len(bad)
    assert len(set(answers.values()))==len(answers)-1
    assert digest(image)=="059ecd2f4dc676350f1e3fc71cf8f1348d52480f20a48b54c072ae6eff113e12"
    return bytes(image),answers,bad,digest(member(3))

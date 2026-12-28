"""FC04. Compare source bytes and independently chosen stream boundaries."""
import bz2
import gzip
import os
from pathlib import Path
from random import Random
import sys
from tempfile import TemporaryDirectory
import zlib

from acceptance import digest
from binary import baseline, packed, trial

RULES = ["zlib", "bzip2", "gzip"]


def padding(data):
    tail = int.from_bytes(data[-11:], "big")
    positions = [n for n in range(8) if (tail >> (32+n)) & ((1<<48)-1) == 0x177245385090]
    pad, = positions
    return pad


def originals():
    src = {}
    prefixes = set()
    for level in range(10):
        block = Random(42+level).randbytes(2027+113*level)
        body = (b"begin"+block[:477])*13 + block + b"\0"*7
        stream = zlib.compress(body, level)
        assert zlib.decompress(stream) == body
        prefixes.add(stream[:2].hex())
        src["zlib-"+str(level)] = stream
    assert prefixes == {"7801","785e","789c","78da"}
    src["zlib-empty"] = zlib.compress(b"")
    z = zlib.compressobj(8, zlib.DEFLATED, 15, 8, zlib.Z_FIXED)
    src["zlib-fixed"] = z.compress(b"fixed"*233)+z.flush(zlib.Z_SYNC_FLUSH)+z.compress(b"tail")+z.flush()
    for level in range(1,10):
        body = Random(level+120).randbytes(4033+level*113)
        item = bz2.compress(body,level)
        assert bz2.decompress(item) == body and item[:4] == b"BZh"+str(level).encode()
        src["bzip2-"+str(level)] = item
    src["bzip2-empty"] = bz2.compress(b"")
    src["bzip2-multi"] = bz2.compress(Random(99).randbytes(277003),1)
    src["gzip-short"] = gzip.compress(b"short",mtime=0)
    src["gzip-large"] = gzip.compress(Random(713).randbytes(8899),mtime=0)
    src["gzip-empty"] = gzip.compress(b"", mtime=0)
    assert len({digest(item) for item in src.values()}) == len(src)
    return src


def check_positions(exe, src, image, pos, rules, *args):
    s, c, r = trial(exe, image, rules, *args)
    items = {a["id"]:a for a in c}
    observed = []
    for rec in r:
        x = items[rec["candidate_id"]]
        assert x["grade"] == "verified" and x["provenance"] == "unknown"
        observed.append((x["region"]["offset"],x["region"]["length"],x["driver"],rec["sha256"]))
    want = [(p,len(src[k]),k.split("-")[0],digest(src[k])) for p,k in pos.items()]
    assert sorted(want)==sorted(observed), (set(want)-set(observed),set(observed)-set(want))
    assert s["written"]==sum(x[1] for x in want)
    return len(c)-len(r)


def verify(exe, src, rules):
    image, pos = packed(src)
    extras = check_positions(exe, src, image, pos, rules, "--window", 4096)
    # With no inter-stream padding, even the last byte belongs to a real
    # stream. A decoder cannot consume the next magic as lookahead.
    loc, joined = {}, bytearray()
    for name, body in src.items():
        loc[len(joined)] = name
        joined += body
    check_positions(exe,src,bytes(joined),loc,rules)
    sample = {k:v for k,v in src.items() if k.endswith("-empty")}
    image, pos = packed(sample)
    if sample:
        check_positions(exe,sample,image,pos,rules,"--window",1)
    print("FC04",rules,len(src),"independent originals",len(joined),
          "bytes, adjacent and shifted, other clues",extras,flush=True)


def negatives(exe, codec, item, n, crc_byte=-2, probe=11):
    def match(body, *params):
        _, candidates, receipts = trial(exe,body,[codec],*params)
        targets = [x for x in candidates if x["region"]["offset"]==0]
        return targets,receipts
    for body, params in [
            (item[:-1], []), (item, ["--max-record",len(item)-1]),
            (item, ["--max-expanded",n-1]), (item, ["--gap",f"{len(item)-3}:1"]),
            (item, ["--read",f"1:{len(item)-1}"]), (item, ["--directory","unproven"])]:
        targets, r = match(body, "--allow-partial", *params)
        assert not r, (codec,params,r)
        if params and params[0] in ("--max-record","--max-expanded","--gap"):
            assert len(targets)==1 and targets[0]["grade"]=="unverified",targets
    damaged = bytearray(item)
    damaged[crc_byte] ^= 0x40
    targets, r = match(damaged)
    assert not r and len(targets)==1 and targets[0]["grade"]=="invalid", (r,targets)
    for ending in (b"\0"*127,b"B",b"BZ",b"BZh\0",b"wrong-header"):
        targets,r = match(item+ending, "--max-expanded",n)
        assert len(r)==1 and r[0]["sha256"]==digest(item) and targets[0]["region"]["length"]==len(item)
    assert match(item+b"+","--gap",f"{len(item)}:1")[1][0]["sha256"]==digest(item)
    assert match(item, "--max-record",len(item))[1][0]["sha256"]==digest(item)
    prefix = b"!"*((4<<20)-probe+1)
    check_positions(exe,{codec:item},prefix+item,{len(prefix):codec},[codec])
    print("FC04",codec,"limits, checksum, gaps, truncation, suffix and 4 MiB seam",flush=True)


def run(exe):
    src = originals()
    verify(exe,src,RULES)
    original = Random(8122).randbytes(4537)+bytes(19)
    for codec, item in [("zlib",zlib.compress(original)), ("bzip2",bz2.compress(original)),
                        ("gzip",gzip.compress(original,mtime=0))]:
        negatives(exe,codec,item,len(original),probe={"gzip":3,"zlib":7,"bzip2":10}[codec])
    by_pad = {}
    for n in range(512):
        compressed = bz2.compress(Random(n).randbytes(125+n))
        by_pad.setdefault("bzip2-pad"+str(padding(compressed)),compressed)
        if len(by_pad)==8:
            break
    assert len(by_pad)==8
    verify(exe,by_pad,["bzip2"])
    valid = src["zlib-fixed"]
    noise = (b"BZh1xxxxxx"+b"\x78\x9c\x07"+b"\x78\x01\x00\x01\x00\x01\x00")*20000
    check_positions(exe,{"zlib":valid},noise+valid,{len(noise):"zlib"},RULES,"--max-candidates",1)
    _,c,r = trial(exe,Random(77).randbytes((8<<20)+19),RULES)
    assert not r and len(c)<32
    print("FC04 random",len(c),"clues, no output",flush=True)
    return src


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Run in the dedicated remote lab")
    exe = Path(sys.argv[1]).resolve()
    src = run(exe)
    if len(sys.argv)>2:
        with TemporaryDirectory() as tmp:
            baseline(exe,src,Path(sys.argv[2]).resolve(),Path(tmp)/"compression",RULES,"FC04a")

"""Independent archive originals and corruptions. No member is ever extracted."""
from io import BytesIO
import os
from pathlib import Path
from random import Random
from struct import pack,unpack_from
import sys
from unittest.mock import patch
import warnings
import zipfile as z

from acceptance import digest
from binary import trial,packed,baseline

RULES=["zip"]
END=b"PK\x05\x06"
D=b"PK\x01\x02"
DESC=b"PK\x07\x08"
BINARY=Random(490).randbytes(5201)
TEXT=b"file segment 2026\n"*1533


class Stream(BytesIO):
    def seek(self,*args):
        raise OSError("sequential writer")


def archive(entries,stream=False,comment=b"",force=False,small=False):
    out=Stream() if stream else BytesIO()
    with patch.object(z,"ZIP64_LIMIT",64 if small else z.ZIP64_LIMIT):
        with z.ZipFile(out,"w") as a:
            for name,data,method in entries:
                info=z.ZipInfo(name,(2026,6,3,1,2,4))
                info.compress_type=method
                info.comment=b"entry comment"
                info.extra=pack("<HH3s",0xdabe,3,b"xyz")
                with warnings.catch_warnings():
                    warnings.filterwarnings("ignore",message="Duplicate name:")
                    with a.open(info,"w",force_zip64=force or small) as w:
                        w.write(data)
            a.comment=comment
    return out.getvalue()


def check(data):
    with z.ZipFile(BytesIO(data)) as a:
        # testzip uses names for duplicates, so explicitly read each record.
        for info in a.infolist():
            assert len(a.read(info))==info.file_size


def no_signature(body):
    off=body.index(DESC)
    assert body.count(DESC)==1
    footer=body.rindex(END)
    old=unpack_from("<I",body,footer+16)[0]
    return body[:off]+body[off+4:footer+16]+pack("<I",old-4)+body[footer+20:]


def wide_end(body):
    footer=body.rindex(END)
    assert body[footer-20:footer-16]==b"PK\x06\x07"
    return body[:footer+8]+b"\xff"*12+body[footer+20:]


def swapped(body):
    i,j=body.index(D),body.rindex(D)
    assert i<j
    k=body.rindex(END)
    return body[:i]+body[j:k]+body[i:j]+body[k:]


def originals():
    entries=[("folder/日志.log",TEXT,8),("data.bin",BINARY,0)]
    stream=archive(entries[:1],True)
    wide=archive(entries,small=True)
    data={
        "empty":archive([]),
        "empty-comment":archive([],comment=b"comment on an empty archive"),
        "stored":archive([("hello",BINARY,0)]),
        "deflated":archive(entries[:1]),
        "multiple":archive(entries),
        "metadata":archive([("a/",b"",0),("a/empty",b"",8),("a/value",TEXT,8)]),
        "stream":stream,
        "stream-short":no_signature(stream),
        "mixed-stream":archive(entries,True),
        "duplicate":archive([("x",BINARY,0),("x",TEXT,8)]),
        "false-markers":archive([("markers",b"PK\x03\x04"+DESC+D+b"tail",0)]),
        "out-of-order":swapped(archive(entries)),
        "wide":wide,
        "wide-end":wide_end(wide),
        "wide-local":archive(entries,force=True),
        "wide-stream":archive(entries,True,force=True),
        "wide-stream-short":no_signature(archive(entries[:1],True,force=True)),
        "wide-directory-stream":archive(entries,True,small=True),
        "comment":archive(entries,comment=b"#"*65535),
        "bzip":archive([("compressed",TEXT,z.ZIP_BZIP2)]),
        "lzma":archive([("compressed",TEXT,z.ZIP_LZMA)]),
    }
    assert len(set(map(digest,data.values())))==len(data)
    for body in data.values():
        check(body)
    return data


def exact(exe,src):
    image,pos=packed(src)
    for width in (13,4096,1<<20):
        s,c,r=trial(exe,image,RULES,"--window",width)
        got={rec["candidate_id"]:rec["sha256"] for rec in r}
        assert len(src)==len(c)==len(r),[(pos.get(x["region"]["offset"]),x["codec"],x["grade"],x["evidence"]) for x in c if x["id"] not in got]
        for x in c:
            name=pos[x["region"]["offset"]]
            expected=src[name]
            assert x["region"]["length"]==len(expected) and got[x["id"]]==digest(expected)
            grade="structured" if name in ("empty","empty-comment","bzip","lzma") else "verified"
            assert x["grade"]==grade,(name,x["grade"],x["evidence"])
            assert str(expected.rindex(END)) in x["evidence"][0]["reason"] or name.startswith("empty")
        assert s["written"]==sum(map(len,src.values()))
    assert not trial(exe,image,[])[2]
    b=src["wide-end"]
    for pad in (0,1,2,3):
        prefix=bytes((4<<20)-b.rindex(END)-pad)
        s,c,r=trial(exe,prefix+b+b,RULES)
        assert len(c)==len(r)==2 and all(k["sha256"]==digest(b) for k in r)
    for width in (1,2,7):
        s,c,r=trial(exe,b"#"+b+b,RULES,"--window",width)
        assert len(c)==len(r)==2 and c[0]["region"]["offset"]==1
    print("ZIP01",len(src),"archives",sums(src),"bytes, 3 windows, adjacent and 4 MiB seams")


def sums(src):
    return sum(map(len,src.values()))


def damage(exe,src):
    def flip(b,p):
        return b[:p]+bytes([b[p]^7])+b[p+1:]
    b=src["stored"]
    off,cd,foot=b.index(BINARY),b.index(D),b.rindex(END)
    cuts=[0,6,8,14,18,22,26,28,30,37,off,cd,cd+8,cd+10,cd+16,cd+20,cd+24,cd+28,cd+30,cd+32,cd+34,cd+42,cd+46,foot,foot+4,foot+6,foot+8,foot+10,foot+12,foot+16,foot+20]
    for p in cuts:
        s,c,r=trial(exe,flip(b,p),RULES,"--allow-partial")
        assert not r,(p,c)
    # The optional unknown extra field ID isn't covered by a member CRC.
    meta=flip(b,35)
    check(meta)
    _,c,r=trial(exe,meta,RULES)
    assert len(r)==1 and c[0]["grade"]=="verified" and "metadata not checksummed" in c[0]["evidence"][1]["reason"]
    assert not trial(exe,meta,RULES,"--match-sha256",digest(b))[2]
    # Corrupt compressed bytes even when directory and header agree.
    for k in ["deflated","stream","wide-end","wide-stream-short"]:
        body=src[k]
        offset=30+sum(unpack_from("<HH",body,26))
        assert not trial(exe,flip(body,offset+4),RULES)[2]
    wide=src["wide-end"]
    foot64=wide.index(b"PK\x06\x06")
    for p in [4,16,24,32,40,48,56,60,64,72]:
        assert not trial(exe,flip(wide,foot64+p),RULES)[2],p
    stream=src["stream"]
    for p in (0,4,8,12):
        assert not trial(exe,flip(stream,stream.index(DESC)+p),RULES)[2]
    for body in (b,wide,src["comment"]):
        n=len(body)
        for image,opts in [(body[:-1],[]),(body,["--max-record",n-1]),(body,["--read",f"1:{n-1}"]),
                           (body,["--directory","private"]),(body,["--gap","1:1"])]:
            assert not trial(exe,image,RULES,*opts,"--allow-partial")[2],(n,opts)
        s,c,r=trial(exe,b"!"+body+b"!!",RULES,"--read",f"1:{n}","--max-record",n)
        assert len(r)==1 and r[0]["sha256"]==digest(body)
    for p in [off+5,cd-2]:
        for allow in ([],["--allow-partial"]):
            s,c,r=trial(exe,b,RULES,"--gap",f"{p}:1",*allow)
            assert len(c)==1 and c[0]["grade"]=="partial"
            assert len(r)==(2 if allow else 0)
            if allow:
                assert [(v["logical"]["offset"],v["sha256"]) for v in r]==[(0,digest(b[:p])),(p+1,digest(b[p+1:]))]
    for limit,grade in [(1,"structured"),(len(TEXT)+len(BINARY)-1,"structured"),(len(TEXT)+len(BINARY),"verified")]:
        s,c,r=trial(exe,src["multiple"],RULES,"--max-expanded",limit)
        assert len(r)==1 and c[0]["grade"]==grade
    # Missing non-checksummed bytes must not become a whole archive.
    comment=src["comment"]
    s,c,r=trial(exe,comment,RULES,"--gap",f"{len(comment)-10}:2","--allow-partial")
    assert c[0]["grade"]=="partial" and len(r)==2 and s["written"]==len(comment)-2
    # A gap in the first member cannot conceal a known failure in a later one.
    twice=archive([("one",BINARY,0),("two",BINARY,0)])
    bad=flip(twice,twice.rindex(BINARY)+800)
    _,c,r=trial(exe,bad,RULES,"--gap",f"{twice.index(BINARY)+16}:5","--allow-partial")
    assert not r and c[0]["grade"]=="invalid"
    print("ZIP01",len(cuts)+18,"mutations, ranges, expansion limits, damaged payloads and authorized fragments")


def nested(exe,src):
    inner=src["wide-end"]
    outer=archive([("nested.zip",inner,0),("side",TEXT,8)])
    for opts,want in [([],[inner,outer]),(["--outer-only"],[outer]),(["--outer-only","--match-sha256",digest(inner)],[inner])]:
        s,c,r=trial(exe,outer,RULES,*opts)
        assert len(c)==2 and sorted(x["sha256"] for x in r)==sorted(map(digest,want))
    # A bad archive must never suppress a good internal archive.
    bad=bytearray(outer)
    bad[outer.rindex(D)+16]^=0x80
    assert [v["sha256"] for v in trial(exe,bad,RULES,"--outer-only")[2]]==[digest(inner)]
    fake=END+b"not a directory"*7
    body=archive([("first",fake,0)],comment=b"abc"+fake)
    assert [v["sha256"] for v in trial(exe,body,RULES)[2]]==[digest(body)]
    print("ZIP01 embedded archive, outer selection, bad parent, false trailers and digest")


def many(exe):
    data=archive([(f"{i:05d}",b"",0) for i in range(65537)])
    check(data)
    s,c,r=trial(exe,data,RULES,"--max-candidates",1)
    assert len(c)==len(r)==1 and r[0]["sha256"]==digest(data)
    assert c[0]["grade"]=="verified" and c[0]["codec"]=="zip64"
    print("ZIP01 65537 entries",len(data),"bytes, single ZIP64 candidate")


def jars(exe,root):
    count=total=0
    for name in ("hadoop-client-api-3.5.0.jar","hadoop-client-runtime-3.5.0.jar",
                 "hadoop-hdfs-3.5.0.jar","jrt-fs.jar","slf4j-api-1.7.32.jar"):
        [path]=[x for x in Path(root).rglob(name) if x.is_file() and not x.is_symlink()]
        data=path.read_bytes()
        check(data)
        with z.ZipFile(BytesIO(data)) as a:
            count+=len(a.infolist())
        total+=len(data)
        _,c,r=trial(exe,b"abc"+data+b"!",RULES)
        assert len(r)==1 and r[0]["sha256"]==digest(data) and c[0]["grade"]=="verified"
    print("ZIP01 five jars",count,"entries",total,"bytes")


if __name__=="__main__":
    assert os.getenv("DRE_REMOTE_LAB")=="1" and len(sys.argv) in (2,4)
    exe=sys.argv[1]
    src=originals()
    exact(exe,src)
    damage(exe,src)
    nested(exe,src)
    if os.environ.get("DRE_ARCHIVE")=="1":
        many(exe)
    if os.getenv("DRE_JARS"):
        jars(exe,os.environ["DRE_JARS"])
    if len(sys.argv)==4:
        baseline(exe,src,*sys.argv[2:],RULES,"ZIP01")

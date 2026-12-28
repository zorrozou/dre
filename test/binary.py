"""Fixed-length rules. Use independently generated input and known end offsets."""
from base64 import b64decode
import io
import os
from pathlib import Path
from random import Random
import sqlite3
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import wave

from acceptance import digest, run_job

# 2 x 2 solid RGB (80,150,230), Pillow 12.1.1 with libwebp, no metadata.
SMALL = [b64decode(text) for text in (
    "UklGRh4AAABXRUJQVlA4TBEAAAAvAUAAAAdQy0LVvP+BiOh/AAA=",
    "UklGRjoAAABXRUJQVlA4IC4AAADwAQCdASoCAAIAAUAmJaACdLoB+AAF9AAA/si//9CT8En4JP4TP/mCV+QbrkAA",
)]
RULES = ["bmp", "webp", "wav", "sqlite", "iso"]


def arguments(rules):
    return [arg for rule in rules for arg in ("--driver", rule)]


def trial(exe, image, rules, *extra):
    with TemporaryDirectory() as temp:
        return run_job(exe, Path(temp), image, arguments(rules) + list(extra))


def bitmap(width=13, height=17, top=False):
    stride = (width * 3 + 3) & ~3
    pixels = Random(17).randbytes(stride * height)
    return (struct.pack("<2sIII", b"BM", 54 + len(pixels), 0, 54)
            + struct.pack("<IiiHHIIiiII", 40, width, -height if top else height,
                          1, 24, 0, len(pixels), 0, 0, 0, 0) + pixels)


def pcm(samples, channels=1, width=1):
    f = io.BytesIO()
    with wave.open(f, "wb") as w:
        w.setparams((channels,width,16000,0,"NONE","not compressed"))
        w.writeframes(samples)
    with wave.open(io.BytesIO(f.getvalue()), "rb") as w:
        assert w.readframes(w.getnframes()) == samples
    return f.getvalue()


def database(n):
    with TemporaryDirectory() as temp:
        file = Path(temp) / "test.db"
        db = sqlite3.connect(file)
        try:
            db.execute(f"pragma page_size={n}")
            db.execute("create table t(a integer primary key, b text)")
            db.executemany("insert into t values (?,?)",
                           [(i, "DRE "+str(i)*20) for i in range(200)])
            if n==512:
                for i in range(40):
                    db.execute(f"create table more{i}(k integer)")
            db.commit()
            assert db.execute("pragma integrity_check").fetchone()==("ok",)
            assert db.execute("pragma page_size").fetchone()==(n,)
        finally:
            db.close()
        return file.read_bytes()


def disc():
    with TemporaryDirectory() as temp:
        root = Path(temp) / "src"
        root.mkdir()
        (root / "sample.txt").write_bytes(b"abcdefghijklmnopqrst")
        file = Path(temp) / "disc.iso"
        subprocess.run(["genisoimage", "-quiet", "-J", "-R", "-o", file, root], check=True)
        assert subprocess.check_output(["isoinfo", "-i", file, "-J", "-x", "/sample.txt"])==b"abcdefghijklmnopqrst"
        return file.read_bytes()


def samples(media):
    src = {"bmp-main":bitmap(), "bmp-top":bitmap(27,51,True),
           "wav-odd":pcm(Random(123).randbytes(503)),
           "wav-pcm":pcm(Random(124).randbytes(6000),2,3),
           "webp-vp8l":SMALL[0],"webp-vp8":SMALL[1]}
    for n in (512,4096,65536):
        src[f"sqlite-{n}"]=database(n)
    if media:
        from PIL import Image
        for item in SMALL:
            Image.open(io.BytesIO(item)).load()
        for fmt,mode,options in [
                ("WEBP","RGB",{}), ("WEBP","RGBA",{}),
                ("WEBP","RGBA",dict(lossless=True,exif=b"Exif\0\0sample data")),
                ("BMP","P",{}),("BMP","RGB",{}),("BMP","RGBA",{})]:
            image=Image.frombytes("RGBA",(79,53),Random(99).randbytes(79*53*4)).convert(mode)
            out=io.BytesIO()
            image.save(out,format=fmt,**options)
            data=out.getvalue()
            original=Image.open(io.BytesIO(data))
            original.load()
            assert original.size==image.size
            src[f"{fmt.lower()}-{mode}-{len(options)}"]=data
        src["iso-disc"]=disc()
    return src


def packed(src, aligned=False):
    positions={}
    data=bytearray(4096 if aligned else 79)
    for name,item in src.items():
        positions[len(data)]=name
        data+=item
        if aligned:
            data+=bytes(-len(data)%4096)
        else:
            data+=b"."
    return bytes(data)+bytes(4096), positions


def exact(exe,src):
    image,pos=packed(src)
    for width in (17,4096,1<<20):
        summary,found,receipts=trial(exe,image,RULES,"--window",width)
        assert len(found)==len(src)==len(receipts),(width,len(found),len(receipts),[(x["driver"],x["grade"],x["region"],x["evidence"][-1]) for x in found if x["grade"]!="structured"])
        delivered={i["candidate_id"]:i["sha256"] for i in receipts}
        for c in found:
            name=pos[c["region"]["offset"]]
            expected=src[name]
            assert c["driver"]==name.split("-")[0]
            assert c["grade"]=="structured" and c["provenance"]=="unknown"
            assert c["region"]["length"]==len(expected) and delivered[c["id"]]==digest(expected)
            if c["driver"]=="iso":
                assert "32768" in c["evidence"][0]["reason"]
        assert summary["written"]==sum(map(len,src.values()))
        assert summary["outer_structured_ranges"]==len(src) and "outer_verified_ranges" not in summary
    print("FC03 fixed-length",len(src),"objects",summary["written"],"bytes x 3 windows")
    assert not trial(exe,image,[])[2]
    assert not trial(exe,image,RULES,"--directory","private")[2]
    body=src["webp-vp8l"]
    summary,_,r=trial(exe,image,RULES,"--match-sha256",digest(body))
    assert len(r)==1 and r[0]["sha256"]==digest(body) and summary["digest_checks"]==len(src)
    print("FC03 default selection, directory restriction and original digest passed")


def damage(exe,src):
    for name,offset in [("bmp-main",18),("wav-pcm",32),("webp-vp8l",20),
                        ("webp-vp8",23),("sqlite-512",92),("sqlite-4096",17),
                        ("sqlite-65536",100),("iso-disc",32768+85)]:
        if name not in src:
            continue
        driver=name.split("-")[0]
        body=src[name]
        wrong=bytearray(body)
        wrong[offset]^=0x25
        for image,extra in [(wrong,[]),(body[:-1],[]),(body,["--max-record",len(body)-1])]:
            _,_,r=trial(exe,image,[driver],*extra)
            assert not r,(name,len(image),extra,r)
    print("FC03 false sizes, signature variants, truncation and record limits passed")
    for name,offset in [("bmp-top",100),("wav-odd",53),("webp-vp8",31),
                        ("sqlite-512",4096),("iso-disc",13)]:
        if name not in src:
            continue
        body=src[name]
        d=[name.split("-")[0]]
        gap=["--gap",f"{offset}:5"]
        for allow in ([],["--allow-partial"]):
            s,c,r=trial(exe,body,d,*gap,*allow)
            assert len(c)==1 and c[0]["grade"]=="partial" and s["status"]=="partial",(name,s,c)
            assert len(r)==(2 if allow else 0)
            if allow:
                assert [(i["logical"]["offset"],i["sha256"]) for i in r]==[
                    (0,digest(body[:offset])),(offset+5,digest(body[offset+5:]))]
        assert not trial(exe,body,d,*gap,"--allow-partial","--match-sha256",digest(body))[2]
    print("FC03 internal gaps retain offsets, no partial file matches a digest")
    if "iso-disc" in src:
        image=src["iso-disc"]
        assert not trial(exe,image,["iso"],"--read",f"1:{len(image)-1}")[1]
        for delta in (0,132,2048+82,4096):
            assert not trial(exe,image,["iso"],"--gap",f"{32768+delta}:1","--allow-partial")[2]
        print("FC03 ISO primary, supplementary and terminator gaps, one-byte authorization cut passed")


def limits(exe,src):
    wav=src["wav-pcm"]
    inner=src["webp-vp8l"]
    noise=(b"BM"*20000+b"RIFF\0\0\0\0AVI "*20000)
    assert len(trial(exe,noise+wav,["bmp","wav","webp"],"--max-candidates",1)[2])==1
    nested=pcm(b"x"*78+inner+b"y"*54)
    s,c,r=trial(exe,nested,["wav","webp"],"--outer-only")
    assert len(c)==2 and len(r)==1 and r[0]["sha256"]==digest(nested) and s["nested_report_only"]==1
    assert s["outer_structured_ranges"]==s["nested_structured_ranges"]==1
    assert "outer_verified_ranges" not in s and "nested_verified_ranges" not in s
    invalid=bytearray(nested)
    invalid[32]^=2
    s,c,r=trial(exe,invalid,["wav","webp"],"--outer-only")
    assert len(r)==1 and r[0]["sha256"]==digest(inner)
    for rule,key,delta in [("wav","wav-pcm",8),("bmp","bmp-main",13),
                           ("iso","iso-disc",32772)]:
        if key not in src:
            continue
        prefix=b"!"*((4<<20)-delta)
        _,c,r=trial(exe,prefix+src[key]+b"junk",[rule],"--window",65536)
        assert len(c)==len(r)==1 and c[0]["region"]["offset"]==len(prefix)
        assert r[0]["sha256"]==digest(src[key])
    print("FC03 weak probes, nested suppression and 4 MiB batch boundaries passed")


def baseline(exe,src,legacy,destination,rules=RULES,suite="FC03"):
    from baseline import store_image,run_one
    directory=Path(destination)
    directory.mkdir(mode=0o700)
    for label,aligned in [("sector",True),("shift",False)]:
        image,_=packed(src,aligned)
        file=store_image(directory,label,image,src)
        union=set()
        for size in (0,512,1024,2048,4096,65536):
            opts=[] if not size else ["--blocksize",str(size),"--min-conf","0"]
            old=run_one(file,f"old-{size}",[legacy,"$INPUT","--recover","$OUT","--json",*opts],src,lambda _:True)
            assert old["exit"]==0
            union.update(old["confirmed"])
            if not size:
                for entry in old["items"]:
                    if entry.get("role")!="payload" or entry.get("matches") or "digest" not in entry:
                        continue
                    # Never reopen an old output that could be a symbolic link.
                    # Compare its reported digest against each original prefix.
                    n=entry["length"]
                    prefix=[(k,n,len(b)) for k,b in src.items()
                            if 0<n<len(b) and digest(b[:n])==entry["digest"]]
                    if prefix:
                        print(suite,label,"default prefix",prefix)
                    # Record padding separately. A file with extra zeros
                    # may still contain every original byte.
                    if suite.startswith("FC04"):
                        zero_tail=[(k,n-len(b)) for k,b in src.items()
                                   if 0<n-len(b)<=65536 and digest(b+bytes(n-len(b)))==entry["digest"]]
                        if zero_tail:
                            print(suite,label,"default extra zeros",zero_tail)
        new=run_one(file,"dre",[exe,*arguments(rules)],src,lambda path:path.endswith(".bin"),dre=True)
        assert new["exit"]==0
        assert union<=set(new["confirmed"])==set(src)
        print(suite,label,"legacy union",len(union),"DRE",len(new["confirmed"]),
              "known targets",len(src),"legacy misses",sorted(set(src)-union))


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use the designated lab with assertions enabled")
    binary=Path(sys.argv[1]).resolve()
    examples=samples(os.getenv("DRE_MEDIA")=="1")
    if len(sys.argv)>2:
        baseline(binary,examples,Path(sys.argv[2]).resolve(),sys.argv[3])
    else:
        exact(binary,examples)
        damage(binary,examples)
        limits(binary,examples)

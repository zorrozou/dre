"""Independent JPEG/GIF/PNG boundaries, interior markers and recovery grades."""
from base64 import b64decode
from io import BytesIO
import os
from pathlib import Path
from random import Random
from struct import pack, unpack
import sys
from zlib import crc32

from acceptance import digest
from binary import trial,packed,baseline

# Pillow 12.1.1, optimized 4 by 3 gray originals. The larger fixture
# set is produced afresh with independent decoders on the lab host.
JPEG=b64decode("/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAADAAQBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAABv/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8ABv/Z")
PNG=b64decode("iVBORw0KGgoAAAANSUhEUgAAAAQAAAADCAAAAACRn/EaAAAAEElEQVR42mN0YWBgYGKAEQAD9ABKASCgpgAAAABJRU5ErkJggg==")
GIF=b64decode("R0lGODdhBAADAIEAAERERAAAAAAAAAAAACwAAAAABAADAAAICAABCBxIUGBAADs=")
RULES=["jpeg","png","gif"]


def chunk(kind,b):
    return pack(">I",len(b))+kind+b+pack(">I",crc32(kind+b))


def block(tag,contents):
    return b"\xff"+bytes([tag])+pack(">H",len(contents)+2)+contents


def comment(payload):
    return b"\x21\xfe"+b"".join(bytes([len(payload[i:i+255])])+payload[i:i+255]
                                for i in range(0,len(payload),255))+b"\0"


def split_png(img):
    at=img.index(b"IDAT")-4
    length=unpack(">I",img[at:at+4])[0]
    payload=img[at+8:at+8+length]
    return (img[:at]+chunk(b"IDAT",payload[:10])+chunk(b"IDAT",b"")
            +chunk(b"IDAT",payload[10:])+img[at+12+length:])


def pictures(extended):
    data={
        "jpeg-mono":JPEG,
        "jpeg-false-end":JPEG[:2]+block(0xfe,b"hidden\xff\xd9marker"*11)+JPEG[2:],
        "jpeg-bare":JPEG[:2]+JPEG[4+int.from_bytes(JPEG[4:6],"big"):],
        "gif-87":GIF,
        "gif-89":b"GIF89a"+GIF[6:-1]+comment(b"not;the;end"*43)+b";",
        "png-mono":PNG,
        "png-idats":split_png(PNG),
        "png-false-end":PNG[:33]+chunk(b"drEy",PNG[-12:]*11)+PNG[33:],
    }
    if extended:
        from PIL import Image
        for i,(name,mode,options) in enumerate([
            ("jpeg-sequential","RGB",dict(quality=95)),
            ("jpeg-progressive","RGB",dict(progressive=True)),
            ("jpeg-restart","RGB",dict(restart_marker_blocks=4)),
            ("jpeg-cmyk","CMYK",{}),
            ("jpeg-exif","RGB",dict(exif=b"Exif\0\0II*\x00\x08\x00\x00\x00"+bytes(6))),
            ("gif-interlace","P",dict(interlace=True,comment=b"A;B;"*1000)),
            ("gif-many","P",dict(save_all=True,loop=2,duration=45,disposal=2)),
            ("png-color","RGBA",{}),("png-palette","P",{}),
            ("png-grayscale","L",{}),("png-1bit","1",{}),
        ]):
            base=Image.frombytes("RGB",(151,95),Random(900+i).randbytes(151*95*3))
            bitmap=base.convert(mode)
            if name=="gif-many":
                options["append_images"]=[base.transpose(op).convert(mode) for op in
                                          (Image.Transpose.FLIP_LEFT_RIGHT,Image.Transpose.FLIP_TOP_BOTTOM)]
            f=BytesIO()
            bitmap.save(f,format=name.split("-")[0].upper(),**options)
            data[name]=f.getvalue()
        assert data["jpeg-progressive"].count(b"\xff\xda")>1
        assert b"\xff\xdd" in data["jpeg-restart"] and b"\xff\xd0" in data["jpeg-restart"]
        assert b"Exif\0\0" in data["jpeg-exif"]
        for name,img in data.items():
            with Image.open(BytesIO(img)) as decoder:
                for i in range(getattr(decoder,"n_frames",1)):
                    decoder.seek(i)
                    decoder.load()
                if name=="gif-many":
                    assert decoder.n_frames==3
    assert len(set(map(digest,data.values())))==len(data)
    return data


def exact(exe,src):
    image,positions=packed(src)
    for window in (19,4096,1<<20):
        s,c,r=trial(exe,image,RULES,"--window",window)
        good={x["candidate_id"]:x["sha256"] for x in r}
        actual={x["region"]["offset"]:x for x in c}
        assert len(c)==len(src)==len(r),(len(c),len(r),[(positions.get(x["region"]["offset"]),x["grade"],x["evidence"]) for x in c if x["id"] not in good])
        for start,name in positions.items():
            a=actual[start]
            assert a["driver"]==name.split("-")[0]
            assert a["region"]["length"]==len(src[name])
            assert good[a["id"]]==digest(src[name]),name
            assert a["grade"]==("verified" if name.startswith("png") else "structured")
            if name=="jpeg-exif":
                assert a["codec"]=="jpeg-exif"
        verified=sum(k.startswith("png") for k in src)
        assert s["outer_verified_ranges"]==verified
        assert s["outer_structured_ranges"]==len(src)-verified
        assert s["written"]==sum(map(len,src.values()))
    for key,img in [("jpeg",JPEG),("gif",GIF),("png",PNG)]:
        for width in (1,3,13):
            s,c,r=trial(exe,b"!"+img+img,[key],"--window",width)
            assert len(r)==2 and all(x["sha256"]==digest(img) for x in r)
        s,c,r=trial(exe,bytes((4<<20)-2)+img+b"trailing",[key])
        assert len(c)==len(r)==1 and r[0]["sha256"]==digest(img)
    print("IMG01",len(src),"pictures",sum(map(len,src.values())),"bytes, 3 windows, adjacent same signatures and 4 MiB seams")


def nested(exe):
    for label,outer,inner in [
        ("JPEG thumbnail",JPEG[:2]+block(0xe2,b"abc"+JPEG+b"end")+JPEG[2:],JPEG),
        ("GIF comment",GIF[:-1]+comment(PNG)+b";",PNG),
        ("PNG ancillary",PNG[:33]+chunk(b"drEy",GIF)+PNG[33:],GIF)]:
        for opts in [[],["--outer-only"],["--outer-only","--match-sha256",digest(inner)]]:
            s,c,r=trial(exe,outer,RULES,*opts)
            assert len(c)==2 and len(r)==(1 if opts else 2),(label,s,c)
            assert {x["sha256"] for x in r}==({digest(outer),digest(inner)} if not opts else
                     {digest(inner)} if len(opts)>1 else {digest(outer)})
        print("IMG01",label,"both boundaries, outer selection and known inner hash")
    outer=bytearray(PNG[:33]+chunk(b"drEy",GIF)+PNG[33:])
    outer[-1]^=1
    s,c,r=trial(exe,outer,RULES,"--outer-only")
    assert len(r)==1 and r[0]["sha256"]==digest(GIF)
    assert sorted(x["grade"] for x in c)==["invalid","structured"]


def controls(exe):
    for rule,img in zip(RULES,[JPEG,PNG,GIF],strict=True):
        for source,opts in [(img[:-1],[]),(img,["--max-record",len(img)-1]),
                            (img,["--directory","Docs"]),(img,["--gap","2:1"]),
                            (img,["--match-sha256",digest(img+b"X")])]:
            assert not trial(exe,source,[rule],*opts)[2],(rule,opts)
    for at in [PNG.index(b"IDAT")+6,len(PNG)-1,30]:
        bad=bytearray(PNG)
        bad[at]^=7
        _,c,r=trial(exe,bad,["png"],"--allow-partial")
        assert not r and c[0]["grade"]=="invalid"
    # A second signature starts a complete independent object at byte 33.
    s,c,r=trial(exe,PNG[:33]+PNG,["png"],"--outer-only")
    assert [(x["region"]["offset"],x["grade"]) for x in c]==[(0,"unverified"),(33,"verified")]
    assert len(r)==1 and r[0]["sha256"]==digest(PNG)
    for label,img in [
        ("png",PNG[:33]+chunk(b"ZJFX",b"")+PNG[33:]),
        ("png",PNG[:33]+PNG[-12:]),("png",PNG[:33]+PNG[8:33]+PNG[33:]),
        ("gif",GIF[:25]+b";"),("gif",GIF[:-2]+b"\x80;"),
        ("gif",GIF[:25]+b"\x21\xf9\x07\x01\x02\x03\x04\0"+GIF[25:]),
        ("gif",GIF[:27]+b"\xff\xff"+GIF[29:]),
        ("jpeg",JPEG[:2]+b"\xff\xe1\x00\x01"+JPEG[2:]),
        ("jpeg",JPEG[:-2]+b"\xff\xd3\x00\xff\xd9"),
        ("jpeg",JPEG[:JPEG.index(b"\xff\xda")]+b"\xff\xd9"),
        ("jpeg",JPEG[:-2]+b"\xff\x00\xd9")]:
        assert not trial(exe,img,[label],"--allow-partial")[2],label
    for rule,img,cut in [("png",PNG,44),("gif",GIF,39)]:
        opts=["--gap",f"{cut}:2"]
        assert not trial(exe,img,[rule],*opts)[2]
        s,c,r=trial(exe,img,[rule],*opts,"--allow-partial")
        assert len(c)==1 and c[0]["grade"]=="partial"
        assert [(i["logical"]["offset"],i["sha256"]) for i in r]==[
            (0,digest(img[:cut])),(cut+2,digest(img[cut+2:]))]
    _,c,r=trial(exe,JPEG,["jpeg"],"--gap",f"{len(JPEG)-3}:1","--allow-partial")
    assert not r and c[0]["grade"]=="unverified"
    print("IMG01 limits, bad lengths and CRC, nested markers, missing payloads, no guessed tail")


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use a designated lab with assertions enabled")
    exe=Path(sys.argv[1]).resolve()
    src=pictures(os.getenv("DRE_MEDIA")=="1")
    if len(sys.argv)>2:
        baseline(exe,src,Path(sys.argv[2]).resolve(),sys.argv[3],RULES,"IMG01")
    else:
        exact(exe,src)
        nested(exe)
        controls(exe)

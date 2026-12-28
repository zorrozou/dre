"""Raw carving using independent TIFF writers. Never infer EOF from disk padding."""
from io import BytesIO
import os
from pathlib import Path
from random import Random
from struct import pack
import sys

from acceptance import digest
from binary import trial
from formatcases import no_export, score, seam


def layout(seed=1, *, big=False, order="<", last=False, tiles=False, planar=1, pages=1,
           sub=False, meta=False, pad=0):
    # Keep the original directory, values and span positions for negative tests.
    image = bytearray()
    points = {}
    f = "Q" if big else "I"
    size, stride = (8, 20) if big else (4, 12)
    field = 16 if big else 4
    rnd = Random(seed)

    def word(fmt, *args):
        return pack(order+fmt, *args)

    def put(b, align=None):
        unit = align or (8 if big else 2)
        image.extend(bytes(-len(image) % unit))
        at = len(image)
        image.extend(b)
        return at

    def write(at, b):
        assert at+len(b) <= len(image)
        image[at:at+len(b)] = b

    def header(entries):
        return word("Q" if big else "H", entries)

    def directory(n):
        return put(header(n)+bytes(stride*n+size))

    def save(at, table, key):
        p = at+len(header(0))
        for tag, (typ, data) in sorted(table.items()):
            fmt = {2: "B", 3: "H", 4: "I", 7: "B", 13: "I", 16: "Q", 18: "Q"}[typ]
            b = word(str(len(data))+fmt, *data)
            a = p+stride-size
            loc = a
            if len(b) > size:
                loc = put(b)
                b = word(f, loc)
            points[key, tag] = p, a, loc
            write(p, word("HH"+f, tag, typ, len(data))+b.ljust(size, b"\0"))
            p += stride
        points[key, "next"] = p
        return p

    def page(key, add_sub=False, exif=False):
        channels = 1 if planar == 1 else 3
        w, h = (29, 26) if tiles else (19, 13)
        factors = channels if planar == 2 else 1
        step = channels//factors
        chunks = [16*16*step]*4 if tiles else [5*w*step, 5*w*step, 3*w*step]
        chunks *= factors
        table = {256: (4, [w]), 257: (4, [h]), 258: (3, [8]*channels), 259: (3, [1]),
                 262: (3, [1 if channels == 1 else 2]), 277: (3, [channels]),
                 284: (3, [2 if planar == 2 else 1]), 305: (2, b"Sample writer\0")}
        if tiles:
            table.update({322: (4, [16]), 323: (4, [16]), 325: (field, chunks)})
        else:
            table.update({278: (4, [5]), 279: (field, chunks)})
        n = len(table)+1+int(add_sub)+int(exif)
        if not last:
            at = directory(n)
        if add_sub:
            child, _ = page("child")
            table[330] = (18 if big else 13, [child])
        if exif:
            aux = directory(1)
            save(aux, {36867: (2, b"2000:01:01 00:00:00\0")}, "metadata")
            table[34665] = (field, [aux])
        if last:
            image.extend(bytes(pad))
            offsets = [put(rnd.randbytes(n), 1) for n in chunks]
            at = directory(n)
        else:
            offsets = [0]*len(chunks)
        tag = 324 if tiles else 273
        table[tag] = (field, offsets)
        ptr = save(at, table, key)
        if not last:
            image.extend(bytes(pad))
            offsets = [put(rnd.randbytes(n), 1) for n in chunks]
            start = points[key, tag][-1]
            write(start, word(str(len(offsets))+f, *offsets))
        points[key, "data"] = offsets
        points[key, "dir"] = at
        return at, ptr

    put(b"II" if order == "<" else b"MM")
    image.extend(word("HHH", 43, 8, 0) if big else word("H", 42))
    next_ptr = len(image)
    image.extend(bytes(size))
    for i in range(pages):
        at, new_ptr = page(i, sub and i == 0, meta and i == 0)
        write(next_ptr, word(f, at))
        next_ptr = new_ptr
    return bytes(image), points


def samples():
    out = {}
    for big in (False, True):
        for order in ("<", ">"):
            for i, flags in enumerate(({}, {"last": True}, {"tiles": True, "planar": 3},
                    {"planar": 2, "pages": 3}, {"tiles": True, "planar": 2, "last": True},
                    {"sub": True, "meta": True, "pages": 2, "pad": 12})):
                name = ("big" if big else "classic")+("le" if order == "<" else "be")+str(i)
                out[name] = layout(i+3, big=big, order=order, **flags)[0]
    return out


def libtiff_readback(src):
    # Call the independent reader only on our own bounded synthetic layouts.
    # This includes big-endian BigTIFF even when the Python plug-in cannot open it.
    from ctypes import CDLL, byref, c_char_p, c_int, c_uint32, c_void_p, POINTER
    from tempfile import TemporaryDirectory
    lib = CDLL("libtiff.so.6")

    def bind(name, result, *args):
        fn = getattr(lib, name)
        fn.argtypes = args
        fn.restype = result
        return fn

    op = bind("TIFFOpen", c_void_p, c_char_p, c_char_p)
    close = bind("TIFFClose", None, c_void_p)
    get = bind("TIFFGetField", c_int, c_void_p, c_uint32)
    decode = bind("TIFFReadRGBAImage", c_int, c_void_p, c_uint32, c_uint32, POINTER(c_uint32), c_int)
    advance = bind("TIFFReadDirectory", c_int, c_void_p)
    read = 0
    with TemporaryDirectory() as tmp:
        file = Path(tmp)/"sample.tif"
        for key, b in src.items():
            file.write_bytes(b)
            handle = op(os.fsencode(file), b"r")
            assert handle, key
            try:
                count = 0
                while True:
                    w, h = c_uint32(), c_uint32()
                    assert get(handle, 256, byref(w)) and get(handle, 257, byref(h))
                    assert (w.value, h.value) == ((29, 26) if key.endswith(("2", "4")) else (19, 13))
                    buf = (c_uint32*(w.value*h.value))()
                    assert decode(handle, w, h, buf, 1) == 1, key
                    count += 1
                    assert count <= 3
                    if not advance(handle):
                        break
                assert count == (3 if key.endswith("3") else 2 if key.endswith("5") else 1), key
                read += count
            finally:
                close(handle)
    return read


def external(src):
    from PIL import Image, features
    from PIL import __version__
    read = libtiff_readback(src)
    print("FC04j Pillow", __version__, "libtiff", features.version("libtiff"), read, "pages read", flush=True)
    result = {}
    for comp in ("raw", "tiff_lzw", "packbits", "tiff_adobe_deflate", "jpeg", "group4"):
        for i, wh in enumerate(((58, 44), (307, 113))):
            b = BytesIO()
            w, h = wh
            mode = "1" if comp == "group4" else "RGB"
            raw = Random(166+i).randbytes(((w+7)//8 if mode == "1" else w*3)*h)
            first = Image.frombytes(mode, wh, raw)
            first.save(b, "TIFF", compression=comp)
            with Image.open(BytesIO(b.getvalue())) as check:
                check.load()
                assert check.size == wh
                if comp != "jpeg":
                    assert check.tobytes() == first.tobytes()
            result[f"{comp}-{i}"] = b.getvalue()
    return result


def thumbnail(exe):
    from pictures import JPEG
    raw, points = layout()
    data = bytearray(raw)
    data.extend(bytes(-len(raw) % 2))
    start = len(data)
    pos = points[0, "next"]
    data[pos:pos+4] = pack("<I", start)
    jpeg_at = start+2+12*3+4
    data.extend(pack("<H", 3))
    for tag, typ, value in ((259, 3, 6), (513, 4, jpeg_at), (514, 4, len(JPEG))):
        data.extend(pack("<HHII", tag, typ, 1, value))
    data.extend(bytes(4))
    assert len(data) == jpeg_at
    raw = bytes(data)+JPEG
    for flags, want in (([], [raw, JPEG]), (["--outer-only"], [raw]),
                        (["--outer-only", "--match-sha256", digest(JPEG)], [JPEG])):
        _, c, r = trial(exe, raw, ["tiff", "jpeg"], *flags)
        assert len(c) == 2 and sorted(v["sha256"] for v in r) == sorted(map(digest, want))
    # Keep SOI, EOI and declared length, break an internal marker.
    no_export(exe, "tiff", bytes(data)+JPEG[:2]+bytes(2)+JPEG[4:])
    no_export(exe, "tiff", raw, "--gap", f"{jpeg_at+4}:1")
    print("FC04j one TIFF and its JPEG thumbnail with independent boundaries", flush=True)


def cases(exe):
    # Last offsets and their storage can be on either side of the directory.
    seam(exe, "tiff", layout(tiles=True, last=True)[0], 4)
    # The writer label follows the strip arrays. Losing it does not hide a
    # length, but the whole image must still remain unavailable.
    opaque, pts = layout(last=True)
    missing = pts[0, 305][2]+2
    _, c, r = trial(exe, opaque, ["tiff"], "--gap", f"{missing}:1")
    assert not r and len(c) == 1 and c[0]["grade"] == "partial", c
    _, _, r = trial(exe, opaque, ["tiff"], "--allow-partial", "--gap", f"{missing}:1")
    assert [x["sha256"] for x in r] == [digest(opaque[:missing]), digest(opaque[missing+1:])]
    bad = []
    for big in (False, True):
        raw, p = layout(big=big, pages=2, meta=True, sub=True)
        size, fmt = (8, "<Q") if big else (4, "<I")
        root = p[0, "dir"]
        start = p[0, "data"][0]

        def change(at, b):
            assert 0 <= at <= len(raw)-len(b)
            bad.append(raw[:at]+b+raw[at+len(b):])

        change(p[0, 256][0], pack("<H", 257))       # duplicate tag
        change(p[0, 257][0]+2, pack("<H", 41))     # unsupported field
        change(p[0, 256][2], bytes(4))
        change(p[0, 258][2], bytes(2))
        change(p[0, 277][2], pack("<H", 2))
        change(p[0, 273][0]+4, pack(fmt, 2))         # array cardinality
        change(p[0, 279][2], pack(fmt, 21))           # short uncompressed row
        change(p[0, 273][2]+size, pack(fmt, start+1))
        change(p[0, 273][2], pack(fmt, root))         # aliases metadata
        change(p[0, 330][2], pack(fmt, root))
        change(p[0, "next"], pack(fmt, root))
        change(p[1, "next"], pack(fmt, p["child", "dir"]))
        change(p[0, 34665][2], bytes(size))
        change(p[0, 305][0]+4, b"\xff"*size)
        change(p[0, 279][1], b"\xff"*size)
        if big:
            change(6, pack("<H", 1))
            change(8, b"\xff"*8)
            change(root, b"\xff"*8)
        no_export(exe, "tiff", raw, "--gap", f"{p[0, 273][2]}:1")
        no_export(exe, "tiff", raw, "--gap", f"{p['child', 'dir']}:1")
    raw, p = layout(tiles=True, planar=2)
    bad.append(raw[:p[0, 322][2]]+bytes(4)+raw[p[0, 322][2]+4:])
    bad.append(layout(pad=4096)[0])
    b, p = layout(pad=24)
    j = p[0, "data"][0]-12
    bad.append(b[:j]+b"foreign"+b[j+7:])
    for raw in bad:
        no_export(exe, "tiff", raw)

    raw, p = layout(big=True, order=">", tiles=True, planar=3)
    pos = p[0, "data"][2]+17
    flags = ["--gap", f"{pos}:1"]
    _, c, r = trial(exe, raw, ["tiff"], *flags)
    assert not r and len(c) == 1 and c[0]["grade"] == "partial", c
    _, _, r = trial(exe, raw, ["tiff"], "--allow-partial", *flags)
    assert [(v["logical"]["offset"], v["sha256"]) for v in r] == [
        (0, digest(raw[:pos])), (pos+1, digest(raw[pos+1:]))]
    no_export(exe, "tiff", raw, "--match-sha256", digest(raw), *flags)
    # Structural confidence cannot establish that even readable pixels are right.
    b = raw[:pos]+bytes([raw[pos] ^ 2])+raw[pos+1:]
    _, c, r = trial(exe, b+bytes(32), ["tiff"])
    assert c[0]["grade"] == "structured" and len(r) == 1 and r[0]["sha256"] == digest(b)
    no_export(exe, "tiff", b, "--match-sha256", digest(raw))
    print("FC04j", len(bad), "refusals, four metadata gaps, pixel gap and altered pixel", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Use the designated lab with assertions enabled")
    exe = sys.argv[1]
    src = samples()
    if os.getenv("DRE_TIFF") == "1":
        src.update(external(src))
    score(exe, "tiff", src, dict.fromkeys(src, "structured"), Path(sys.argv[2]) if len(sys.argv) > 2 else None)
    thumbnail(exe)
    cases(exe)
    if worker := os.environ.get("DRE_RESTART_TEST"):
        from recordcases import restart
        objects = [layout(i+11, order="<" if i%2 else ">", big=bool(i%3),
                          tiles=i%4 == 0, last=i%5 == 0, pages=i%3+1)[0] for i in range(71)]
        restart(exe, Path(worker), "tiff", objects, at_checkpoint=64)

"""Independent class table construction and byte comparison. No Java execution."""
import os
from pathlib import Path
from struct import pack
import sys
from zipfile import ZipFile

from acceptance import digest
from binary import trial
from formatcases import no_export, score, seam

MAGIC = bytes.fromhex("cafebabe")
BODY = bytes.fromhex("2ab70009b1")  # Object constructor and return


def shorts(*vals):
    return pack(">"+str(len(vals))+"H", *vals)


def utf(b):
    return b"\x01"+shorts(len(b))+b


def attr(index, body):
    return pack(">HI", index, len(body))+body


def definition(name=b"Example", major=61, minor=0, *, extra=None, extended=False,
               handlers=b"", suffix=b"", code=BODY, mutf=None):
    # Fixed reference indices, including forward references.
    pool = [utf(name), b"\x07"+shorts(1), utf(b"java/lang/Object"), b"\x07"+shorts(3),
            utf(b"<init>"), utf(b"()V"), utf(b"Code"), b"\x0c"+shorts(5, 6),
            b"\x0a"+shorts(4, 8), utf(b"SourceFile"), utf(name+b".java")]
    fields = []
    attrs = [attr(10, shorts(11))]
    if mutf is not None:
        pool.extend([utf(mutf), b"\x08"+shorts(12)])
    if extended:
        assert len(pool) == 11
        pool.extend([utf(b"someField"), utf(b"J"), utf(b"ConstantValue"),
                     b"\x05"+pack(">q", 1145), b"", b"\x06"+pack(">d", 12.5), b"",
                     utf(b"LineNumberTable")])
        fields.append(shorts(0x19, 12, 13, 1)+attr(14, shorts(15)))
    if extra is not None:
        pool.append(utf(b"AdditionalInfo"))
        attrs.append(attr(len(pool), extra))
    inner = shorts(1)+attr(19, shorts(1, 0, 3)) if extended else shorts(0)
    body = (pack(">HHI", 1, 1, len(code))+code+shorts(len(handlers)//8)+handlers+inner+suffix)
    method = shorts(1, 5, 6, 1)+attr(7, body)
    return (MAGIC+shorts(minor, major, len(pool)+1)+b"".join(pool)
            +shorts(0x21, 2, 4, 0, len(fields))+b"".join(fields)+shorts(1)+method
            +shorts(len(attrs))+b"".join(attrs))


def module():
    pool = [utf(b"module-info"), b"\x07"+shorts(1), utf(b"Module"), utf(b"sample"),
            b"\x13"+shorts(4), utf(b"java.base"), b"\x13"+shorts(6)]
    body = shorts(5, 0, 0, 1, 7, 0x8000, 0, 0, 0, 0, 0)
    return (MAGIC+shorts(0, 53, len(pool)+1)+b"".join(pool)
            +shorts(0x8000, 2, 0, 0, 0, 0, 1)+attr(3, body))


def samples():
    src = {"v"+str(v): definition(major=v, minor=3 if v == 45 else 0)
           for v in (45, 46, 49, 50, 51, 52, 53, 55, 56, 59, 61, 63, 64, 65, 66, 67, 68, 69, 70)}
    src.update({"module": module(), "preview": definition(major=65, minor=65535),
                "long": definition(extended=True), "empty": definition(mutf=b""),
                "mutf": definition(mutf=bytes.fromhex("c080eda0bdedb882")),
                "width": definition(mutf=b"x"*65535), "large": definition(extra=b"opaque"*3117),
                "empty-extra": definition(extra=b"")})
    return src


def from_jars():
    # Independently sized entries, small enough for the six-mode legacy comparison.
    records = {}
    seen = set()
    root = os.environ.get("DRE_CLASS_JARS")
    if root:
        for i, path in enumerate(sorted(Path(root).glob("*.jar"))):
            n = 0
            with ZipFile(path) as f:
                for info in f.infolist():
                    if not info.filename.endswith(".class") or not 24 <= info.file_size <= 9000:
                        continue
                    raw = f.read(info)
                    if raw.count(MAGIC) != 1 or digest(raw) in seen:
                        continue
                    assert raw.startswith(MAGIC) and len(raw) == info.file_size
                    seen.add(digest(raw))
                    records[f"entry-{i}-{n}"] = raw
                    n += 1
                    if n == 12:
                        break
            assert n == 12
        assert records
    return records


def exercise(exe):
    raw = definition()
    seam(exe, "class", raw, 4)
    damaged = [definition(major=45, minor=2), definition(major=65, minor=1),
               definition(major=71), module()[:-2]+shorts(1), definition(code=b""), definition(code=bytes(65536)),
               definition(handlers=shorts(0, 5, 5, 0)), definition(handlers=shorts(2, 2, 1, 0)),
               definition(handlers=shorts(2, 3, 1, 8)), definition(suffix=b"z"),
               raw.replace(b"\x0a"+shorts(4, 8), b"\x0a"+shorts(4, 3)),
               raw.replace(b"\x07"+shorts(3), b"\x07"+shorts(0)),
               raw[:-2]+shorts(40), raw[:-2]+shorts(4), module()[:-22]+bytes(22),
               raw.replace(b"Code", b"None"),
               definition(extended=True).replace(attr(14, shorts(15)), attr(14, shorts(16)))]
    damaged += [definition(mutf=s) for s in (b"\0", b"\xc0", b"\xc0\x81", b"\xc1\x80",
                b"\x80", b"\xe0\xa0", b"\xe0\x9f\x80", b"\xf0\x9f\x98\x80")]
    for item in damaged:
        no_export(exe, "class", item)
    # Unknown payload bytes must not be guessed or silently reassembled.
    pos = raw.index(BODY)+2
    flags = ["--gap", f"{pos}:1"]
    _, c, r = trial(exe, raw, ["class"], *flags)
    assert not r and len(c) == 1 and c[0]["grade"] == "partial", c
    _, _, r = trial(exe, raw, ["class"], "--allow-partial", *flags)
    assert [(v["logical"]["offset"], v["sha256"]) for v in r] == [
        (0, digest(raw[:pos])), (pos+1, digest(raw[pos+1:]))]
    no_export(exe, "class", raw, "--match-sha256", digest(raw), *flags)
    no_export(exe, "class", raw, "--gap", "19:1")
    outer = definition(extra=raw)
    for opts, want in [([], [raw, outer]), (["--outer-only"], [outer]),
                       (["--outer-only", "--match-sha256", digest(raw)], [raw])]:
        _, _, r = trial(exe, outer, ["class"], *opts)
        assert sorted(x["sha256"] for x in r) == sorted(map(digest, want))
    from machobjects import multi, object_file
    thin = [object_file(True, True, 7), object_file(True, False, 8)]
    fat = multi(thin)
    for rules in (["class", "macho"], ["macho", "class"]):
        _, c, r = trial(exe, raw+fat, rules, "--window", 19)
        assert [(x["driver"], x["region"]["offset"]) for x in c][:2] == [
            ("class", 0), ("macho", len(raw))]
        assert len(c) == 4 and sorted(x["sha256"] for x in r) == sorted(map(digest, [raw, fat, *thin]))
    print("FC04i", len(damaged), "unsupported or broken, class vs Mach-O, nested, gap", flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Use the designated lab with assertions enabled")
    exe = sys.argv[1]
    src = {**samples(), **from_jars()}
    score(exe, "class", src, dict.fromkeys(src, "structured"), Path(sys.argv[2]) if len(sys.argv) > 2 else None)
    exercise(exe)
    if worker := os.environ.get("DRE_RESTART_TEST"):
        from recordcases import restart
        restart(exe, Path(worker), "class", [definition(f"Object{i}".encode()) for i in range(71)],
                at_checkpoint=64)

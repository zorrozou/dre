"""Verify logical validation without increasing file delivery authority."""
import gzip
import os
from pathlib import Path
from random import Random
import sys
from tempfile import TemporaryDirectory

import iso9660
import squashfs
from acceptance import cli, digest, record, run_job
from binary import packed, trial
from ext4 import kernel_image, tool
from lucene import make
from restart import Job, compare


def flags(*formats):
    return [v for name in formats for v in ("--check-stream", name)]


def exercise(exe, data, driver, *extra, live=True, formats=("lucene", "gzip")):
    with TemporaryDirectory() as d:
        opts = ["--driver", driver, *flags(*formats), *extra]
        if live:
            opts += ["--include-live"]
        s, c, r = run_job(exe, Path(d), data, opts)
        streams = [v["stream_check"] for v in c if v.get("stream_check")]
        assert s.get("streams_checked", 0) == len(streams)
        assert s.get("stream_records", 0) == sum(len(v.get("records", [])) for v in streams)
        assert all("stream_check" not in v for v in c if v["disposition"] == "withheld")
        return s, c, r


def one(items):
    [x] = items
    return x


def verified(x, driver, body, offset=0):
    assert x["driver"] == driver and x["grade"] == "verified", x
    assert x["result"] == "passed" and x["region"] == dict(offset=offset, length=len(body))
    assert x["readable"] == len(body)


def sections(exe):
    image, _ = iso9660.mini()
    b = iso9660.B
    raw = bytearray(image)
    content = make(b"BlockTreeTermsDict", 9, Random(111).randbytes(2*b+101-43))
    for i, where in enumerate([38, 25, 45]):
        part = content[i*b:(i+1)*b]
        raw[where*b:where*b+len(part)] = part
    assert content not in raw
    s, c, r = exercise(exe, raw, "iso9660", "--match-sha256", digest(content))
    assert s["streams_checked"] == 1 and s["stream_records"] == 1
    target = one(x for x in c if x.get("stream_check"))
    assert target["grade"] == "mapped" and one(r)["sha256"] == digest(content)
    assert [x["physical"] for x in target["content"]] == [38*b, 25*b, 45*b]
    verified(one(target["stream_check"]["records"]), "lucene", content)
    def pick(source, *more):
        s, c, r = exercise(exe, source, "iso9660", "--candidate", target["id"], *more)
        return one(c), r
    got, delivered = pick(raw, "--gap", f"{25*b+11}:73", "--allow-partial")
    view = got["stream_check"]
    assert got["grade"] == "partial" and view["gaps"] == [dict(offset=b+11, length=73)]
    part = one(view["records"])
    assert part["grade"] == "partial" and part["readable"] == len(content)-73 and part["result"] == "unknown"
    want = [(0, b), (b, 11), (b+84, b-84), (2*b, 101)]
    assert [(a["logical"], a["sha256"]) for a in delivered] == [
        (dict(offset=start, length=n), digest(content[start:start+n])) for start, n in want]
    got, r = pick(raw, "--gap", f"{25*b+11}:73")
    assert not r and "stream_check" not in got
    changed = raw.copy()
    changed[25*b+11] ^= 1
    got, r = pick(changed)
    assert got["grade"] == "mapped" and one(got["stream_check"]["records"])["grade"] == "invalid"
    assert one(r)["sha256"] != digest(content)
    _, _, wrong = trial(exe, raw, ["lucene"])
    assert not wrong
    s, c, r = exercise(exe, raw, "iso9660", "--directory", "unrelated")
    assert not r and "streams_checked" not in s
    print("VL03c ISO 38 -> 25 -> 45, checksum verified, 73-byte gap, corruption, selection and denial passed", flush=True)


def resident(exe):
    with TemporaryDirectory() as d:
        root = Path(d)
        path = root/"image"
        with path.open("xb") as f:
            f.truncate(48 << 20)
        tool("mkntfs", "-F", "-Q", "-s", 512, "-c", 4096, path)
        primary = make(b"BlockTreeTermsDict", 1, Random(17).randbytes(357))
        side = gzip.compress(b"side"*33, mtime=0)
        (root/"main").write_bytes(primary)
        (root/"notes").write_bytes(side)
        tool("ntfscp", path, root/"main", "/object")
        tool("ntfscp", "-N", "notes", path, root/"notes", "/object")
        image = path.read_bytes()
        s, c, r = exercise(exe, image, "ntfs")
        assert len(c) == len(r) == s["stream_records"] == 2
        assert sorted(v["sha256"] for v in r) == sorted(map(digest, [primary, side]))
        for a in c:
            label = a["file"]["key"].get("stream", "")
            if not label:
                assert len(a["content"]) >= 3
            verified(one(a["stream_check"]["records"]), "gzip" if label else "lucene", side if label else primary)
        print("VL03c NTFS resident record crossing fixups and independent named gzip stream", flush=True)


def sparse(exe):
    with TemporaryDirectory() as d:
        root = Path(d)
        path = root/"image"
        with path.open("xb") as f:
            f.truncate(32 << 20)
        tool("mkfs.ext4", "-q", "-F", "-b", 4096, path)
        payload = b"A"*(4096-27)+b"".join(bytes(4096)+bytes([i])*4096 for i in range(1, 10))
        body = make(b"BlockTreeTermsDict", 9, payload)
        (root/"item").write_bytes(body)
        tool("debugfs", "-w", "-R", f"write {root/'item'} /item", path)
        for live in (True, False):
            if not live:
                tool("debugfs", "-w", "-R", "rm /item", path)
            image = path.read_bytes()
            assert body not in image
            s, c, r = exercise(exe, image, "ext4", live=live)
            target = one(c)
            assert target["file"]["status"] == ("live" if live else "deleted")
            assert one(r)["sha256"] == digest(body)
            verified(one(target["stream_check"]["records"]), "lucene", body)
            assert sum(p["length"] for p in target["content"] if p["state"] == "known_zero") == 9*4096
            print("VL03c ext4", live, len(body), "bytes, nine proven sparse runs", flush=True)


def compressed(exe, worker):
    with TemporaryDirectory() as d:
        root = Path(d)
        many = {f"folder/f{i:03}":make(b"BlockTreeTermsDict", i, bytes([i+1])*8500) for i in range(70)}
        many["folder/empty"] = b""
        image = squashfs.make(many, alias=False)
        source = root/"input"
        source.write_bytes(image)
        source.chmod(0o400)
        spec = dict(members=[dict(id="data", path=str(source))], target="data")
        args = ["--driver", "squashfs", "--include-live"]
        def build(name, at=0):
            job = Job(exe, worker, root/name, spec, args)
            p = job.plan(*flags("gzip", "lucene"))
            assert p["request"]["stream_formats"] == ["lucene", "gzip"] and "+stream-lucene@lucene/3" in p["algorithm"]
            assert job.plan(*flags("lucene", "gzip")) == p
            if at:
                seen = job.stop(p, "stream-batch", second=at == 64)
                assert seen["summary"]["streams_checked"] == at and not seen.get("receipts")
                assert not job.output(p).exists()
                job.call("resume", p)
            else:
                job.call("run", p)
            result = job.report(p)
            assert sorted(job.files(p, result)) == sorted(many.values())
            job.call("resume", p)
            compare(job.report(p), result)
            return result
        direct = build("direct")
        for i in (32, 64):
            compare(build(f"break-{i}", i), direct)
        assert direct["summary"]["streams_checked"] == direct["summary"]["stream_records"] == 70
        for a in direct["candidates"]:
            name = a["file"]["links"][0]["path"]
            if many[name]:
                assert any(p["state"] == "decoded" for p in a["content"])
                verified(one(a["stream_check"]["records"]), "lucene", many[name])
            else:
                assert "stream_check" not in a
        job = Job(exe, worker, root/"index", spec, args)
        def complete(*opts):
            p = job.plan(*opts)
            job.call("run", p)
            return job.report(p)
        listed = complete("--save-index", "--list-only")
        target = next(a for a in direct["candidates"] if a["file"]["size"])
        opts = ["--from-index", listed["summary"]["index_id"], "--candidate", target["id"]]
        checked = complete(*opts, *flags("lucene", "gzip"))
        assert one(checked["candidates"]) == target
        plain = complete(*opts)
        assert "stream_check" not in one(plain["candidates"])
        saved = complete("--save-index", *flags("lucene"))
        checked = complete("--from-index", saved["summary"]["index_id"], "--candidate", target["id"], *flags("gzip"))
        assert not one(checked["candidates"])["stream_check"].get("records")
        assert source.read_bytes() == image
        print("VL03c SquashFS 70 decoded files, 1 empty, exits at 32/64, both index directions passed", flush=True)
        for bad in (["--list-only"], ["--check-stream", "lucene"], ["--check-stream", "ext4"], ["--check-stream", "bad-rule"]):
            cli(exe, "plan", "--storage", job.spec, "--work", job.work, "--output", job.out, *args, *flags("lucene"), *bad, fail=True)
        cli(exe, "plan", "--storage", job.spec, "--work", job.work, "--output", job.out, "--driver", "lucene", *flags("lucene"), fail=True)


def limits(exe, worker):
    with TemporaryDirectory() as d:
        root = Path(d)
        body = record()+gzip.compress(b"bounded", mtime=0)
        image = squashfs.make({"one":body, "two":body}, alias=False)
        source = root/"disk"
        source.write_bytes(image)
        source.chmod(0o400)
        spec = dict(members=[dict(id="data", path=str(source))], target="data")
        job = Job(exe, worker, root/"bounds", spec, ["--driver", "squashfs", "--include-live"])
        opts = flags("lucene", "gzip")
        ok = job.plan(*opts, "--max-candidates", 4)
        ordinary = job.plan("--max-candidates", 4)
        assert ordinary["id"] != ok["id"]
        # A plan without a logical check cannot grant the extra reads.
        cli(exe, "run", "--plan", job.root/(ok["id"]+".json"), "--approve", ordinary["id"], fail=True)
        job.call("run", ok)
        s = job.report(ok)
        assert s["summary"]["stream_records"] == 4 and job.files(ok, s) == [body, body]
        blocked = job.plan(*opts, "--max-candidates", 3)
        for action in ("run", "resume"):
            job.call(action, blocked, fail=True)
            r = job.report(blocked)
            assert r["summary"]["status"] == "budget_exhausted" and not r.get("receipts")
            assert not job.output(blocked).exists()
        print("VL03c grant binding and global 3/4-record budget, no early output", flush=True)


def mixed(exe):
    from mixedformats import groups
    suites = groups() + [
        ("core-l", ["lucene"], {"record": record()}),
        ("core-g", ["gzip"], {"member": gzip.compress(b"abc"*2048, mtime=0)}),
    ]
    formats = sorted({kind for _, kinds, _ in suites for kind in kinds})
    assert len(formats) == 15
    src = {(suite, key):v for suite, _, vals in suites for key, v in vals.items()}
    expected = {(suite, key):kinds[0] if len(kinds)==1 else key.split("-")[0]
                for suite, kinds, vals in suites for key in vals}
    data, at = packed(src, False)
    want = {(start, len(src[label]), expected[label]) for start, label in at.items()}
    _, raw, _ = trial(exe, data, formats)
    def signature(items):
        return [(c["driver"], c["region"], c["grade"], c["readable"], c["codec"],
                 c.get("format_header")) for c in items]
    disk = squashfs.make({"one":data}, alias=False, block=65536)
    assert data not in disk
    s, c, r = exercise(exe, disk, "squashfs", formats=formats)
    assert one(r)["sha256"] == digest(data)
    obj = one(c)
    assert any(p["state"] == "decoded" for p in obj["content"])
    results = obj["stream_check"]["records"]
    assert signature(results) == signature(raw)
    found = {(v["region"]["offset"], v["region"]["length"], v["driver"]) for v in results
             if v["grade"] in ("verified", "structured")}
    assert want <= found and len(want) == 115 and len(found - want) == 7
    assert s["delivered"] == 1 and s["written"] == len(data)
    print("VL03c", len(formats), "formats,", len(want), "originals,", len(found-want),
          "additional slices,", len(results)-len(found), "uncertain, exact grades and offsets, one delivery", len(data), flush=True)


def packed_streams(exe):
    from compressed import originals, RULES
    streams = originals()
    data, pos = packed(streams)
    # Include compressible middle sections on both sides of a block seam.
    padding = b"unrelated-content"*4000
    data = padding + data + padding
    disk = squashfs.make({"container":data}, alias=False, block=65536)
    assert data not in disk
    s, c, r = exercise(exe, disk, "squashfs", formats=RULES)
    obj = one(c)
    assert one(r)["sha256"]==digest(data) and s["written"]==len(data)
    assert any(p["state"]=="decoded" for p in obj["content"])
    records = obj["stream_check"]["records"]
    assert len(records)==len(pos)
    for rec in records:
        off = rec["region"]["offset"]
        key = pos.pop(off-len(padding))
        verified(rec,key.split("-")[0],streams[key],off)
    assert not pos
    print("FC04a",len(records),"compressed streams inside one delivered SquashFS file",len(data),flush=True)


def framed_inputs():
    import ararchives
    import cpioarchives
    import containers
    import javaclasses
    import tiffimages
    import oggpages
    import flvtags
    import binlog
    import mp3frames
    import mp4boxes
    import matroska
    import lzstreams
    import lz4frames
    import lzopframes as lzo
    import tararchives
    import zstandard
    payload=b"member bytes"*100
    lzop={str(x):lzo.header(x)+lzo.block(x,payload)+lzo.word(0) for x in (0,1,0x1100)}
    suites={"tar":tararchives.files(),"cpio":cpioarchives.originals(),"lz4":lz4frames.BASIC,
            "lzop":lzop,"zstd":zstandard.basic(),"ar":ararchives.samples()}
    suites.update(containers.samples())
    suites["class"] = javaclasses.samples()
    suites["tiff"] = tiffimages.samples()
    suites["ogg"] = oggpages.samples()
    suites["flv"] = flvtags.samples()
    suites["binlog"] = binlog.samples()
    suites["mp3"] = mp3frames.samples()
    suites["mp4"] = mp4boxes.samples()
    suites["mkv"] = matroska.samples()
    suites.update(lzstreams.samples())
    inputs={(driver,k):raw for driver,group in suites.items() for k,raw in group.items()}
    data,positions=packed(inputs,False)
    prefix=b"pre"*21844
    data=prefix+data+bytes(131072)
    want={(at+len(prefix),len(inputs[key]),key[0]) for at,key in positions.items()}
    return suites,inputs,data,want


def framed_archives(exe):
    suites,inputs,data,want=framed_inputs()
    _,raw,receipts=trial(exe,data,sorted(suites))
    expected={(x["region"]["offset"],x["region"]["length"],x["driver"],x["grade"]) for x in raw}
    assert {(o,n,d) for o,n,d,g in expected}==want and len(receipts)==len(want),(len(raw),len(receipts),len(want))
    assert all(g in ("verified","structured") for _,_,_,g in expected)
    assert sorted(r["sha256"] for r in receipts)==sorted(map(digest,inputs.values()))
    disk=squashfs.make({"group":data},alias=False,block=65536)
    assert data not in disk
    summary,candidates,receipts=exercise(exe,disk,"squashfs",formats=sorted(suites))
    assert one(receipts)["sha256"]==digest(data) and summary["written"]==len(data)
    obj=one(candidates)
    assert any(p["state"]=="decoded" for p in obj["content"])
    records=obj["stream_check"]["records"]
    found={(r["region"]["offset"],r["region"]["length"],r["driver"],r["grade"]) for r in records}
    assert found==expected and len(records)==len(found)
    print("FC04q",len(suites),"formats",len(found),"raw and logical boundaries, one SquashFS delivery",len(data),flush=True)


def kernel(exe):
    image = kernel_image("xfs-join")
    body = record()
    s, c, r = exercise(exe, image, "xfs", "--driver", "lucene", live=False)
    assert s["streams_checked"] == s["stream_records"] == s["coalesced_deliveries"] == 1
    assert len(c) == 2 and one(r)["sha256"] == digest(body)
    meta = one(v for v in c if v["driver"] == "xfs")
    verified(one(meta["stream_check"]["records"]), "lucene", body)
    assert one(v for v in c if v["driver"] == "lucene").get("stream_check") is None
    print("VL03c XFS deleted object and raw carving, one logical result and one delivery", flush=True)


if __name__ == "__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB") == "1" and os.getuid() != 0
    exe, worker = [Path(x).resolve() for x in sys.argv[1:]]
    sections(exe)
    resident(exe)
    sparse(exe)
    compressed(exe, worker)
    packed_streams(exe)
    framed_archives(exe)
    limits(exe, worker)
    if os.environ.get("DRE_MIXED") == "1":
        mixed(exe)
    if os.environ.get("DRE_PRIVATE_MOUNT") == "1":
        kernel(exe)

"""Use upstream tools as independent writer and reader on isolated files."""
import hashlib
import os
from pathlib import Path
import struct
import sys
import tempfile

from btrfsset import index
from ext4 import tool
from selectfiles import Job


def u64(data, offset):
    return struct.unpack_from("<Q", data, offset)[0]


def make(files, *opts, codec="gzip", alias=True, block=4096):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        src, image, out = root/"tree", root/"image", root/"unpacked"
        src.mkdir()
        for key, body in files.items():
            path = src/key
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(body)
        if alias:
            (src/"also").hardlink_to(src/"docs"/"body")
            (src/"ignore").symlink_to("docs/body")
            (src/"empty-dir").mkdir()
        tool("mksquashfs", src, image, "-noappend", "-comp", codec, "-processors", 2,
             "-no-progress", "-no-xattrs", "-b", block, *opts)
        tool("unsquashfs", "-processors", 2, "-no-progress", "-d", out, image)
        for key, body in files.items():
            assert (out/key).read_bytes() == body
        if alias:
            assert (out/"also").samefile(out/"docs"/"body") and (out/"ignore").is_symlink()
        return image.read_bytes()


def recover(exe, image, *opts, live=True):
    with tempfile.TemporaryDirectory() as tmp:
        job = Job(exe, Path(tmp).resolve(), "squashfs", image)
        args = ["--include-live"] if live else []
        return job.run(*args, *opts)


def verify(exe, image, files, alias=True):
    report, bodies = recover(exe, image)
    fs = report["filesystems"][0]
    assert fs["status"] == "completed", (fs, len(bodies))
    paths = index(report)
    assert set(paths) == set(files) | ({"also"} if alias else set())
    receipts = report["receipts"]
    assert len(receipts) == len(files) == len(bodies)
    by_id = {r["candidate_id"]: b for r, b in zip(receipts, bodies) if r["verified"]}
    assert len(by_id) == len(files)
    if alias:
        assert paths["also"] is paths["docs/body"]
    for key, original in files.items():
        obj = paths[key]
        assert obj["grade"] == "mapped", (key, obj["grade"])
        assert all(l["proven"] for l in obj["file"]["links"])
        assert by_id[obj["id"]] == original, key
    return paths


def tamper(data, at):
    return data[:at] + bytes([data[at] ^ 1]) + data[at+1:]


def basic(exe):
    files = {"docs/body": b"a"*4096 + hashlib.shake_256(b"entropy").digest(4096)
             + bytes(4096) + b"end!"*79, "docs/小样": b"xyz"*191,
             "other": b"newer"*56, "empty": b"", "docs/deep/end": b"a"*4096}
    first = make(files, "-always-use-fragments")
    paths = verify(exe, first, files)
    runs = paths["also"]["file"]["runs"]
    assert [r["state"] for r in runs] == ["decoded", "data", "known_zero", "decoded"]
    shared = paths["docs/小样"]["file"]["runs"][0]["unit"]["inputs"][0]
    assert shared == paths["other"]["file"]["runs"][0]["unit"]["inputs"][0]
    assert any(paths[k]["file"]["runs"][0]["unit"].get("skip", 0)
               for k in ["docs/小样", "other"])
    tail = runs[-1]["unit"]["inputs"][0]
    assert not recover(exe, first, live=False)[1]
    r, b = recover(exe, first, "--directory", "docs")
    assert sorted(b) == sorted(x for k, x in files.items() if k.startswith("docs/"))
    for options in (("-noI", "-noF", "-noD", "-no-exports"), ("-no-fragments",),
                    ("-Xcompression-level", 1)):
        verify(exe, make(files, *options), files)
    verify(exe, make(files, block=1 << 20), files)
    print("SQ01 five packings", len(files), "objects,", len(paths), "paths,",
          sum(map(len, files.values())), "bytes per image, names, aliases, sparse, stored and zlib")
    def check_parts(report, bodies, broken):
        found = index(report)
        assert set(found) == set(paths)
        receipts = report["receipts"]
        assert len(receipts) == len(bodies)
        for name, original in files.items():
            obj = found[name]
            expected = len(original)
            if name in ("docs/小样", "other") and shared["physical"] in broken:
                expected = 0
            if name == "docs/body" and tail["physical"] in broken:
                expected = 12288
            assert obj["readable"] == expected, (name, obj["readable"], expected)
            pieces = [(rec["logical"]["offset"], b) for rec, b in zip(receipts, bodies)
                      if rec["candidate_id"] == obj["id"] and rec["verified"]]
            at = 0
            for offset, b in sorted(pieces):
                assert at == offset and b == original[at:at+len(b)]
                at += len(b)
            assert at == expected
    for physical in {shared["physical"], tail["physical"]}:
        for image, gap in ((tamper(first, physical+3), []),
                           (first, ["--gap", f"{physical+1}:1"])):
            r, b = recover(exe, image, "--allow-partial", *gap)
            check_parts(r, b, {physical})
    frag_page = u64(first, u64(first, 80))
    pos = u64(first, 64) + (u64(first, 32) >> 16)
    r, b = recover(exe, first, "--gap", f"{frag_page+2}:1", "--allow-partial")
    check_parts(r, b, {shared["physical"], tail["physical"]})
    for at in [pos+2, u64(first, 72)+2, u64(first, 80), u64(first, 88)]:
        r, b = recover(exe, first, "--gap", f"{at}:1")
        assert not b and r["filesystems"][0]["status"] == "partial"
    verify(exe, make(files, codec="xz"), files)
    print("SQ01 independent fragment metadata and payload faults, incomplete indices, damaged root and XZ passed")


def lz4(exe):
    files={"docs/body": b"a"*4096+hashlib.shake_256(b"independent").digest(4096)+bytes(4096)+b"end!"*79,
           "docs/小样": b"xyz"*191, "other": b"newer"*56, "empty": b"", "docs/deep/end": b"q"*4096}
    first=make(files,"-always-use-fragments",codec="lz4")
    paths=verify(exe,first,files)
    for opts,size in [(("-Xhc",),4096),(("-noI","-noF","-noD","-no-exports"),4096),
                      (("-no-fragments",),4096),(("-Xhc",),1<<20)]:
        verify(exe,make(files,*opts,codec="lz4",block=size),files)
    runs=paths["docs/body"]["file"]["runs"]
    assert [x["state"] for x in runs]==["decoded","data","known_zero","decoded"]
    unit=runs[0]["unit"]
    where=unit["inputs"][0]["physical"]
    assert unit["codec"]=="lz4" and first[where]>>4==1
    sliced=paths["docs/小样"]["file"]["runs"][0]["unit"]
    shared=sliced["inputs"][0]["physical"]
    assert paths["other"]["file"]["runs"][0]["unit"]["inputs"][0]["physical"]==shared
    tail=runs[-1]["unit"]["inputs"][0]["physical"]
    for off in {shared,tail}:
        r,b=recover(exe,first,"--gap",f"{off+1}:1","--allow-partial")
        found=index(r)
        byid={x["id"]:x for x in r["candidates"]}
        checked={key:0 for key in files}
        for rec,x in zip(r["receipts"],b,strict=True):
            k=next(name for name in files if found[name]["id"]==rec["candidate_id"])
            start=rec["logical"]["offset"]
            assert byid[rec["candidate_id"]]["file"]["key"]==found[k]["file"]["key"]
            assert x==files[k][start:start+len(x)]
            checked[k]+=len(x)
        for k,orig in files.items():
            depends=any(y["physical"]==off for run in paths[k]["file"].get("runs") or []
                        for y in run.get("unit",{}).get("inputs",[]))
            want=len(orig)
            if depends:
                want=12288 if k=="docs/body" else 0
            assert checked[k]==want and found[k]["readable"]==want,(k,checked[k],want)
    # Invalid history distance is detected. Changing a literal can leave
    # a fully decodable block, so cryptographic identity is a separate test.
    broken=first[:where+2]+bytes(2)+first[where+4:]
    r,b=recover(exe,broken,"--allow-partial")
    assert index(r)["docs/body"]["readable"]==len(files["docs/body"])-4096
    changed=tamper(first,where+1)
    key=paths["docs/body"]["file"]["key"]["object"]
    old=hashlib.sha256(files["docs/body"]).hexdigest()
    assert recover(exe,first,"--object",key,"--match-sha256",old)[1]==[files["docs/body"]]
    r,b=recover(exe,changed,"--object",key)
    assert b==[bytes([96])*4091+files["docs/body"][4091:]] and index(r)["docs/body"]["grade"]=="mapped"
    assert not recover(exe,changed,"--object",key,"--match-sha256",old)[1]
    verify(exe,tamper(first,102),files)  # encoder preference only, valid high compression flag
    for i in [20,96,97,98,103,105]:
        r,b=recover(exe,tamper(first,i))
        assert not b,i
    for i in [96,99,105]:
        assert not recover(exe,first,"--gap",f"{i}:1")[1]
    print("SQ02 five LZ4 packings",len(files),"objects,",sum(map(len,files.values())),
          "bytes per image, shared tails, invalid offset, changed literal and 9 option faults")


def lzo(exe):
    files={"docs/body":b"a"*4096+hashlib.shake_256(b"lzo").digest(4096)+bytes(4096)+b"end!"*79,
           "docs/小样":b"xyz"*191,"other":b"newer"*56,"empty":b"","docs/deep/end":b"q"*4096}
    first=make(files,"-always-use-fragments",codec="lzo")
    paths=verify(exe,first,files)
    assert struct.unpack_from("<H",first,20)==(3,)
    assert not struct.unpack_from("<H",first,24)[0]&1024
    if before:=os.getenv("DRE_BEFORE_LZO"):
        old,b=recover(Path(before).resolve(),first)
        assert not b and old["filesystems"][0]["status"]=="unsupported"
    # Default and explicit levels. Encoders 0 through 3 omit the level.
    tests=1
    for i,name in enumerate(["lzo1x_1","lzo1x_1_11","lzo1x_1_12","lzo1x_1_15","lzo1x_999"]):
        for level in (range(1,10) if i==4 else [0]):
            opts=["-Xalgorithm",name]
            if level:
                opts.extend(["-Xcompression-level",level])
            img=make(files,*opts,codec="lzo")
            verify(exe,img,files)
            if level!=8:
                assert struct.unpack_from("<HII",img,96)==(0x8008,i,level)
            if level==9:
                high=img
            if i==1:
                fast=img
            tests+=1
    for opts,size in [(("-noI","-noF","-noD","-no-exports"),4096),
                      (("-no-fragments",),4096),((),1<<20)]:
        verify(exe,make(files,*opts,codec="lzo",block=size),files)
        tests+=1
    runs=paths["docs/body"]["file"]["runs"]
    assert [s["state"] for s in runs]==["decoded","data","known_zero","decoded"]
    unit=runs[0]["unit"]
    assert unit["codec"]=="lzo1x"
    raw,=unit["inputs"]
    pos=raw["physical"]
    end=pos+raw["length"]
    assert first[end-3:end]==bytes([17,0,0])
    # A syntactically valid literal change must fail a known digest match.
    assert first[pos+1]==97
    changed=tamper(first,pos+1)
    key=paths["docs/body"]["file"]["key"]["object"]
    digest=hashlib.sha256(files["docs/body"]).hexdigest()
    assert recover(exe,first,"--object",key,"--match-sha256",digest)[1]==[files["docs/body"]]
    r,wrong=recover(exe,changed,"--object",key)
    assert len(wrong)==1 and wrong[0]!=files["docs/body"] and index(r)["docs/body"]["grade"]=="mapped"
    assert not recover(exe,changed,"--object",key,"--match-sha256",digest)[1]
    # An illegal terminator or a hole within the stored stream removes
    # only the dependent ranges. A fragment can back several objects.
    shared=paths["docs/小样"]["file"]["runs"][0]["unit"]["inputs"][0]["physical"]
    assert paths["other"]["file"]["runs"][0]["unit"]["inputs"][0]["physical"]==shared
    for bad in {pos,shared,runs[-1]["unit"]["inputs"][0]["physical"]}:
        source=next(x for name in files for run in paths[name]["file"].get("runs") or []
                    for x in run.get("unit",{}).get("inputs",[]) if x["physical"]==bad)
        for image,args in [(first,("--gap",f"{bad+1}:1")),(tamper(first,bad+source["length"]-1),())]:
            r,b=recover(exe,image,"--allow-partial",*args)
            idx=index(r)
            assert set(idx)==set(paths)
            for name,body in files.items():
                lost=sum(run["length"] for run in paths[name]["file"].get("runs") or []
                         if any(x["physical"]==bad for x in run.get("unit",{}).get("inputs",[])))
                have=0
                for rec,piece in zip(r["receipts"],b,strict=True):
                    if rec["candidate_id"]==idx[name]["id"]:
                        start=rec["logical"]["offset"]
                        assert piece==body[start:start+len(piece)]
                        have+=len(piece)
                assert have==idx[name]["readable"]==len(body)-lost
    # Both option words are part of the matched volume identity.
    for off,n in [(98,5),(98,0xffffffff),(102,0),(102,10),(102,0xffffffff)]:
        bad=high[:off]+struct.pack("<I",n)+high[off+4:]
        r,b=recover(exe,bad)
        assert not b and r["filesystems"][0]["status"]=="unsupported"
    for image in (tamper(fast,102),tamper(fast,96),tamper(fast,97),tamper(fast,105)):
        assert not recover(exe,image)[1]
    for off in range(96,106):
        assert not recover(exe,fast,"--gap",f"{off}:1")[1]
    for at in [u64(first,64)+(u64(first,32)>>16)+2,u64(first,72)+2,u64(first,80),u64(first,88)]:
        r,b=recover(exe,first,"--gap",f"{at}:1")
        assert not b and r["filesystems"][0]["status"]=="partial"
    if os.getenv("DRE_RESTART_TEST"):
        from restart import verify_indexed_files
        with tempfile.TemporaryDirectory() as tmp:
            path=Path(tmp)/"volume.img"
            path.write_bytes(first)
            path.chmod(0o400)
            verify_indexed_files(exe,path,"squashfs",files,"docs/小样")
            assert path.read_bytes()==first
    print("SQ03",tests,"LZO images",len(files),"objects",sum(map(len,files.values())),
          "bytes each, 19 option faults, 4 metadata gaps, shared stream loss and independent digest",flush=True)


def shared_units(exe,first,files,paths,kind,decode):
    streams={}
    lengths={}
    for name,body in files.items():
        for p in paths[name]["file"].get("runs") or []:
            if not (unit:=p.get("unit")):
                continue
            assert unit["codec"]==kind and unit["max_window"]==8192
            segment,=unit["inputs"]
            pos=segment["physical"]
            lengths[pos]=segment["length"]
            frame=first[pos:pos+segment["length"]]
            plain=decode(frame,unit["decoded_size"])
            assert plain is not None
            start,skip,length=p["offset"],unit.get("skip",0),p["length"]
            assert plain[skip:skip+length]==body[start:start+length]
            streams.setdefault(pos,[]).append((name,start,length))
    assert any(len(parts)>1 for parts in streams.values())
    print(kind,"shared dependencies",list(streams.values()),flush=True)
    for pos,parts in streams.items():
        errors=[(first,("--gap",f"{pos+2}:1")),(tamper(first,pos),())]
        if kind=="xz":
            end=pos+lengths[pos]
            errors += [(tamper(first,end-1),()), (tamper(first,pos+lengths[pos]//2),())]
        for image,args in errors:
            r,b=recover(exe,image,"--allow-partial",*args)
            idx=index(r)
            for name,body in files.items():
                lost=[(a,n) for k,a,n in parts if k==name]
                wanted=[(p["offset"],p["length"]) for p in idx[name].get("content") or []
                        if p["state"]=="missing"]
                assert wanted==lost,(wanted,lost,name)
                have=0
                for rec,piece in zip(r["receipts"],b,strict=True):
                    if rec["candidate_id"]==idx[name]["id"]:
                        start=rec["logical"]["offset"]
                        assert piece==body[start:start+len(piece)]
                        have+=len(piece)
                assert have==idx[name]["readable"]==len(body)-sum(n for _,n in lost)


def zstandard(exe):
    from zstd import Reference
    lib=Reference()
    files={"docs/body":b"a"*4096+hashlib.shake_256(b"zstd").digest(4096)+bytes(4096)+b"end!"*79,
           "docs/小样":b"xyz"*191,"other":b"newer"*56,"empty":b"","docs/deep/end":b"q"*4096}
    first=make(files,"-always-use-fragments",codec="zstd")
    paths=verify(exe,first,files)
    assert struct.unpack_from("<H",first,20)==(6,)
    assert not struct.unpack_from("<H",first,24)[0]&1024
    if before:=os.getenv("DRE_BEFORE_ZSTD"):
        old,b=recover(Path(before).resolve(),first)
        assert not b and old["filesystems"][0]["status"]=="unsupported"
        print("SQ04 baseline unsupported, now",len(files),"files",flush=True)
    count=1
    for level in [-131072,-16,-1,*range(1,23)]:
        img=make(files,"-Xcompression-level",level,codec="zstd")
        verify(exe,img,files)
        if level==15:
            assert not struct.unpack_from("<H",img,24)[0]&1024
        else:
            assert struct.unpack_from("<Hi",img,96)==(0x8004,level)
        if level==9:
            with_options=img
        count+=1
    for opts,size in [(("-noI","-noF","-noD","-no-exports"),4096),
                      (("-no-fragments",),4096),((),8192),((),131072),((),1<<20)]:
        verify(exe,make(files,*opts,codec="zstd",block=size),files)
        count+=1
    runs=paths["docs/body"]["file"]["runs"]
    assert [s["state"] for s in runs]==["decoded","data","known_zero","decoded"]
    # Maximal block, multi-block frame, independent tail and a single
    # bad byte which may never borrow the next frame's output.
    limit=1<<20
    wide_body=hashlib.shake_256(b"wide-unit").digest(65536)*16+b"last"*521
    wide={"docs/body":wide_body}
    img=make(wide,"-no-fragments",codec="zstd",block=limit)
    blocks=verify(exe,img,wide)["docs/body"]["file"]["runs"]
    assert [p["length"] for p in blocks]==[limit,2084]
    page=blocks[0]["unit"]
    assert page["max_window"]==page["decoded_size"]==limit
    encoded,=page["inputs"]
    addr=encoded["physical"]
    assert lib.decode(img[addr:addr+encoded["length"]],limit)==wide_body[:limit]
    r,b=recover(exe,img,"--allow-partial","--gap",f"{addr+encoded['length']-1}:1")
    assert b==[wide_body[limit:]] and r["receipts"][0]["logical"]["offset"]==limit
    assert not recover(exe,img,"--max-expanded",str(limit-1))[1]
    shared_units(exe,first,files,paths,"zstd",lib.decode)
    # A valid-looking compressed stream with a changed literal can still
    # decode. Refuse delivery when an independently known digest differs.
    seg=runs[0]["unit"]["inputs"][0]
    block=first[seg["physical"]:seg["physical"]+seg["length"]]
    assert not block[4]&4
    for at in range(6,len(block)):
        if block[at]==97 and lib.decode(tamper(block,at),4096) not in (None,b"a"*4096):
            changed=tamper(first,seg["physical"]+at)
            break
    else:
        raise AssertionError("no independently confirmed literal change")
    key=paths["docs/body"]["file"]["key"]["object"]
    digest=hashlib.sha256(files["docs/body"]).hexdigest()
    assert recover(exe,first,"--object",key,"--match-sha256",digest)[1]==[files["docs/body"]]
    r,wrong=recover(exe,changed,"--object",key)
    assert len(wrong)==1 and wrong[0]!=files["docs/body"] and index(r)["docs/body"]["grade"]=="mapped"
    assert not recover(exe,changed,"--object",key,"--match-sha256",digest)[1]
    for val in (-131073,0,23):
        image=with_options[:98]+struct.pack("<i",val)+with_options[102:]
        r,b=recover(exe,image)
        assert not b and r["filesystems"][0]["status"]=="unsupported"
    for off in (96,97):
        assert not recover(exe,tamper(with_options,off))[1]
    for off in range(96,102):
        assert not recover(exe,with_options,"--gap",f"{off}:1")[1]
    for at in [u64(first,64)+(u64(first,32)>>16)+2,u64(first,72)+2,u64(first,80),u64(first,88)]:
        r,b=recover(exe,first,"--gap",f"{at}:1")
        assert not b and r["filesystems"][0]["status"]=="partial"
    if os.getenv("DRE_RESTART_TEST"):
        from restart import verify_indexed_files
        with tempfile.TemporaryDirectory() as tmp:
            path=Path(tmp)/"volume.img"
            path.write_bytes(first)
            path.chmod(0o400)
            verify_indexed_files(exe,path,"squashfs",files,"docs/小样")
            assert path.read_bytes()==first
    print("SQ04",count,"Zstandard images",len(files),"objects",sum(map(len,files.values())),
          "bytes each, 11 option faults, 4 metadata gaps, shared stream loss and independent digest",flush=True)


def xz_check(exe):
    import lzma

    def decode(frame, limit):
        stream = lzma.LZMADecompressor(format=lzma.FORMAT_XZ)
        body = stream.decompress(frame, max_length=limit+1)
        assert len(body)<=limit and stream.eof and not stream.unused_data
        return body

    files={"docs/body":b"a"*4096+hashlib.shake_256(b"sq-xz").digest(4096)+bytes(4096)+b"end!"*79,
           "docs/小样":b"xyz"*191,"other":b"newer"*56,"empty":b"","docs/deep/end":b"q"*4096}
    first=make(files,"-always-use-fragments",codec="xz")
    paths=verify(exe,first,files)
    assert struct.unpack_from("<H",first,20)==(4,)
    assert not struct.unpack_from("<H",first,24)[0]&1024
    if old:=os.getenv("DRE_BEFORE_SQ_XZ"):
        prior, b=recover(Path(old).resolve(),first)
        assert not b and prior["filesystems"][0]["status"]=="unsupported"
        print("SQ05 prior unsupported, now",len(files),"files",flush=True)
    count=1
    for opts,size in [(("-noI","-noF","-noD","-no-exports"),4096),
                      (("-no-fragments",),4096),((),8192),((),131072),((),1<<20)]:
        verify(exe,make(files,*opts,codec="xz",block=size),files)
        count+=1
    for power in range(13,20):
        for amount in (1<<power,3<<(power-1)):
            img=make(files,"-Xdict-size",amount,codec="xz",block=1<<(power+1))
            assert struct.unpack_from("<HII",img,96)==(0x8008,amount,0)
            observed=verify(exe,img,files)
            assert observed["docs/body"]["file"]["runs"][0]["unit"]["max_window"]==amount
            count+=1
            if power==16 and amount==65536:
                options=img
    runs=paths["docs/body"]["file"]["runs"]
    assert [s["state"] for s in runs]==["decoded","data","known_zero","decoded"]
    shared_units(exe,first,files,paths,"xz",decode)
    size=1<<20
    long=hashlib.shake_256(b"sq-wide").digest(65536)*16+b"last"*521
    wide={"docs/body":long}
    img=make(wide,"-no-fragments",codec="xz",block=size)
    blocks=verify(exe,img,wide)["docs/body"]["file"]["runs"]
    assert [p["length"] for p in blocks]==[size,2084]
    page=blocks[0]["unit"]
    assert page["max_window"]==page["decoded_size"]==size
    encoded,=page["inputs"]
    at=encoded["physical"]
    assert decode(img[at:at+encoded["length"]],size)==long[:size]
    r,b=recover(exe,img,"--allow-partial","--gap",f"{at+encoded['length']-1}:1")
    assert b==[long[size:]] and r["receipts"][0]["logical"]["offset"]==size
    assert not recover(exe,img,"--max-expanded",str(size-1))[1]
    for value in (0,4096,8191,8193,20480,131073,262144,0xffffffff):
        altered=options[:98]+struct.pack("<I",value)+options[102:]
        r,b=recover(exe,altered)
        assert not b and r["filesystems"][0]["status"]=="unsupported",value
    for at in (96,97,103,104,105):
        assert not recover(exe,tamper(options,at))[1]
    for pos in range(96,106):
        assert not recover(exe,options,"--gap",f"{pos}:1")[1]
    # Valid dictionary encoding but smaller than the block's declaration.
    lower=options[:98]+struct.pack("<I",8192)+options[102:]
    r,b=recover(exe,lower)
    assert files["docs/body"] not in b and r["summary"]["status"]=="partial"
    # The directory table happens to fit as a stored page on this image.
    # Its first directory contains only "end". Locate the root independently.
    ref = u64(first,32)
    page = u64(first,64)+(ref>>16)
    end = page+2+(struct.unpack_from("<H",first,page)[0]&0x7fff)
    record = decode(first[page+2:end],8192)[ref&65535:]
    assert struct.unpack_from("<H",record)[0]==1 and struct.unpack_from("<I",record,16)[0]==0
    table = u64(first,72)
    assert struct.unpack_from("<H",first,table)[0]&0x8000
    root_dir = table+2+struct.unpack_from("<H",record,26)[0]
    assert first[table+22:table+25]==b"end" and root_dir>table+25
    r,b=recover(exe,first,"--gap",f"{table+2}:1")
    assert r["filesystems"][0]["status"]=="partial"
    assert sorted(b)==sorted(v for k,v in files.items() if k!="docs/deep/end")
    assert set(index(r))==set(paths)-{"docs/deep/end"}
    for at in [page+2,root_dir,u64(first,80),u64(first,88)]:
        r,b=recover(exe,first,"--gap",f"{at}:1")
        assert not b and r["filesystems"][0]["status"]=="partial"
    if os.getenv("DRE_RESTART_TEST"):
        from restart import verify_indexed_files
        with tempfile.TemporaryDirectory() as tmp:
            path=Path(tmp)/"volume.img"
            path.write_bytes(first)
            path.chmod(0o400)
            verify_indexed_files(exe,path,"squashfs",files,"docs/小样")
            assert path.read_bytes()==first
    print("SQ05",count,"XZ images",len(files),"objects",sum(map(len,files.values())),
          "bytes each, 24 option faults, 5 metadata gaps, shared stream loss and independent decode",flush=True)


def large(exe,codec="gzip"):
    # More than 512 separate fragment blocks and more than 2048 block
    # lengths in one inode require crossing page boundaries in three tables.
    files = {f"nested/name-{n:04d}-abcdefghijklmnopqrstuvwxyz":
             n.to_bytes(4, "big") + bytes([1+n % 239])*2500 for n in range(521)}
    files["large"] = b"S" + bytes(2061*4096-1) + b"last"
    data = make(files, "-always-use-fragments", alias=False,codec=codec)
    fragments = struct.unpack_from("<I", data, 16)[0]
    assert fragments > 512
    r, _ = recover(exe, data, "--list-only")
    fs = r["filesystems"][0]
    found = index(r)
    assert len(found) == len(files) and fs["status"] == "completed", (len(found), fs)
    assert all(found[k]["file"]["size"] == len(b) for k, b in files.items())
    assert len(found["large"]["file"]["runs"]) == 2062
    selected = ["large", min(files.keys()-{"large"}), max(files)]
    args = sum((["--object", found[k]["file"]["key"]["object"]] for k in selected), [])
    r, bodies = recover(exe, data, *args)
    assert sorted(bodies) == sorted(files[k] for k in selected)
    assert r["summary"]["written"] == sum(len(files[k]) for k in selected)
    print({"gzip":"SQ01","lz4":"SQ02","lzo":"SQ03","zstd":"SQ04","xz":"SQ05"}[codec],codec,"multi-page listing", len(files), "objects,", fragments,
          "fragment blocks, 2062 runs and selected", r["summary"]["written"], "bytes verified")


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1" or os.geteuid() == 0:
        raise SystemExit("Run unprivileged on the designated lab with assertions enabled")
    binary = Path(sys.argv[1]).resolve()
    basic(binary)
    large(binary)
    lz4(binary)
    large(binary,"lz4")
    lzo(binary)
    large(binary,"lzo")
    zstandard(binary)
    large(binary,"zstd")
    xz_check(binary)
    large(binary,"xz")

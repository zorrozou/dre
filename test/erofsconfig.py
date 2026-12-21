"""Full and compact EROFS cluster indexes with an explicit configuration."""
import ctypes as ct
import os
from pathlib import Path
from random import Random
import struct
import sys
import zlib
from tempfile import TemporaryDirectory

from acceptance import digest
from btrfsset import index
from erofs import ARGS, B, make, trial, verify, checksum, u16, u32
from erofscompressed import inputs, parts
from restart import verify_indexed_files
from storage import storage_job, striped
from zstd import Reference


def corpus():
    files=inputs()
    files["mixed"]=b"".join(Random(i).randbytes((i%6+1)*7129)+bytes([i])*((i%3+2)*19071)
                            for i in range(19))
    return files


def damage(exe,raw,files,paths,codec,legacy):
    rows=paths["mixed"]["file"]["runs"]
    lost=next(x for x in rows[1:-1] if x["state"]=="decoded" and
              x["unit"]["inputs"][0]["length"]>=3*B)
    source,=lost["unit"]["inputs"]
    start=source["physical"]
    for offset in (start,start+B+15,start+source["length"]-1):
        parts(exe,raw,files,"mixed",lost,offset)
    # The start cannot be shifted forward by more than a single block.
    bad=bytearray(raw)
    bad[start:start+B]=bytes(B)
    parts(exe,bytes(bad),files,"mixed",lost)
    # The complete 12 KiB cluster is split across two logical members.
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        r,b=storage_job(exe,root,striped(root,raw,512,2),ARGS)
        item=verify(r,b,files)["file"]
        info=item["content"][0]["decoding"]
        assert info["codec"]==codec and len(info["inputs"])==24
        assert info["encoded_size"]==12288 and info["actual_size"]==41288
        assert info["output_sha256"]==digest(files["file"])
    inode=u32(raw,1064)*B+int(paths["file"]["file"]["key"]["object"])*32
    head=inode+(64 if u16(raw,inode)&1 else 32)
    assert u16(raw,inode+2)==0 and u32(raw,inode+16)==3
    assert u16(raw,head+6)=={"zstd":3,"lz4":0,"deflate":2}[codec]
    marker=head+(28 if legacy else 10)
    assert u16(raw,marker)==(0x803 if legacy else 0x2803)
    for off,value,width in [(head+4,4,2),(head+6,1 if codec=="deflate" else 2,2),(head+6,0x30,2),
                             (marker,0,2),(marker,0x800 if legacy else 0x2800,2),
                             (marker,u16(raw,marker)+1,2),(inode+16,4,4)]:
        bad=bytearray(raw)
        bad[off:off+width]=value.to_bytes(width,"little")
        assert bad!=raw
        r,b=trial(exe,checksum(bad))
        assert files["file"] not in b and files["plain"] in b,(codec,legacy,off)
        assert not ({"alias","file"}&index(r).keys())
    return lost["length"]


def zstd_config(exe,raw,files):
    assert u16(raw,1108)==8 and u16(raw,1152)==6
    for off,word,fmt in ((1108,0,"H"),(1108,16,"H"),(1152,5,"H"),(1154,1,"B"),
                         (1155,11,"B"),(1156,1,"I")):
        data=bytearray(raw)
        struct.pack_into("<"+fmt,data,off,word)
        r,b=trial(exe,checksum(data))
        assert not b and r["filesystems"][0]["status"]=="unsupported"
    for at in range(1152,1160):
        assert not trial(exe,raw,"--gap",f"{at}:1")[1]
    bad=bytearray(raw)
    bad[1155]=0
    r,b=trial(exe,checksum(bad))
    assert files["plain"] in b and files["full"] not in b
    assert index(r)["full"]["readable"]==0
    print("ER03 six rejected configurations, eight gaps and a small window",flush=True)


def mixed_algorithms(exe,files):
    # Compose a controlled mixed image using two independent producers.
    # A file and its hardlink have the same three-block allocation in
    # both images. Keep offsets in the first image and substitute only
    # that frame and the declared codec. Require fsck to agree.
    volumes=[]
    for method,codec in [("-zlz4:zstd","lz4"),("-zzstd:lz4","zstd")]:
        raw,_=make(files,method,"-C16384","--max-extent-bytes=131072")
        assert u16(raw,1108)==9
        r,b=trial(exe,raw)
        paths=verify(r,b,files)
        row=paths["file"]
        head=u32(raw,1064)*B+int(row["file"]["key"]["object"])*32
        assert u16(raw,head+2)==0
        meta=head+(64 if u16(raw,head)&1 else 32)
        info=row["content"][0]["decoding"]
        assert info["codec"]==codec and info["encoded_size"]==3*B
        start=info["inputs"][0]["physical"]
        volumes.append((raw,meta,start))
    base,meta,a=volumes[0]
    donor,other,b=volumes[1]
    assert base[1152:1176]==donor[1152:1176]
    assert base[meta+6]==0 and donor[other+6]==3
    image=bytearray(base)
    image[meta+6]=3
    image[a:a+3*B]=donor[b:b+3*B]
    raw=checksum(image)
    with TemporaryDirectory() as tmp:
        from ext4 import tool
        disk=Path(tmp)/"volume"
        disk.write_bytes(raw)
        disk.chmod(0o400)
        out=Path(tmp)/"files"
        tool("fsck.erofs",f"--extract={out}",disk)
        for name,want in files.items():
            assert (out/name).read_bytes()==want
        assert disk.read_bytes()==raw
    paths=verify(*trial(exe,raw),files)
    assert paths["file"]["content"][0]["decoding"]["codec"]=="zstd"
    assert paths["full"]["content"][0]["decoding"]["codec"]=="lz4"
    print("ER03 independent mixed LZ4 and Zstandard, 20 objects, 21 paths",flush=True)


def check_deflate(exe,files):
    count=checked=total=0
    for algorithm,bits in [("deflate",15),("libdeflate",0),("deflate,dictsize=16384",14)]:
        for size in (4096,8192,16384,32768,65536,131072):
            for legacy in (False,True):
                opts=[f"-z{algorithm}",f"-C{size}","--max-extent-bytes=131072"]
                if legacy:
                    opts.append("-Elegacy-compress")
                raw,_=make(files,*opts)
                assert u16(raw,1108)==4 and u16(raw,1152)==6 and raw[1154]==bits
                r,b=trial(exe,raw)
                paths=verify(r,b,files)
                assert len(b)==20
                count+=1
                total+=sum(map(len,b))
                for key,obj in paths.items():
                    if key=="alias":
                        continue
                    codecs=False
                    for p in obj.get("content") or []:
                        if p["state"]!="decoded":
                            continue
                        codecs=True
                        d=p["decoding"]
                        assert d["codec"]=="deflate" and d["actual_size"]==p["length"]
                        part,=d["inputs"]
                        at,n=part["physical"],part["length"]
                        assert 0<n<=size and n%B==0
                        packed=raw[at:at+n]
                        shift=d.get("prefix_padding",0)
                        assert 0<=shift<B and not any(packed[:shift])
                        assert d["input_sha256"]==digest(packed)
                        want=files[key][p["offset"]:p["offset"]+p["length"]]
                        decoder=zlib.decompressobj(-15)
                        assert decoder.decompress(packed[shift:],len(want)+1)==want
                        assert decoder.eof and not decoder.unused_data and not decoder.unconsumed_tail
                        assert digest(want)==d["output_sha256"]
                        checked+=1
                    flags=[x for x in obj["evidence"] if x["check"]=="EROFS DEFLATE window"]
                    assert len(flags)==int(codecs)
                    if flags:
                        assert f"field {bits}," in flags[0]["reason"]
                if size==16384:
                    lost=damage(exe,raw,files,paths,"deflate",legacy)
                    print("ER04",algorithm,"legacy",legacy,"lost one unit",lost,flush=True)
                    if before:=os.getenv("DRE_BEFORE_DEFLATE"):
                        old,prior=trial(Path(before).resolve(),raw)
                        assert not prior and old["filesystems"][0]["status"]=="unsupported"
                    for offset,value in [(1152,8),(1154,1),(1154,7),(1154,16),(1155,1),(1159,1)]:
                        bad=bytearray(raw)
                        bad[offset]=value
                        damaged,out=trial(exe,checksum(bad))
                        assert not out and damaged["filesystems"][0]["status"]=="unsupported"
                    if bits==0 and legacy and os.getenv("DRE_RESTART_TEST"):
                        with TemporaryDirectory() as tmp:
                            path=Path(tmp)/"image"
                            path.write_bytes(raw)
                            path.chmod(0o400)
                            expect={k:v for k,v in files.items() if k!="alias"}
                            verify_indexed_files(exe,path,"erofs",expect,"mixed")
    print("ER04",count,"images",total,"bytes",checked,"raw streams verified",flush=True)


def main(exe):
    lib=Reference()
    files=corpus()
    lz4=ct.CDLL("liblz4.so.1").LZ4_decompress_safe
    lz4.argtypes=[ct.c_void_p,ct.c_void_p,ct.c_int,ct.c_int]
    lz4.restype=ct.c_int
    mixed_algorithms(exe,files)
    check_deflate(exe,files)
    count=checked=total=lz4_checked=0
    for algorithm in ("zstd","lz4","lz4hc"):
        codec="zstd" if algorithm=="zstd" else "lz4"
        for size in (4096,8192,16384,32768,65536,131072):
            for legacy in (False,True):
                options=[f"-z{algorithm}",f"-C{size}","--max-extent-bytes=131072"]
                if legacy:
                    options.append("-Elegacy-compress")
                raw,_=make(files,*options)
                r,b=trial(exe,raw)
                paths=verify(r,b,files)
                assert paths["alias"] is paths["file"] and len(b)==20
                count+=1
                total+=sum(map(len,b))
                seen=set()
                for key,record in paths.items():
                    if record["id"] in seen:
                        continue
                    seen.add(record["id"])
                    for p in record.get("content") or []:
                        if p["state"]!="decoded":
                            continue
                        d=p["decoding"]
                        assert d["codec"]==codec and d["actual_size"]==p["length"]
                        segment,=d["inputs"]
                        at,n=segment["physical"],segment["length"]
                        assert 0<n<=size and n%B==0
                        packed=raw[at:at+n]
                        shift=d.get("prefix_padding",0)
                        assert 0<=shift<B and not any(packed[:shift])
                        assert digest(packed)==d["input_sha256"]
                        expected=files[key][p["offset"]:p["offset"]+p["length"]]
                        assert digest(expected)==d["output_sha256"]
                        if codec=="zstd":
                            assert lib.decode(packed[shift:],len(expected))==expected
                            checked+=1
                        else:
                            output=ct.create_string_buffer(len(expected))
                            assert lz4(packed[shift:],output,n-shift,len(expected))==len(expected)
                            assert output.raw==expected
                            lz4_checked+=1
                if size==16384 and algorithm in ("zstd","lz4"):
                    lost=damage(exe,raw,files,paths,codec,legacy)
                    print("ER03",codec,"legacy",legacy,"lost one unit",lost,"bytes",flush=True)
                    if before:=os.getenv("DRE_BEFORE_EROFS_CFG"):
                        old,out=trial(Path(before).resolve(),raw)
                        assert not out and old["filesystems"][0]["status"]=="unsupported"
                    if codec=="zstd" and not legacy:
                        zstd_config(exe,raw,files)
                        if os.getenv("DRE_RESTART_TEST"):
                            with TemporaryDirectory() as tmp:
                                image=Path(tmp)/"source"
                                image.write_bytes(raw)
                                image.chmod(0o400)
                                expected={k:v for k,v in files.items() if k!="alias"}
                                verify_indexed_files(exe,image,"erofs",expected,"mixed")
    print("ER03",count,"images",total,"bytes",checked,"independent Zstandard frames",lz4_checked,"LZ4 blocks",flush=True)


if __name__=="__main__":
    if os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or not __debug__:
        raise RuntimeError("use designated remote lab")
    main(Path(sys.argv[1]).resolve())

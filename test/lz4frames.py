"""Independent LZ4 Frame producer and conformance/ordering checks."""
import ctypes as c
import os
from pathlib import Path
from random import Random
import struct
import sys

from acceptance import digest
from binary import trial
from formatcases import no_export, score, seam

P, S, U, I = c.c_void_p, c.c_size_t, c.c_uint, c.c_int


class Info(c.Structure):
    _fields_=[("maxblock",I), ("independent",I), ("check",I), ("frame",I),
              ("content_size",c.c_uint64), ("dictionary",U), ("blocks",I)]


class Prefs(c.Structure):
    _fields_=[("info",Info), ("level",I), ("flush",U), ("speed",U), ("reserved",U*3)]


class Reference:
    def __init__(self):
        lib = c.CDLL("liblz4.so.1")
        assert c.sizeof(Info)==32 and c.sizeof(Prefs)==56
        def fn(name, result, *args):
            f=getattr(lib,"LZ4F_"+name)
            f.restype=result
            f.argtypes=args
            return f
        self.version=fn("getVersion",U)()
        self.iserr=fn("isError",U,S)
        self.bound=fn("compressFrameBound",S,S,c.POINTER(Prefs))
        self.compress=fn("compressFrame",S,P,S,P,S,c.POINTER(Prefs))
        self.create=fn("createDecompressionContext",S,c.POINTER(P),U)
        self.free=fn("freeDecompressionContext",S,P)
        self.decode=fn("decompress",S,P,P,c.POINTER(S),P,c.POINTER(S),P)
        self.sum=c.CDLL("libxxhash.so.0").XXH32
        self.sum.argtypes=[P,S,U]
        self.sum.restype=U

    def frame(self, data, width=4, independent=0, blocks=1, check=1, known=1):
        pref=Prefs()
        pref.info=Info(width,independent,check,0,len(data) if known else 0,0,blocks)
        limit=self.bound(len(data),c.byref(pref))
        assert not self.iserr(limit)
        buf=c.create_string_buffer(limit)
        used=self.compress(buf,limit,data,len(data),c.byref(pref))
        assert not self.iserr(used)
        return buf.raw[:used]

    def check(self, raw, expected):
        ctx=P()
        assert not self.iserr(self.create(c.byref(ctx),self.version))
        try:
            read,write=S(len(raw)),S(len(expected)+1)
            dest=c.create_string_buffer(write.value)
            code=self.decode(ctx,dest,c.byref(write),raw,c.byref(read),None)
            assert code==0 and read.value==len(raw) and dest.raw[:write.value]==expected
        finally:
            self.free(ctx)

    def pack(self, fields, chunks, actual):
        head=b"\x04\x22\x4d\x18"+fields+bytes([(self.sum(fields,len(fields),0)>>8)&255])
        buf=bytearray(head)
        for data,stored in chunks:
            buf+=struct.pack("<I",len(data)|(0x80000000 if stored else 0))+data
            if fields[0]&16:
                buf+=struct.pack("<I",self.sum(data,len(data),0))
        buf+=bytes(4)
        if fields[0]&4:
            buf+=struct.pack("<I",self.sum(actual,len(actual),0))
        return bytes(buf)


def small(lib):
    a,b,c=b"left",b"right",b"terminal"
    dep=b"\x05\x09\x00\x50abcde"
    cases={}
    def put(name,desc,chunks,real):
        item=lib.pack(desc,chunks,real)
        lib.check(item,real)
        cases[name]=item
    put("empty",b"\x60\x40",[],b"")
    put("empty-block",b"\x74\x40",[(b"",True),(b"\0",False)],b"")
    put("dependent",b"\x54\x40",[(a,True),(b,True),(dep,False)],(a+b)*2+b"abcde")
    for flag in (0x70,0x74):
        put("ordered-"+str(flag),bytes([flag,64]),[(a,True),(b,True),(c,True)],a+b+c)
    return cases

BASIC = {
    "empty":bytes.fromhex("04224d1860408200000000"),
    "empty-block":bytes.fromhex("04224d187440bd00000080055dcc0201000000003eb065cf00000000055dcc02"),
    "dependent":bytes.fromhex("04224d185440ae040000806c656674c3e1b40b05000080726967687416d1e8c209000000050900506162636465e5a57422000000002509fcf9"),
    "ordered-112":bytes.fromhex("04224d187040ad040000806c656674c3e1b40b05000080726967687416d1e8c2080000807465726d696e616c1059ac2c00000000"),
    "ordered-116":bytes.fromhex("04224d187440bd040000806c656674c3e1b40b05000080726967687416d1e8c2080000807465726d696e616c1059ac2c00000000432b1147"),
}


def tests(lib,exe):
    assert small(lib)==BASIC
    streams={}
    for code in range(4,8):
        width=1<<(16+2*(code-4))
        for mask in range(8):
            linked=not mask&1
            checksum=bool(mask&4)
            block_checks=bool(mask&2)
            rng=Random(1000*code+mask)
            pattern=rng.randbytes(19997)
            length=width+34567
            data=(pattern*(1+length//len(pattern)))[:length]
            raw=lib.frame(data,code,not linked,block_checks,checksum,bool((mask+code)&1))
            assert bool(raw[4]&4)==checksum and bool(raw[4]&16)==block_checks
            assert bool(raw[4]&32)!=linked and raw[5]>>4==code
            lib.check(raw,data)
            streams[f"frame-{code}-{mask}"]=raw
            if code==4 and mask in (0,7):
                seam(exe,"lz4",raw,4,length)
    # Random first block is stored uncompressed. Later matches can still
    # refer to its bytes across the 64 KiB boundary.
    base=Random(273).randbytes(65533)
    source=base*6
    frame=lib.frame(source)
    assert frame[4]&32==0 and frame[18]&0x80
    lib.check(frame,source)
    streams["mixed"]=frame
    # Keep references valid while repeatedly compacting prior short blocks.
    prefix=[(bytes([i%249])*873,True) for i in range(200)]
    back=bytes.fromhex("05ffff50")+b"abcde"
    prior=b"".join(p[0] for p in prefix)
    plain=prior+prior[-65535:-65526]+b"abcde"
    linked=lib.pack(bytes([0x54,0x40]),prefix+[(back,False)],plain)
    lib.check(linked,plain)
    streams["long-back"]=linked
    # A reference crossing a block boundary may never be accepted in
    # independent mode, even if all stored-block checksums still match.
    wrong=lib.pack(bytes([0x74,0x40]),prefix+[(back,False)],plain)
    no_export(exe,"lz4",wrong,grade="invalid")
    dictionary=lib.pack(bytes([0x61,0x40])+struct.pack("<I",123),[],b"")
    no_export(exe,"lz4",dictionary,grade="unverified")
    for size in (2,4,100):
        wrong=lib.pack(bytes([0x68,0x40])+struct.pack("<Q",size),[(b"abc",True)],b"abc")
        no_export(exe,"lz4",wrong,grade="invalid")
    print("FC04c liblz4 32 combinations, stored history, 65535-byte distance, bad lengths and dictionary",flush=True)
    return streams


def run(exe,legacy):
    frames=BASIC.copy()
    if os.getenv("DRE_FRAME_LIBS")=="1":
        frames.update(tests(Reference(),exe))
    grades={key:"verified" if raw[4]&4 else "structured" for key,raw in frames.items()}
    score(exe,"lz4",frames,grades,legacy)
    # Reorder whole stored blocks, keeping their original checksums.
    for mask in (112,116):
        item=frames["ordered-"+str(mask)]
        altered=item[:7]+item[19:32]+item[7:19]+item[32:]
        if mask==116:
            no_export(exe,"lz4",altered,grade="invalid")
        else:
            _,c,r=trial(exe,altered,["lz4"])
            assert len(r)==1 and c[0]["grade"]=="structured"
            assert digest(altered)==r[0]["sha256"]
            assert not trial(exe,altered,["lz4"],"--match-sha256",digest(item))[2]
    item=frames["dependent"]
    for at in (4,5,6,7,11,16,-1):
        changed=bytearray(item)
        changed[at] ^= 1
        no_export(exe,"lz4",changed)
    seam(exe,"lz4",item,4,23)
    print("FC04c reordering, block and content checksums, layered dependency passed",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Use the designated lab")
    run(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)

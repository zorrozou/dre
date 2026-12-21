"""Cross-check raw streams with the lab's liblzo2. No C bindings in DRE."""
import ctypes as c
import os
from pathlib import Path
from random import Random
import struct
import subprocess
from tempfile import TemporaryDirectory


def cases():
    lib=c.CDLL("liblzo2.so.2")
    work=c.create_string_buffer(1<<20)
    functions=[lib.lzo1x_1_compress,lib.lzo1x_999_compress]
    check=lib.lzo1x_decompress_safe
    for fn in [*functions,check]:
        fn.argtypes=[c.c_void_p,c.c_size_t,c.c_void_p,c.POINTER(c.c_size_t),c.c_void_p]
        fn.restype=c.c_int

    def reference(encoded,original):
        n=c.c_size_t(len(original))
        out=c.create_string_buffer(n.value)
        rc=check(encoded,len(encoded),out,c.byref(n),None)
        assert rc==0 and n.value==len(original) and out.raw==original
        return struct.pack(">II",len(encoded),n.value)+encoded+original

    rng=Random(202612)
    sizes=[1,2,3,4,5,15,16,17,18,19,20,21,22,237,238,239,240,255,256,273,274,
           1023,1024,1025,2047,2048,2049,3072,4096,8192,16383,16384,16385,
           32767,32768,32769,49150,49151,49152,65535,65536,65537,131072,1048576]
    sizes.extend(rng.randrange(1,32768) for _ in range(1024))
    for i,n in enumerate(sizes):
        period=min(n,[1,2,8,32,511,1024,2049,16385,49151,n][i%10])
        seed=rng.randbytes(period)
        plain=(seed*((n+period-1)//period))[:n]
        if i%8==5:
            plain=bytes(x%5 for x in plain)
        if n==1048576:
            plain=(rng.randbytes(4100)+bytes(12284))*64
        for compress in functions:
            dest=c.create_string_buffer(n+n//16+128)
            z=c.c_size_t(len(dest))
            rc=compress(plain,n,dest,c.byref(z),work)
            assert rc==0 and 0<z.value<=min(len(dest),1<<20)
            yield reference(dest.raw[:z.value],plain)
    # Deliberately cover the four possible immediate literal counts and
    # both short-match states. Several encoders seldom choose these.
    for tail in range(4):
        for distance in [1,1024,2048,2049,3072,16384,16385,32767,32768,49151]:
            lead=rng.randbytes(49151)
            q,r=divmod(len(lead)-19,255)
            start=b"\x00"+bytes(q)+bytes([r+1])+lead
            more=bytes(range(tail))
            if distance<=2048:
                code=bytes([64+((distance-1)%8)*4+tail,(distance-1)//8])
            elif distance<=3072:
                code=bytes([((distance-2049)%4)*4+tail,(distance-2049)//4])
            elif distance<=16384:
                code=b"\x21"+struct.pack("<H",4*(distance-1)+tail)
            else:
                code=bytes([17+8*(distance>=32768)])+struct.pack("<H",4*(distance%16384)+tail)
            copied=(lead[-distance:]*3)[:3]
            yield reference(start+code+more+b"\x11\0\0",lead+copied+more)
        for n in [1,2,3]:
            header=bytes([n+17])+b"x"*n
            yield reference(header+bytes([tail,0])+bytes(tail)+b"\x11\0\0",b"x"*(n+2)+bytes(tail))


if __name__=="__main__":
    if os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or not __debug__:
        raise RuntimeError("run in the designated isolated lab")
    with TemporaryDirectory() as tmp:
        src=Path(tmp)/"cases"
        with src.open("wb") as out:
            for pair in cases():
                out.write(pair)
        env=dict(os.environ,DRE_LZO1X_CASES=str(src),CGO_ENABLED="0")
        subprocess.run(["go","test","-count=1","-v","./internal/content","-run","^TestLibLZO1X$"],env=env,check=True)

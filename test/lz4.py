"""Raw LZ4 producer for differential testing. No cgo or library in DRE."""
import ctypes as ct
import os
from pathlib import Path
from random import Random
import struct
import subprocess
from tempfile import TemporaryDirectory


def cases():
    lib=ct.CDLL("liblz4.so.1")
    bound=lib.LZ4_compressBound
    bound.argtypes=[ct.c_int]
    fast,hc=lib.LZ4_compress_default,lib.LZ4_compress_HC
    fast.argtypes=[ct.c_void_p,ct.c_void_p,ct.c_int,ct.c_int]
    hc.argtypes=[*fast.argtypes,ct.c_int]
    rng=Random(183)
    sizes=[1,4,5,12,13,14,15,16,19,269,270,271,4095,4096,65534,65535,65536,65537,1048576]
    sizes.extend(rng.randrange(1,32768) for _ in range(1024))
    for i,n in enumerate(sizes):
        step=[1,3,13,270,4096,65535,n][i%7]
        original=(rng.randbytes(min(step,n))*((n+step-1)//step))[:n]
        if n==1048576:
            original=original[:65535]*16+original[:16]
        cap=bound(n)
        for codec,args in [(fast,()),(hc,(9,))]:
            dest=ct.create_string_buffer(cap)
            length=codec(original,dest,n,cap,*args)
            assert 0<length<=1048576
            yield struct.pack(">II",length,n)+dest.raw[:length]+original


if __name__=="__main__":
    if os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or not __debug__:
        raise RuntimeError("run in the designated isolated lab")
    with TemporaryDirectory() as d:
        path=Path(d)/"corpus"
        with path.open("wb") as file:
            for block in cases():
                file.write(block)
        env=dict(os.environ,DRE_LZ4_CASES=str(path),CGO_ENABLED="0")
        subprocess.run(["go","test","-count=1","-v","./internal/content","-run","^TestLibLZ4$"],env=env,check=True)

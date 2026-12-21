"""Test a bounded pure Go decoder against independent libzstd frames in the lab."""
import ctypes as c
import os
from pathlib import Path
from random import Random
import struct
import subprocess
from tempfile import TemporaryDirectory

P,S,I=c.c_void_p,c.c_size_t,c.c_int


class Reference:
    def __init__(self):
        self.lib=c.CDLL("libzstd.so.1")
        def func(name,result,*args):
            f=getattr(self.lib,"ZSTD_"+name)
            f.restype=result
            f.argtypes=args
            return f
        self.make=func("createCCtx",P)
        self.destroy=func("freeCCtx",S,P)
        self.set=func("CCtx_setParameter",S,P,I,I)
        self.is_error=func("isError",c.c_uint,S)
        self.pack=func("compress2",S,P,P,S,P,S)
        self.unpack=func("decompress",S,P,S,P,S)
        self.bound=func("compressBound",S,S)
        self.version=func("versionString",c.c_char_p)().decode()

    def encode(self,plain,level=3,known=True,check=True):
        ctx=self.make()
        assert ctx
        try:
            for kind,val in [(100,level),(200,int(known)),(201,int(check))]:
                assert not self.is_error(self.set(ctx,kind,val))
            buf=c.create_string_buffer(self.bound(len(plain)))
            n=self.pack(ctx,buf,len(buf),plain,len(plain))
            assert not self.is_error(n)
            return buf.raw[:n]
        finally:
            assert not self.is_error(self.destroy(ctx))

    def decode(self,src,size):
        buf=c.create_string_buffer(size)
        actual=self.unpack(buf,size,src,len(src))
        if self.is_error(actual):
            return None
        return buf.raw[:actual]


def corpus():
    rng=Random(228717)
    lengths=list(range(1,65))+[n+d for n in (128,256,512,1024,4096,16384,65536,
                              65792,131072,131072*2) for d in (-1,0,1)]
    for n in lengths:
        base=rng.randbytes(159)
        for data in (b"Z"*n,rng.randbytes(n),(base*(n//len(base)+1))[:n]):
            for level in (1,6):
                yield data,level
    for j in range(900):
        n=rng.randint(1,8192) if j<800 else rng.randint(48000,260000)
        base=rng.randbytes(rng.randint(1,330))
        if j%5==0:
            plain=bytes(rng.choices(base,k=n))
        elif j%5==1:
            plain=bytes(rng.randrange(2,13) for _ in range(n))
        elif j%5==2:
            plain=bytes((i//257+i)%256 for i in range(n))
        elif j%5==3:
            plain=bytearray()
            while len(plain)<n:
                plain.extend(base[:rng.randint(1,len(base))])
                plain.extend(rng.randbytes(9))
            plain=bytes(plain[:n])
        else:
            plain=(base*(n//len(base)+1))[:n]
        yield plain,(-3,1,3,7,11,17,19)[j%7]
    for n in (524287,1048575,1048576):
        head=rng.randbytes(65536)
        for level in (1,5,13):
            yield (head*16)[:n],level
            yield (b"0123456789"*104858)[:n],level


def make(path):
    lib=Reference()
    print("Independent libzstd",lib.version,flush=True)
    with path.open("wb") as out:
        for i,(plain,level) in enumerate(corpus()):
            frame=lib.encode(plain,level,not (i&1),bool(i&2))
            assert len(frame)<=1<<20
            assert lib.decode(frame,len(plain))==plain
            out.write(struct.pack(">II",len(frame),len(plain)))
            out.write(frame)
            out.write(plain)


def mutations(path):
    # Flip one bit per frame. With no checksum, a valid stream can
    # still be the wrong content. Compare bytes only on full success.
    lib=Reference()
    rng=Random(1540)
    with path.open("wb") as out:
        for i in range(128):
            base=rng.randbytes(rng.randint(4,210))
            n=rng.randint(64,4096)
            if i%3==0:
                data=bytes(rng.choices(range(11),k=n))
            elif i%3==1:
                data=(base*(n//len(base)+1))[:n]
            else:
                data=b"".join(base[:rng.randint(1,24)]+rng.randbytes(4) for j in range(56))
            src=lib.encode(data,1+i%9,not (i&1),bool(i&2))
            for _ in range(128):
                j=rng.randrange(5,len(src))
                changed=src[:j]+bytes([src[j]^(1<<rng.randrange(8))])+src[j+1:]
                ref=lib.decode(changed,len(data))
                want=ref or b""
                out.write(struct.pack(">III?",len(changed),len(data),len(want),want==data))
                out.write(changed)
                out.write(want)

if __name__=="__main__":
    if os.environ.get("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or not __debug__:
        raise RuntimeError("use designated lab")
    with TemporaryDirectory() as tmp:
        path=Path(tmp)/"frames"
        make(path)
        altered=Path(tmp)/"mutated"
        mutations(altered)
        env=dict(os.environ,DRE_ZSTD_FRAMES=str(path),DRE_ZSTD_MUTATED=str(altered),CGO_ENABLED="0")
        subprocess.run(["go","test","-count=1","-v","./internal/zstd","-run","^Test(Independent|Mutations)$"],
                       check=True,env=env)

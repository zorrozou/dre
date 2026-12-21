"""Independent classic XXH64 vectors and seed checks. No libxxhash in DRE."""
import ctypes as ct
import os
from pathlib import Path
from random import Random
import struct
import subprocess
from tempfile import TemporaryDirectory


def cases(path):
    lib=ct.CDLL("libxxhash.so.0")
    digest=lib.XXH64
    digest.argtypes=[ct.c_void_p,ct.c_size_t,ct.c_uint64]
    digest.restype=ct.c_uint64
    rng=Random(787)
    lengths=list(range(257))+[n+d for n in (512,1024,4096,8192,32768,65536,131072,1048576)
                              for d in (-1,0,1)]
    lengths.extend(rng.randrange(4097) for _ in range(4096))
    with path.open("wb") as file:
        for n in lengths:
            data=rng.randbytes(n)
            seed=rng.getrandbits(64)
            file.write(struct.pack(">IQQQ",n,seed,digest(data,n,0),digest(data,n,seed)))
            file.write(data)


if __name__=="__main__":
    if os.environ.get("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or not __debug__:
        raise RuntimeError("use designated lab")
    with TemporaryDirectory() as root:
        path=Path(root)/"reference"
        cases(path)
        env=dict(os.environ,DRE_XXH64_CASES=str(path),CGO_ENABLED="0")
        subprocess.run(["go","test","-count=1","-v","./internal/xxh64","-run","^TestIndependent$"],
                       check=True,env=env)

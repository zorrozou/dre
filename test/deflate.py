"""Standard library zlib creates independent raw, fixed and dynamic blocks."""
import os
from pathlib import Path
from random import Random
import struct
import subprocess
from tempfile import TemporaryDirectory
import zlib


def corpus():
    rng=Random(2405)
    lengths=[n+d for n in (2,256,512,4096,8192,32768,65536,131072) for d in (-1,0,1)]
    lengths.extend(rng.randrange(1,32769) for _ in range(1024))
    for i,n in enumerate(lengths):
        pattern=rng.randbytes(17+i%4096)
        original=(pattern*(n//len(pattern)+1))[:n] if i%5 else rng.randbytes(n)
        method=[zlib.Z_DEFAULT_STRATEGY,zlib.Z_FIXED,zlib.Z_HUFFMAN_ONLY,zlib.Z_RLE][i%4]
        z=zlib.compressobj(i%10,zlib.DEFLATED,-15,8,method)
        encoded=z.compress(original)+z.flush()
        assert zlib.decompress(encoded,-15)==original
        yield struct.pack(">II",len(encoded),n)+encoded+original


if __name__=="__main__":
    if os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or not __debug__:
        raise RuntimeError("use designated lab")
    with TemporaryDirectory() as tmp:
        path=Path(tmp)/"streams"
        with path.open("wb") as stream:
            for data in corpus():
                stream.write(data)
        env=dict(os.environ,DRE_RAW_DEFLATE=str(path),CGO_ENABLED="0")
        subprocess.run(["go","test","-count=1","-v","./internal/content","-run","^TestDeflate"],
                       check=True,env=env)

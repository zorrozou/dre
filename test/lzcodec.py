"""Independent full-output and exact-length oracle. Requires the dedicated Linux lab."""
import lzma
import os
from pathlib import Path
from random import Random
import struct
import subprocess
from tempfile import TemporaryDirectory


def store(root, name, data, payload):
    dest = root/(name+".input")
    assert not dest.exists()
    Path(str(dest)+".truth").write_bytes(data)
    dest.write_bytes(payload)


def generate(root):
    rng = Random(129183)
    samples = [b"", b"a", bytes(513), b"data recovery: samename\0"*275,
               bytes(range(256))*200, rng.randbytes(90000), b"abc"*900000,
               rng.randbytes(18*65536)+b"after new section"*10000+rng.randbytes(417000)+bytes(2168218)]
    for i, data in enumerate(samples):
        for j,(lc,lp,pb,dsize) in enumerate(((3,0,2,1<<20),(0,4,1,4096),(1,2,0,1<<16),
                                             (4,0,4,1<<19),(0,0,3,1<<15))):
            for typ, codec, fmt in (("raw",lzma.FILTER_LZMA2,lzma.FORMAT_RAW),
                                    ("alone",lzma.FILTER_LZMA1,lzma.FORMAT_ALONE)):
                params = dict(id=codec,dict_size=dsize,lc=lc,lp=lp,pb=pb)
                blob = lzma.compress(data,format=fmt,filters=[params])
                store(root,f"{typ}-{i}-{j}",data,blob)
                if typ == "alone":
                    known = blob[:5]+struct.pack("<Q",len(data))+blob[13:]
                    assert lzma.decompress(known,format=lzma.FORMAT_ALONE)==data
                    store(root,f"known-{i}-{j}",data,known)
        for j,mode in enumerate(["none","crc32","crc64","sha256"]):
            for k,dists in enumerate([[],[1],[256],[2,17,45]]):
                filters = [dict(id=lzma.FILTER_DELTA,dist=v) for v in dists]
                filters.append(dict(id=lzma.FILTER_LZMA2,dict_size=1<<20))
                blob = lzma.compress(data,format=lzma.FORMAT_XZ,check=[0,1,4,10][j],filters=filters)
                store(root,f"xz-{i}-{j}-{k}",data,blob)
            multi = subprocess.check_output(["xz","-c","-2","--threads=2","--check="+mode,
                                             "--block-size=64KiB"],input=data)
            store(root,f"xz-multi-{i}-{j}",data,multi)
    assert len(list(root.glob("*.input")))==280
    if exe:=os.getenv("DRE_NO_EOS"):
        rng=Random(0x608203)
        for i,n in enumerate([0,1,2,3,9,19,255,256,511,1024,4096,65537,500000]):
            for k,data in enumerate([bytes(n),rng.randbytes(n),(b"prefix#name\x00"*(n//12+1))[:n]]):
                buf = subprocess.check_output([exe],input=data)
                assert lzma.decompress(buf,format=lzma.FORMAT_ALONE)==data
                store(root,f"plain-{i}-{k}",data,buf)
        assert len(list(root.glob("*.input")))==319


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    with TemporaryDirectory() as name:
        generate(Path(name))
        env = dict(os.environ,DRE_LZ_SAMPLES=name)
        subprocess.run(["go","test","-count=1","-v","./internal/xz","-run","^TestReferenceStreams$"],
                       env=env,check=True)

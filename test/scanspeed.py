"""Optional end-to-end timing, on a synthetic RAM-backed source only."""
import json
import os
from pathlib import Path
import random
import statistics
import sys
from tempfile import TemporaryDirectory
import time

from preview import BODY, PREVIEW
from restart import Job, compare

M=1<<20
FORMATS=("gzip lucene zlib bzip2 xz zstd lzop lz4 cpio 7z rar ar tar tiff bmp webp mkv "
         "mp4 rpm pgwal innodb translog binlog mp3 flv ogg wav sqlite iso jpeg png gif "
         "zip pdf elf pe class macho").split()


def measure(exe):
    with TemporaryDirectory(dir="/dev/shm") as tmp:
        root=Path(tmp)
        path=root/"input"
        tile=bytearray(random.Random(43).choices(b"23456789abcdef01",k=M))
        with path.open("wb") as fd:
            for i in range(128):
                if i%8==0:
                    fd.write(tile[:-len(BODY)]+BODY)
                else:
                    fd.write(tile)
        path.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(path))],target="m")
        for case,formats in enumerate([FORMATS[:1],FORMATS]):
            options=[s for name in formats for s in ("--driver",name)]
            groups=[1,2,4,8,16]
            times={n:[] for n in groups}
            reference=None
            for trial in range(6):
                for n in groups:
                    j=Job(exe,None,root/f"{case}-{trial}-{n}",spec,options)
                    p=j.plan(PREVIEW,"--scan-workers",n)
                    start=time.monotonic()
                    s=j.call("run",p)
                    elapsed=time.monotonic()-start
                    r=j.report(p)
                    assert s["preview"]["files"]==s["candidates"]==16 and s["scanned"]==128*M,s
                    if reference is None:
                        reference=r
                    compare(r,reference)
                    assert s["read_bytes"]==reference["summary"]["read_bytes"]
                    if trial:
                        times[n].append(round(elapsed*1000,2))
                groups=groups[1:]+groups[:1]
            for n,v in times.items():
                print("FC09e timing",json.dumps(dict(formats=len(formats),workers=n,median_ms=statistics.median(v),ms=v,
                    read_bytes=reference["summary"]["read_bytes"])),flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("unprivileged remote test host with assertions only")
    measure(Path(sys.argv[1]).resolve())

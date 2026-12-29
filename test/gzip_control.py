"""Independent, fixed-size GZIP control for the remote synthetic drill only.

The parent supplies a private directory with one tiny, trusted, immutable
fixture. This control does not accept external paths or arbitrary disks.
"""
from hashlib import sha256
import json
import os
from pathlib import Path
import stat
import sys
import zlib

SOURCE=Path("case.img")
OUT=Path("out")
STATE=Path("work")/"receipts.jsonl"
SIZE=(8<<20)+16384
LIMIT=1<<20


def digest(b):
    return sha256(b).hexdigest()


def members(data):
    at=-1
    while True:
        at=data.find(b"\x1f\x8b\x08",at+1)
        if at<0:
            return
        # The experiment admits only single GZIP members of bounded size.
        trial=zlib.decompressobj(31)
        window=memoryview(data)[at:at+LIMIT]
        try:
            if len(trial.decompress(window,LIMIT+1))>LIMIT:
                continue
        except zlib.error:
            continue
        if trial.eof and not trial.unconsumed_tail:
            yield at,window[:len(window)-len(trial.unused_data)]


def receipts():
    assert stat.S_ISREG(STATE.lstat().st_mode)
    header,*rows=map(json.loads,STATE.read_text().splitlines())
    return header,rows


def save(f,item):
    f.write(json.dumps(item,separators=(",",":"))+"\n")
    f.flush()
    os.fsync(f.fileno())


def extract(mode):
    st=SOURCE.lstat()
    assert stat.S_ISREG(st.st_mode) and st.st_size==SIZE and not st.st_mode&0o222
    assert stat.S_ISDIR(OUT.lstat().st_mode) and stat.S_ISDIR(STATE.parent.lstat().st_mode)
    data=SOURCE.read_bytes()
    assert len(data)==SIZE
    header=dict(source=digest(data))
    rows=[]
    if mode=="resume":
        old,rows=receipts()
        assert old==header and len(rows)==1
    with STATE.open("a" if rows else "x") as f:
        if not rows:
            save(f,header)
        count=written=0
        for at,part in members(data):
            name=f"recovered-{at:016x}.gz"
            dest=OUT/name
            row=dict(offset=at,file=name,length=len(part),sha256=digest(part))
            fresh=count>=len(rows)
            if fresh:
                with dest.open("xb") as o:
                    o.write(part)
                    o.flush()
                    os.fsync(o.fileno())
            else:
                assert rows[count]==row
            assert stat.S_ISREG(dest.lstat().st_mode) and dest.read_bytes()==part
            if fresh:
                save(f,row)
                if mode=="stop":
                    os._exit(73)
            written+=len(part)
            count+=1
        assert count>=len(rows)
        print(json.dumps(dict(delivered=count,written=written,
                              read_bytes=SIZE*(1+int(mode=="resume")))))


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    assert Path.cwd().name=="script" and Path.cwd().parent.name.startswith("dre-bm03-")
    os.umask(0o077)
    if len(sys.argv)==3 and sys.argv[1]=="lookup":
        print(json.dumps([r for r in receipts()[1] if r["sha256"]==sys.argv[2]]))
    else:
        mode,=sys.argv[1:]
        assert mode in ("first","stop","resume")
        extract(mode)

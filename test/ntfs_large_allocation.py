"""IO01g. Primary NTFS allocation inspection above the earlier unit bound."""
from pathlib import Path
from tempfile import TemporaryDirectory
import os
import subprocess
import sys

from acceptance import cli
from allocation import checked
from allocation_profile import shape, verify
from file_free_scan import M, document
from ntboot import CURRENT_NTFS,num
from restart import Job, snapshot
from xfsdevices import require_lab

TAG = "IO01g"
UNIT = 4096
SIZE = 12 << 40 if os.environ.get("DRE_NTFS_12T")=="1" else 257 << 30
MAX_STORAGE = 1024*M
MAX_READ = 2*(SIZE//UNIT//8+M)


def independent_bits(path,count):
    # Keep only a three-byte sample beyond the old cluster limit while
    # counting all valid bits. Never read the entire file into memory.
    seen = used = 0
    sample = b""
    start = 1<<23
    with subprocess.Popen(["ntfscat","-i","6",str(path)],stdout=subprocess.PIPE) as proc:
        try:
            while data := proc.stdout.read(4*M):
                if seen<=start<seen+len(data):
                    sample = data[start-seen:start-seen+3]
                valid = max(0,min(len(data)*8,count-8*seen))
                word = int.from_bytes(data,"little")
                if valid!=8*len(data):
                    word &= (1<<valid)-1
                used += word.bit_count()
                seen += len(data)
                assert seen<=(count+7)//8+UNIT
            assert proc.wait(timeout=30)==0
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()
    assert seen>=(count+7)//8 and len(sample)==3
    return used,sample,seen


def sparse(path):
    with path.open("xb") as s:
        s.truncate(SIZE)
    # A new sparse regular file only. Stop if a formatter tries to
    # materialize more than this test's physical lab storage budget.
    with subprocess.Popen(["mkntfs","-Q","-F","-s","512","-c",str(UNIT),str(path)],
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as proc:
        try:
            for _ in range(1500):
                if path.stat().st_blocks*512>MAX_STORAGE:
                    raise RuntimeError("sparse fixture unexpectedly large")
                try:
                    assert proc.wait(timeout=0.04)==0
                    break
                except subprocess.TimeoutExpired:
                    pass
            else:
                raise RuntimeError("sparse fixture timeout")
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()
    path.chmod(0o400)
    st = path.stat()
    assert st.st_size==SIZE and st.st_blocks*512<=MAX_STORAGE
    with path.open("rb") as f:
        boot = f.read(512)
    assert (num(boot,40)+1)*512==SIZE and num(boot,11,2)==512 and boot[13]==8
    count = num(boot,40)*512//UNIT
    assert count>(1<<26)
    used,sample,n = independent_bits(path,count)
    print("NTFS sparse map",SIZE,st.st_blocks*512,count,used,n,flush=True)
    return count,(count-used)*UNIT,sample


def query(exe,root,path,offset,length,*,bins=0,prior=None):
    flags = ("--allocation-bins",bins) if bins else ()
    args = ("--driver","ntfs","--inspect-allocation",f"{offset}:{length}","--max-read",MAX_READ,*flags)
    j = Job(exe,None,root,document(path),args)
    p = j.plan()
    assert p["filesystems"]==[dict(name="ntfs",version=CURRENT_NTFS)]
    if prior:
        cli(prior,"run","--plan",j.root/(p["id"]+".json"),"--approve",p["id"],fail=True)
        assert not snapshot(j.out) and not snapshot(j.work)
        old = Job(prior,None,root/"old",document(path),args)
        op = old.plan()
        assert op["filesystems"]==[dict(name="ntfs",version="18")]
        denied = subprocess.run([prior,"run","--plan",old.root/(op["id"]+".json"),"--approve",op["id"]],
                                timeout=45,capture_output=True)
        assert denied.returncode and b"budget" in denied.stderr.lower(),(denied.returncode,denied.stderr[:220])
        assert not snapshot(old.out)
        print("NTFS previous unit limit",bins,length)
    s = j.call("run",p)
    r = j.report(p)
    assert r["summary"]==s and s["status"]=="completed",s
    assert not r.get("candidates") and not r.get("receipts")
    a = r["allocation"]
    if bins:
        shape(a,bins)
    else:
        checked(r,"ntfs",offset,length)
    assert not s["scanned"] and not s["written"] and not s["delivered"]
    after = j.call("resume",p)
    assert after["read_bytes"]==2*s["read_bytes"] and j.report(p)["allocation"]==a
    assert not snapshot(j.out)
    print("NTFS query reads",offset,length,bins,s["read_bytes"])
    return a,s["read_bytes"]


def check(exe,prior,root):
    path = root/"disk"
    count,free,bitmap = sparse(path)
    st = path.stat()
    full,n = query(exe,root/"whole",path,0,SIZE,prior=prior)
    bins,m = query(exe,root/"bins",path,0,SIZE,bins=17,prior=prior)
    for a in (full,bins):
        assert a["free_bytes"]==free and a["unknown_bytes"]==a["conflict_bytes"]==0
        assert a["occupied_bytes"]==SIZE-free
    verify(bins,full,17)
    assert n==m and count//8<n<count//8+M
    # Exercise an unaligned query entirely beyond 2**26 clusters.
    start = (1<<26)*UNIT+37
    length = 13*UNIT+127
    local,k = query(exe,root/"local",path,start,length)
    assert k<64*1024
    for i in range(start//UNIT,(start+length-1)//UNIT+1):
        used = bool(bitmap[i//8-(1<<23)] & 1<<(i%8))
        row, = [s for s in local["segments"] if s["offset"]<=max(start,i*UNIT)<s["offset"]+s["length"]]
        assert row["allocation"]==("used" if used else "free")
    now = path.stat()
    assert (st.st_size,st.st_mtime_ns,st.st_blocks)==(now.st_size,now.st_mtime_ns,now.st_blocks)
    print(TAG,"sparse",SIZE,count,17,3,0,flush=True)


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as tmp:
        check(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None,Path(tmp))

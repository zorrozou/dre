"""Compare actual CLI query output for the same current allocation questions."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import os
import subprocess
import sys

from acceptance import cli, digest
from xfs_v4_ranges import make_input
from xfsdevices import require_lab


def profile_rows(rows,start,length):
    end = start+length
    at = start
    counts = dict.fromkeys(("free_bytes","occupied_bytes","unknown_bytes","conflict_bytes"),0)
    free = []
    for row in rows:
        n = row["length"]
        assert at==row["offset"] and n>0
        k = row["allocation"]
        if k in ("used","shared","reserved"):
            k = "occupied"
        if k=="free" and (row.get("unconfirmed") or row.get("unordered")):
            k = "unknown"
        counts[k+"_bytes"] += n
        if k=="free":
            if free and free[-1]["offset"]+free[-1]["length"]==at:
                free[-1]["length"]+=n
            else:
                free.append(dict(offset=at,length=n))
        at+=n
    assert at==end
    return dict(**counts,free_runs=len(free),largest_free=max(free,key=lambda x:x["length"],default=None))


def inspect(exe,path,root,start,length,bins=None):
    with TemporaryDirectory(dir=root) as tmp:
        work,out = Path(tmp)/"w",Path(tmp)/"o"
        work.mkdir()
        out.mkdir()
        extra = ("--allocation-bins",bins) if bins else ()
        p = cli(exe,"plan","--source",path,"--work",work,"--output",out,"--driver","xfs",
                "--method","v4-primary","--inspect-allocation",f"{start}:{length}",
                "--max-candidates",8192,"--max-read",16<<20,*extra)
        plan = Path(tmp)/"plan"
        plan.write_text(json.dumps(p))
        s = cli(exe,"run","--plan",plan,"--approve",p["id"])
        assert s["status"]=="completed" and not list(out.iterdir()) and s["written"]==0
        raw = subprocess.check_output([exe,"query","--work",work,"--job",p["id"]],timeout=90)
        assert json.loads(raw)["summary"]==s
        return raw,json.loads(raw)["allocation"],s["read_bytes"]


def measure(exe,path,root,start,length,enc):
    def counts(raw):
        def n(b):
            return len(enc.encode_ordinary(b.decode("utf-8")))
        packed = (json.dumps(json.loads(raw),ensure_ascii=False,separators=(",",":"))+"\n").encode()
        return len(raw),n(raw),n(packed)
    # At most 8192 1-KiB units in one detailed query, before coalescing.
    chunk = 8<<20
    pieces = 0
    volume = [0,0,0]
    segments = []
    read = 0
    for i in range(start,start+length,chunk):
        raw,d,io = inspect(exe,path,root,i,min(start+length-i,chunk))
        assert "profile" not in d
        volume = [a+b for a,b in zip(volume,counts(raw),strict=True)]
        pieces+=1
        segments.extend(d["segments"])
        read+=io
    want = profile_rows(segments,start,length)
    raw,d,io = inspect(exe,path,root,start,length,1)
    got = {k:(d[k] if k in d else d["profile"].get(k)) for k in want}
    assert want==got and len(d["profile"]["bins"])==1 and not d["segments"]
    # If the caller already runs its own aggregator, both ways can return
    # this same small answer. This is independent of the CLI output budget.
    answer = (json.dumps(want,separators=(",",":"))+"\n").encode()
    print("Allocation query cost",length,pieces,len(segments),*volume,read,*counts(raw),io,
          len(enc.encode_ordinary(answer.decode("utf-8"))),want["free_runs"],want["free_bytes"],flush=True)


def main():
    require_lab()
    if not os.getenv("TIKTOKEN_CACHE_DIR"):
        raise SystemExit("use a local tokenizer cache")
    import tiktoken
    import tiktoken.load
    def offline(*args,**kwargs):
        raise RuntimeError("cached o200k_base data required")
    tiktoken.load.read_file = offline
    assert tiktoken.__version__=="0.12.0"
    encoding = tiktoken.get_encoding("o200k_base")
    exe = Path(sys.argv[1]).resolve(strict=True)
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        path,_,original = make_input(root)
        measure(exe,path,root,0,8<<20,encoding)
        measure(exe,path,root,0,path.stat().st_size,encoding)
        assert digest(path.read_bytes())==original


if __name__=="__main__":
    main()

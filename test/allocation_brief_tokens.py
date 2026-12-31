"""Offline token counts for full and brief reports from the same job."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from allocation_brief import BRIEF, compare
from restart import snapshot
from xfs_v4_ranges import make_input
from xfsdevices import require_lab


def measure(exe,root,path,enc,n):
    work = root/("w"+str(n))
    out = root/("o"+str(n))
    work.mkdir()
    out.mkdir()
    length = path.stat().st_size if n else 8<<20
    args = ["--allocation-bins",n] if n else []
    p = cli(exe,"plan","--source",path,"--work",work,"--output",out,"--driver","xfs",
            "--method","v4-primary","--inspect-allocation",f"0:{length}","--max-candidates",8192,*args)
    plan = root/("plan"+str(n))
    plan.write_text(json.dumps(p))
    s = cli(exe,"run","--plan",plan,"--approve",p["id"])
    assert s["status"]=="completed" and not list(out.iterdir())
    ref = ("--work",work,"--job",p["id"])
    def query(*opts):
        b = subprocess.check_output([exe,"query",*ref,*opts],timeout=90)
        return len(enc.encode_ordinary(b.decode())),json.loads(b)
    mark = snapshot(work)
    away = path.with_suffix(".away")
    path.rename(away)
    try:
        whole,a = query()
        compact,b = query(BRIEF)
        assert compare(exe,ref,a)==b and b["method"]==p["request"]["methods"][0]
        assert b["checked_now"] is False and b["status"]=="completed"
        top = 0
        if n:
            top,page = query(BRIEF,"--limit","3")
            assert page["snapshot"]==b["snapshot"] and 0<len(page["most_free"])<=3
        print("Offline query cost",length,n,whole,compact,top,b["free_runs"],b["free_bytes"],flush=True)
        assert snapshot(work)==mark and not list(out.iterdir())
    finally:
        away.rename(path)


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
        for n in (0,1,17,256):
            measure(exe,root,path,encoding,n)
        assert digest(path.read_bytes())==original


if __name__=="__main__":
    main()

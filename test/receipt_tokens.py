"""Count returned content for one specific after-delivery question, offline."""
import gzip
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from preview import Pair
from queryreports import BODY,GZIP,digest,output
from querytokens import offline
from receipt_lookup import FIND


def packed(o):
    return json.dumps(o,ensure_ascii=False,separators=(",",":"))


def client(report,wanted):
    # A pre-existing, narrow client can return just the requested names
    # and ranges. This projection omits checks and evidence on purpose.
    return [[r["file"],r["logical"]] for r in report["receipts"]
            if r["sha256"]==wanted and r["verified"]]


def compare(enc,exe,count):
    def tokens(s):
        return len(enc.encode_ordinary(s))
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),b"!".join(gzip.compress(f"target-{i:04d}".encode(),mtime=0)
                                      for i in range(count)))
        p=j.plan(*GZIP)
        rep=j.run(p)
        assert len(rep["receipts"])==count
        j.src.unlink()
        j.target.rename(j.root/"unavailable")
        args=(exe,"query",*j.ref(p))
        raw=output(*args).decode()
        assert json.loads(raw)==rep
        for label,target,expected in (("hit",f"target-{count//2:04d}",1),("miss","not present",0)):
            wanted=digest(gzip.compress(target.encode(),mtime=0))
            local=client(rep,wanted)
            response=output(*args,FIND,wanted).decode()
            a=json.loads(response)
            assert a["whole_matches"]==a["matched"]==len(local)==expected
            assert [[r["file"],r["logical"]] for r in a["rows"]]==local
            assert a["ordinary_receipts"]==count and a["finished"] and not a["checked_now"]
            assert all(v["whole"] and v["original"]=="not_checked" for v in a["rows"])
            print("RU03g tokens",label,count,expected,tokens(raw),tokens(packed(rep)),
                  tokens(response),tokens(packed(local)),flush=True)


def repeated(enc,exe,count):
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),BODY*count)
        p=j.plan(*GZIP)
        rep=j.run(p)
        args=(exe,"query",*j.ref(p))
        wanted=digest(BODY)
        local=client(rep,wanted)
        assert len(local)==count
        rows=[]
        after=[]
        pages=cost=0
        while True:
            raw=output(*args,FIND,wanted,*after).decode()
            cost+=len(enc.encode_ordinary(raw))
            pages+=1
            a=json.loads(raw)
            assert a["whole_matches"]==a["matched"]==count and not a["checked_now"]
            rows.extend([v["file"],v["logical"]] for v in a["rows"])
            if not a.get("next"):break
            assert a["next"]==len(rows)<=count and pages<3
            after=["--offset",len(rows),"--snapshot",a["snapshot"]]
        assert rows==local
        print("RU03g copies",count,pages,len(enc.encode_ordinary(packed(rep))),cost,
              len(enc.encode_ordinary(packed(local))),flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0 and os.getenv("TIKTOKEN_CACHE_DIR")
    import tiktoken
    import tiktoken.load
    tiktoken.load.read_file=offline
    assert tiktoken.__version__=="0.12.0"
    enc=tiktoken.get_encoding("o200k_base")
    exe=Path(sys.argv[1]).resolve()
    for n in (1,64,256):
        compare(enc,exe,n)
    repeated(enc,exe,70)

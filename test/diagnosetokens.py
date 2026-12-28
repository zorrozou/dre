"""Optional diagnostic output measurement using a previously cached tokenizer."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from copylimit import GZIP,LUCENE,PART,require_lab
from preview import Pair,BODY
from querytokens import offline,output,record


def trial(exe,encoding):
    scenarios=[
        ("one",BODY,GZIP,False),
        ("many",(BODY+record())*48,(*GZIP,*LUCENE),False),
        ("withheld",(BODY+bytes(77))*96,(*GZIP,"--directory","unknown"),False),
        ("write",(BODY+bytes(31))*96,(*GZIP,"--max-write",len(BODY)*13+1),True),
    ]
    options=(*LUCENE,PART,"--max-record",len(record()))
    for n in range(48):options+=("--gap",str(n*len(record())+2048)+":1024")
    scenarios.append(("gaps",record()*48,options,False))
    import squashfs
    files={"docs/record-%03d.gz"%i:BODY for i in range(128)}
    scenarios.append(("folder",squashfs.make(files,alias=False),("--driver","squashfs","--include-live","--check-stream","gzip"),False))
    for label,src,opts,fail in scenarios:
        with TemporaryDirectory() as td:
            j=Pair(exe,Path(td),src)
            p=j.plan(*opts)
            j.run(p,fail=fail)
            j.src.rename(j.root/"offline")
            j.target.rename(j.root/"delivery")
            ref=j.ref(p)
            raw=[output(exe,"query",*ref,*f) for f in ((),("--summary",),("--stats",))]
            raw.append(output(exe,"diagnose",*ref))
            full,s,a,d=map(json.loads,raw)
            assert full["summary"]==s and a["snapshot"]==d["snapshot"]
            for k in ("written","read_bytes","status","candidates"):
                assert s[k]==a[k]==d[k]
            assert d["whole"]==a["whole"] and d["output_files"]==s["delivered"]
            expected={"one":(1,1),"many":(96,96),"withheld":(96,0),"write":(96,13),"gaps":(48,96),"folder":(128,128)}
            assert (d["candidates"],d["output_files"])==expected[label]
            if label=="write":assert d["stop_code"]==s["stop_code"]=="write_bytes"
            if label=="gaps":assert d["whole"]==0 and len(s["gaps"])==48
            def count(b):return len(encoding.encode_ordinary(b.decode("utf-8")))
            packed=[json.dumps(x,ensure_ascii=False,separators=(",",":")).encode() for x in (full,s,a,d)]
            print("RU03c tokens",label,*map(count,raw),*map(count,packed),flush=True)


if __name__=="__main__":
    require_lab()
    if not os.getenv("TIKTOKEN_CACHE_DIR"):raise SystemExit("use the cached encoding")
    import tiktoken
    import tiktoken.load
    tiktoken.load.read_file=offline
    assert tiktoken.__version__=="0.12.0"
    enc=tiktoken.get_encoding("o200k_base")
    for _ in range(3):trial(Path(sys.argv[1]).resolve(),enc)

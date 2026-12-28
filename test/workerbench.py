"""Optional CP02e comparison, synthetic data on the remote lab only."""
import gzip
import json
from pathlib import Path
import random
import statistics
import sys
from tempfile import TemporaryDirectory
from time import perf_counter_ns

from exportworkers import Pair, BODY, GZIP, WORKERS, ordinary, require_lab, cli


def timing(exe):
    rng=random.Random(72)
    for case,payloads in (("tiny",[BODY]*37),
                          ("medium",[gzip.compress(rng.randbytes(1<<18),mtime=0) for _ in range(16)]),
                          ("large",[gzip.compress(rng.randbytes(4<<20),mtime=0) for _ in range(12)])):
        src=b"".join(item+bytes(13) for item in payloads)
        data={1:[],4:[]}
        for trial in range(6):
            for jobs in ((1,4) if trial%2==0 else (4,1)):
                with TemporaryDirectory() as td:
                    j=Pair(exe,Path(td),src)
                    p=j.plan(*GZIP,WORKERS,jobs)
                    plan=j.root/"plan.json"
                    plan.write_text(json.dumps(p))
                    start=perf_counter_ns()
                    s=cli(exe,"run","--plan",plan,"--approve",p["id"])
                    elapsed=(perf_counter_ns()-start)/1e6
                    r=cli(exe,"query",*j.ref(p))
                    assert r["summary"]==s and s["export_workers"]==jobs
                    assert s["written"]==sum(map(len,payloads)),(s["written"],sum(map(len,payloads)))
                    out=ordinary(j.target/("job-"+p["id"]),r)
                    assert sorted(out.values())==sorted(payloads)
                    if trial:data[jobs].append(round(elapsed,2))
        print("CP02e timed",case,len(src),"bytes",data,"medians",
              statistics.median(data[1]),statistics.median(data[4]),flush=True)


if __name__=="__main__":
    require_lab()
    timing(Path(sys.argv[1]).resolve())

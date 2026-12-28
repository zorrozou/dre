"""Recovery of bounded prefixes and replay of repeated member signatures."""
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from restart import Job, compare
from storage import striped


def incomplete(exe, kind, item, expected, *flags):
    for options in ([],["--allow-partial"],["--allow-partial","--match-sha256",digest(expected)]):
        s,c,r=trial(exe,item,[kind],*flags,*options)
        x,=[x for x in c if x["region"]["offset"]==0]
        assert s["status"]=="partial" and x["grade"]=="partial" and x["region"]["length"]==len(expected), (s,x)
        if options==["--allow-partial"]:
            assert len(r)==1 and r[0]["sha256"]==digest(expected) and x["disposition"]=="fragments"
        else:
            assert not r


def restart(exe,worker,kind,items,*,image=None,at_checkpoint=1):
    if image is None:
        image=b"".join(items)
    with TemporaryDirectory() as name:
        root=Path(name)
        spec=striped(root,image+bytes(-len(image)%2048),512,4)
        def check(label,stop):
            job=Job(exe,worker,root/label,spec,["--driver",kind,"--window",251])
            p=job.plan()
            if stop:
                partial=job.stop(p,"validation-batch",second=True)
                assert len(partial["candidates"])==at_checkpoint and not partial.get("receipts")
                job.call("resume",p)
            else:
                job.call("run",p)
            r=job.report(p)
            assert len(r["candidates"])==len(items) and job.files(p,r)==items
            job.call("resume",p)
            compare(job.report(p),r)
            return r
        direct=check("direct",False)
        resumed=check("resumed",True)
        compare(resumed,direct)
        print("FC04 records",kind,"4 sources, interrupted after 64 markers, no false suffix or duplicate",len(items),
              "objects",len(image),"bytes, read",direct["summary"]["read_bytes"],resumed["summary"]["read_bytes"],flush=True)

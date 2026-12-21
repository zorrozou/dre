"""Optional paired run with the preceding binary on exactly the same bytes."""
from pathlib import Path
from tempfile import TemporaryDirectory
import sys
import os

from acceptance import digest
from ext4 import kernel_image
from extbackup import MODE, WANT, KINDS
from restart import Job, compare
from xfsdevices import require_lab


def measure(exe,before,kind):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        data=bytearray(kernel_image("ext4-"+kind))
        data[1024:2048]=bytes(1024)
        source=root/"image"
        source.write_bytes(data)
        source.chmod(0o400)
        spec=dict(members=[dict(id="data",path=str(source))],target="data")
        args=("--driver","ext4","--include-live",*MODE)

        def execute(name,binary,limit=0,blocked=False):
            job=Job(binary,None,root/name,spec,args)
            p=job.plan("--max-read",limit)
            job.call("run",p,fail=blocked)
            r=job.report(p)
            if blocked:
                assert r["summary"]["status"]=="budget_exhausted"
                assert not job.output(p).exists() and not r.get("receipts")
            else:
                assert sorted(job.files(p,r))==sorted(WANT)
            assert source.stat().st_mode&0o777==0o400
            assert digest(source.read_bytes())==digest(data)
            return r

        ref=execute("original",before)
        after=execute("optimized",exe)
        compare(after,ref)
        a=ref["summary"]["read_bytes"]
        b=after["summary"]["read_bytes"]
        assert a-b==len(data)-1024,(a,b)
        cap=120<<20
        assert b<cap<a
        execute("low-before",before,cap,True)
        compare(execute("low-after",exe,cap),ref)
        if kind=="sparse4":
            worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
            stop=Job(exe,worker,root/"restart",spec,args)
            p=stop.plan()
            snapshot=stop.stop(p,"probe")
            assert not snapshot.get("candidates") and not snapshot.get("receipts")
            stop.call("resume",p)
            again=stop.report(p)
            compare(again,ref)
            assert again["summary"]["read_bytes"]-snapshot["summary"]["read_bytes"]>=len(data)
            print("FS08e reopened after durable probe",snapshot["summary"]["read_bytes"],again["summary"]["read_bytes"],flush=True)
        print("FS08e",kind,len(data),a,b,round(100*(a-b)/a,3),"percent, capped result verified",flush=True)


if __name__=="__main__":
    require_lab()
    exe,before=map(lambda s:Path(s).resolve(),sys.argv[1:])
    for kind in KINDS:
        measure(exe,before,kind)

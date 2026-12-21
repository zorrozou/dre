"""Generate authentic HDFS checksum sidecars in memory using two public APIs."""
import hashlib
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("only in an unprivileged designated lab")
    with TemporaryDirectory() as d:
        root=Path(d).resolve()
        raw=hashlib.shake_256(b"independent hdfs offline verification").digest(512*1024+73)
        code=Path("test/ref/HdfsUnits.java").resolve(strict=True)
        meta=subprocess.run(["java","-Xmx128m","-Djava.io.tmpdir="+str(root),
                             "-Duser.home="+str(root),"-cp",os.environ["DRE_HADOOP_CP"],code],
                            cwd=root,check=True,timeout=60,input=raw,stdout=subprocess.PIPE).stdout
        assert len(meta)==sum(11+4*((len(raw)+size-1)//size) for size in (512,1024,4096))*2
        for name,data in (("block",raw),("sidecars",meta)):
            path=root/name
            with path.open("xb") as fd:
                fd.write(data)
            path.chmod(0o400)
        cmd=["go","test","-count=1","-v","-run","^TestHadoop$","./examples/inventory"]
        p=subprocess.run(cmd,timeout=90,stdout=subprocess.PIPE,text=True,env=dict(os.environ,DRE_HDFS_UNITS=str(root)))
        print(p.stdout)
        p.check_returncode()
        assert "--- PASS: TestHadoop " in p.stdout
        assert (root/"block").read_bytes()==raw and (root/"sidecars").read_bytes()==meta

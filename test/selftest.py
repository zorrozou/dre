"""Built-in smoke check. No source or scratch directory is supplied."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def run(exe):
    details=json.loads(subprocess.check_output([exe,"capabilities","--details"],timeout=10))
    fs=sum(d["kind"]=="filesystem" for d in details["profiles"])
    raw=sum(d["kind"]=="carver" for d in details["profiles"])
    assert fs>=16 and raw>=42
    with TemporaryDirectory() as f:
        p=Path(f)
        sentinel=p/"untouched"
        sentinel.write_bytes(b"reference")
        env={**os.environ,"TMPDIR":str(sentinel),"HOME":str(sentinel),"PATH":""}
        before=sentinel.stat()
        def command(*args):
            return subprocess.run([exe,"selftest",*args],cwd=p,env=env,capture_output=True,timeout=10)
        r=command()
        assert r.returncode==0 and not r.stderr and len(r.stdout)<4096
        j=json.loads(r.stdout)
        assert j["algorithm"]==details["algorithm"] and j["mode"]=="memory" and j["passed"] is True
        assert (j["filesystems"],j["carvers"])==(fs,raw)
        assert [(s["name"],s["count"]) for s in j["checks"]]==[
            ("registry",fs+raw),("filesystem_negative",fs),("carver_negative",raw),
            ("romfs",3),("records",7),("custom_rule",3),("read_scope",4)]
        assert all(s["passed"] is True and "driver" not in s for s in j["checks"])
        assert command().stdout==r.stdout
        for arg in ("--source","--output","--plan","--approve","--driver","--rule","--storage","--read","extra"):
            denied=command(arg,"untouched")
            assert denied.returncode and not denied.stdout
        assert list(p.iterdir())==[sentinel] and before.st_mtime_ns==sentinel.stat().st_mtime_ns
        assert sentinel.read_bytes()==b"reference"
        print("RU03d memory",fs,raw,len(j["checks"]),len(r.stdout))


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":raise SystemExit("Use the test server")
    run(Path(sys.argv[1]).resolve())

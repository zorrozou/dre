"""Opt-in workspace check. Exercise only private directories of this lab."""
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory


def main(exe):
    with TemporaryDirectory() as d:
        root=Path(d)
        work=root/"authorized test"
        work.mkdir(mode=0o700)
        untouched=work/"probe.img"
        untouched.write_bytes(b"untouched")
        original=untouched.stat()
        hidden=work/".dre-test-other"
        hidden.mkdir()
        (hidden/"state.json").write_bytes(b"other")
        link=root/"alias"
        link.symlink_to(work,target_is_directory=True)
        blocked=root/"blocked"
        blocked.mkdir(mode=0o500)

        def check(path,ok,*args):
            r=subprocess.run([exe,"selftest","--work",str(path),*args],capture_output=True,timeout=20)
            assert (not r.returncode)==ok,(r.returncode,r.stderr[:80])
            assert str(root).encode() not in r.stdout+r.stderr and b"probe.img" not in r.stdout+r.stderr
            if not r.stdout:
                assert not ok
                return
            j=json.loads(r.stdout)
            assert j["mode"]=="workspace" and j["passed"] is ok
            if not ok:
                assert not j["checks"][-1]["passed"] and j["checks"][-1]["name"]=="scratch"
                return
            assert not r.stderr and "retained_scratch" not in j
            assert len(j["checks"])==13 and all(x["passed"] for x in j["checks"])
            assert [(x["name"],x["count"]) for x in j["checks"][-6:]]==[
                ("scratch",1),("preview",1),("delivery",2),("resume",2),("offline_verify",2),("cleanup",1)]
            return r.stdout

        expected=check(work,True)
        with ThreadPoolExecutor(max_workers=8) as pool:
            assert all(b==expected for b in pool.map(lambda _:check(work,True),range(16)))
        bad=["",str(work)+"/../authorized test",root/"absent",untouched,link,link/".dre-test-other",blocked]
        try:
            for p in bad:check(p,False)
        finally:
            blocked.chmod(0o700)
        for flag in ("--source","--output","--approve","--rule"):
            check(work,False,flag,"untouched")
        assert set(work.iterdir())=={hidden,untouched} and not list(blocked.iterdir()) and link.is_symlink()
        assert (hidden/"state.json").read_bytes()==b"other" and untouched.read_bytes()==b"untouched"
        assert original.st_ino==untouched.stat().st_ino and original.st_mtime_ns==untouched.stat().st_mtime_ns
        print("RU03e workspace",len(expected),16,len(bad),4)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Use an unprivileged account in the lab")
    main(Path(sys.argv[1]).resolve())

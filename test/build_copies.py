"""GA01a. Read-back checks on disposable copies, without executing transferred bytes."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

from build_matrix import verify, content, TARGETS, output_name


def main(out):
    pin=content(out/"builds.json")
    obj=verify(out,pin)
    rejected=0
    with TemporaryDirectory() as td:
        root=Path(td)
        dest=root/"copied"
        shutil.copytree(out,dest)
        assert verify(dest,pin)==obj
        def reject(check=pin):
            nonlocal rejected
            try:verify(dest,check)
            except (AssertionError,ValueError):
                rejected+=1
            else:raise AssertionError("unverified file set")
        reject("0"*64)
        unknown=dest/"unexpected"
        unknown.touch()
        reject()
        unknown.unlink()
        for name in ["builds.json",*map(output_name,TARGETS)]:
            path=dest/name
            tmp=root/"set-aside"
            path.rename(tmp)
            reject()
            path.symlink_to(tmp)
            reject()
            path.unlink()
            tmp.rename(path)
            with path.open("r+b") as f:
                first=f.read(1)
                f.seek(0)
                f.write(bytes([first[0]^1]))
            reject()
            with path.open("r+b") as f:f.write(first)
        assert verify(dest,pin)==obj and verify(out,pin)==obj
        result=subprocess.run([sys.executable,Path(__file__).with_name("build_matrix.py"),dest],
                              capture_output=True,timeout=20)
        assert result.returncode and not result.stdout and verify(dest,pin)==obj
    print("GA01a copies",len(TARGETS),rejected,1,flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("use a disposable build set in the Linux lab")
    main(Path(sys.argv[1]))

"""XF06d. Exercise deterministic release orderings on real XFS RT members."""
from hashlib import shake_256
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from xfsdevices import create, require_lab, spec, trial


def main(exe,worker):
    require_lab()
    with TemporaryDirectory() as td:
        root=Path(td)
        create(root,"mixed")
        expected=shake_256(b"remove").digest(71047)
        reference=root/"expected"
        reference.write_bytes(expected)
        r,b=trial(exe,root,spec(root,None,rt="rt"))
        assert b==[expected]
        c,=r["candidates"]
        assert c["file"]["status"]=="deleted" and c["grade"]=="mapped"
        env=dict(os.environ,DRE_XFS_TEST_IMAGE=str(root/"image"),
                 DRE_RT_RELEASE=str(root/"rt"),DRE_RT_ORIGINAL=str(reference))
        p=subprocess.run([worker,"-test.run","^TestLabRTTransitions$","-test.v"],env=env,
                         capture_output=True,timeout=90)
        assert not p.returncode and b"--- PASS: TestLabRTTransitions" in p.stdout,(p.stdout[-1024:],p.stderr[-512:])
        print("XF06d 71047 bytes, kernel plus four controlled transitions, conflicting prefix and occupied member",flush=True)


if __name__=="__main__":
    main(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve())

"""IO01d. Check short read buffers on a new Linux XFS V4 image in the lab."""
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from restart import Job, compare
from xfs_v4_free_scan import FAST, FLAG, MODE, document, failed, verify
from xfs_v4_ranges import make_input
from xfsdevices import require_lab


def check(exe,prior,root):
    path,hits,original = make_input(root)
    free = next(k for k,(_,state) in hits.items() if state=="free")+205
    used = next(k for k,(_,state) in hits.items() if state=="used")+199
    specs = [(document(path),FAST,False),
             (document(path,(used,3),(free,9)),FAST+("--window",4096,"--scan-workers",3),True),
             (document(path),MODE[:-1]+(500000000,)+FLAG,False)]
    totals = []
    for i,(doc,args,partial) in enumerate(specs):
        ref = None
        for name,binary in (("before",prior),("after",exe)):
            if not binary:
                continue
            j = Job(binary,None,root/(name+str(i)),doc,args)
            p = j.plan()
            if i==2:
                s = failed(j,p)
                assert 0<s["scanned"]<s["free_scan"]["length"] and s["read_bytes"]==500000000
            else:
                j.call("run",p)
                s = verify(j,p,hits,partial=partial)
                if partial:
                    assert s["gaps"]==[dict(offset=used,length=3),dict(offset=free,length=9)]
                else:
                    assert not s.get("gaps")
            r = j.report(p)
            if name=="after":
                totals.append(s["read_bytes"])
            if ref:
                compare(r,ref)
                assert {k:v for k,v in s.items() if k!="job_id"}=={k:v for k,v in ref["summary"].items() if k!="job_id"}
            ref = r
        if i==0:
            j.call("resume",p)
            compare(j.report(p),r)
            verify(j,p,hits)
    assert digest(path.read_bytes())==original
    if prior:
        print("V4 short reads prior matched",len(specs))
    print("IO01d disk",len(specs),*totals)


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as td:
        check(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None,Path(td))

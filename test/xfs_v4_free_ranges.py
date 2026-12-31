"""FC07a.4. Compare every stored V4 free run with the file system tools."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from allocation_profile import current
from xfs_v4_ranges import free_extents, make_input
from xfsbackup import field
from xfsdevices import require_lab


def check(root,driver,exe,prior):
    path,hits,original = make_input(root)
    x = path.read_bytes()
    free = free_extents(x,path)
    sec,step = field(x,102,2),field(x,4)*field(x,84)
    broken = field(x,step+sec+16)*field(x,4)+step
    r,cost = current(exe,root,path,0,len(x),17,"v4-owners")
    if prior:
        assert current(prior,root,path,0,len(x),17,"v4-owners")== (r,cost)
        print("V4 ordered ranges same prior profile",r["profile"]["observations"],cost,flush=True)
    (root/"truth.json").write_text(json.dumps(dict(free=[dict(offset=a,length=b) for a,b in free],
            gap=broken+9,evidence=r["profile"]["evidence_sha256"])))
    subprocess.run([driver,"-test.run=^TestV4FreeRangesDisk$","-test.v"],
                   check=True,env=dict(os.environ,DRE_V4_RANGE_SAMPLE=str(root)),timeout=120)
    # Membership describes what can be searched. Historical exclusion
    # must still rule out the second payload before any delivery.
    for off,(body,state) in hits.items():
        assert any(p<=off and off+len(body)<=p+n for p,n in free)==(state!="used")
    assert digest(path.read_bytes())==original
    print("FC07a.4 labels",len(hits),"used excluded claimed searchable",flush=True)


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as td:
        check(Path(td),Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]).resolve(strict=True),
              Path(sys.argv[3]).resolve(strict=True) if len(sys.argv)>3 else None)

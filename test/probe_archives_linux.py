"""ET07k. Compare named proofs after real allocation and deletion."""
from pathlib import Path
import os
import sys

from prior_gzip_linux import make, WIDTH
from probe_formats import FORMATS, probe
from xfsdevices import require_lab


def main(exe):
    for form in ("gzip","zip"):
        before, after, orphan, body, blocks, leaves=make(form)
        for case,data in (("written",before),("deleted",after),("orphan",orphan)):
            lost=case=="orphan"
            rows,used=probe(exe,bytes(351)+data,FORMATS,[] if lost else [WIDTH],origin=351,partial=lost)
            [row]=[r for r in rows if r["block_size"]==WIDTH]
            assert not any(r["unavailable"] or r["verified_prefixes"] for r in rows if r!=row)
            if lost:
                assert row["unavailable"]>=1 and not row["verified_prefixes"]
                assert not row.get("examples")
            else:
                [match]=[part for part in row["formats"] if part["verified_prefixes"]]
                assert row["verified_prefixes"]==match["verified_prefixes"]==1
                assert match["format"]==form and match["matching_roots"]>=1
                assert row["unavailable"]==0
                assert all(e["format"]==form for e in row["examples"])
            assert used>len(data)
            print("ET07k kernel",form,case,len(blocks),len(body),row["verified_prefixes"],flush=True)


if __name__=="__main__":
    require_lab()
    assert os.environ.get("DRE_PRIVATE_MOUNT")=="1"
    main(Path(sys.argv[1]).resolve(strict=True))

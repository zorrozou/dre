"""ET07i. Linux-created multi-entry ZIP with a physically split end marker."""
from io import BytesIO
from pathlib import Path
import hashlib
import os
import sys
import zipfile

from acceptance import digest
from prior_zip import TREE, LEAVES
from prior_gzip import check
from prior_gzip_linux import make, run, WIDTH
from xfsdevices import require_lab


def main(exe):
    before, after, orphan, member, blocks, leaves = make("zip")
    assert member.rindex(b"PK\x05\x06") == (len(blocks)-1)*WIDTH-2
    with zipfile.ZipFile(BytesIO(member)) as z:
        assert z.comment == b"Verified inventory on a synthetic volume"
        assert z.namelist() == ["tables/items.xml", "evidence/raw.bin", "version.txt"]
        assert z.read(z.namelist()[0]) == b"<line>123</line>\n"*20000
        b = z.read(z.namelist()[1])
        assert len(b)>6_000_000 and b == hashlib.shake_256(b"synthetic inventory bytes").digest(len(b))
        assert z.read("version.txt") == b"version 2\n"
        expanded = sum(i.file_size for i in z.infolist())
    for name, view in (("written", before), ("deleted", after)):
        run(exe, view, TREE, member, blocks, evidence="ZIP archive")
        check(exe, view, ["--driver", "zip"], [])
        print("ET07i tree", name, len(blocks), len(member), flush=True)
    check(exe, orphan, [*TREE, "--prior-block-size", WIDTH], [])
    check(exe, orphan, ["--driver", "zip"], [])
    for base in (0,351):
        candidate = run(exe, orphan, LEAVES, member, blocks, lead=base, evidence="ZIP archive")
        pages = " ".join(p["reason"] for p in candidate["evidence"] if p["check"] == "prior extent pages")
        assert all(f"{pos}/0/{digest(orphan[pos:pos+WIDTH])}" in pages for pos in leaves)
        assert any(e["check"] == "prior leaf chains" for e in candidate["evidence"])
        print("ET07i orphan", base, len(leaves), len(blocks), len(member), flush=True)
    for pos in (leaves[0], leaves[len(leaves)//2], leaves[-1],
                blocks[0]+1, blocks[700]+3, blocks[-2]+WIDTH-1, blocks[-1]+(len(member)-1)%WIDTH):
        run(exe, orphan, LEAVES, member, blocks, lead=351, gaps=(pos,), expect=False)
    for pos in (blocks[13]+3, blocks[-1]+2):
        changed = bytearray(orphan)
        changed[pos] ^= 1
        run(exe, changed, LEAVES, member, blocks, expect=False)
    for cap, want in ((expanded-1,[]),(expanded,[member])):
        check(exe,orphan,[*LEAVES,"--prior-block-size",WIDTH,"--max-expanded",cap],want)
    print("ET07i controls", 7, 2, 2, flush=True)


if __name__ == "__main__":
    require_lab()
    assert os.environ.get("DRE_PRIVATE_MOUNT") == "1"
    main(Path(sys.argv[1]).resolve(strict=True))

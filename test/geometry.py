"""Compare independently enumerated backup headers on disposable media."""
from pathlib import Path
import hashlib
import json
import os
import subprocess
from tempfile import TemporaryDirectory

from ext4 import tool


def image(root, name, mib):
    p=root/name
    with p.open("xb") as f:
        f.truncate(mib<<20)
    return p


def record(items, kind, p, regions):
    p.chmod(0o400)
    rows,hashes=[],[]
    with p.open("rb") as f:
        for slot,offset,length in regions:
            f.seek(offset)
            page=f.read(length)
            assert len(page)==length
            hashes.append(hashlib.sha256(page).hexdigest())
            rows.append(dict(Slot=slot, Offset=offset, Length=length))
    assert len(rows)>=2
    items.append(dict(Kind=kind, Path=str(p), Size=p.stat().st_size, Slots=rows, Hashes=hashes))


def run(root):
    items=[]
    for b in (1024,2048,4096):
        p=image(root,"ext-"+str(b),48)
        tool("mkfs.ext4","-q","-F","-g","1024","-b",b,"-O","metadata_csum,^sparse_super2",p)
        groups=[]
        for line in tool("dumpe2fs","-g",p).decode().splitlines():
            if not line[:1].isdigit():
                continue
            group,_,sb=map(int,line.split(":")[:3])
            if sb>=0:
                groups.append((group,1024 if group==0 else sb*b,1024))
        record(items,"ext4",p,groups)
    for b,s,n in ((1024,512,5),(4096,512,4),(4096,4096,4)):
        p=image(root,"xfs-"+str(b)+"-"+str(s),387)
        tool("mkfs.xfs","-q","-f","-d","agcount="+str(n),"-b","size="+str(b),"-s","size="+str(s),p)
        header=tool("xfs_db","-r","-c","sb 0","-c","p agcount agblocks blocksize sectsize",p)
        info={row.split()[0]:int(row.split()[-1]) for row in header.decode().splitlines() if " = " in row}
        assert (n,b,s)==(info["agcount"],info["blocksize"],info["sectsize"])
        record(items,"xfs",p,[(i,i*b*info["agblocks"],s) for i in range(n)])
    for alg in ("crc32c","sha256"):
        p=image(root,"btrfs-"+alg,192)
        tool("mkfs.btrfs","-q","-f","--csum",alg,p)
        record(items,"btrfs",p,[(0,64<<10,4096),(1,64<<20,4096)])
    for sector in (512,4096):
        p=image(root,"exfat-"+str(sector),64)
        tool("mkfs.exfat","-s",sector,p)
        record(items,"exfat",p,[(0,0,12*sector),(1,12*sector,12*sector)])
    manifest=root/"manifest.json"
    manifest.write_text(json.dumps(items))
    p=subprocess.run(["go","test","-v","-count=1","-run","^TestFormattedGeometry$","./examples/geometry"],
                     env=dict(os.environ,DRE_GEOMETRY=str(manifest)),timeout=120,text=True,stdout=subprocess.PIPE)
    if p.returncode or "PASS: TestFormattedGeometry" not in p.stdout:
        print(p.stdout)
        raise AssertionError("metadata proof failed")
    counts={k:sum(len(x["Slots"]) for x in items if x["Kind"]==k) for k in ("ext4","xfs","btrfs","exfat")}
    print("FS08d",len(items),"volumes",sum(counts.values()),"copies",counts,"each primary intact, one-byte gap, damaged and conflicting with valid checksum")


if __name__=="__main__":
    assert __debug__ and os.geteuid()!=0 and os.environ.get("DRE_REMOTE_LAB")=="1"
    with TemporaryDirectory() as tmp:
        run(Path(tmp))

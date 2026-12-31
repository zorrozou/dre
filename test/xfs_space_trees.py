"""FC07a.11. Cross-check both free-space trees on XFS V5."""
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from ext4 import kernel_image
from file_free_scan import document, verify_file_scan
from xfs_free_scan import FAST, encoded, spaces
from xfsdevices import CURRENT_XFS, require_lab, write_at
from xfsrefcount import headers, read_at, reseal
from restart import Job

TAG = "FC07a.11"


def check(exe,prior,root):
    path = root/"disk"
    maps = {}
    path.write_bytes(kernel_image("xfs-groups-ranges-small",maps))
    assert maps["sparse"][1]==12000
    total,places,stride = spaces(path)
    unit,sec,per,_,_,_ = headers(path)
    assert unit==1024 and sec==512 and stride==unit*per
    heads = [read_at(path,g*stride+sec,sec) for g in range(5)]
    target = next(i for i,h in enumerate(heads) if struct.unpack_from(">I",h,28)[0]>=3)
    head = heads[target]
    heights = struct.unpack_from(">II",head,28)
    assert heights==(3,3)
    removed = struct.unpack_from(">I",head,52)[0]*unit
    other = places[(target+1)%5]
    hits = {}
    for i,pos in enumerate((places[target],other)):
        body = encoded(7+i)
        assert not any(read_at(path,pos,len(body)))
        write_at(path,pos,body)
        hits[pos]=(body,"free")

    def run(key,program,*,skip=False,gaps=(),repeat=False):
        j = Job(program,None,root/key,document(path,*gaps),FAST)
        p = j.plan()
        version = "65" if program==prior else CURRENT_XFS
        assert p["filesystems"]==[dict(name="xfs",version=version)]
        visible = {other:hits[other]} if skip else hits
        first = None
        for action in (("run","resume") if repeat else ("run",)):
            j.call(action,p)
            s = verify_file_scan(j,p,visible,[],partial=skip)
            z = s["free_scan"]
            assert z["free_bytes"]==total-(removed if skip else 0)
            assert z["unknown_bytes"]==(stride if skip else 0)
            assert s["delivered"]==len(visible)
            if first is None:
                first = s
            assert z==first["free_scan"]
        return first

    full = run("complete",exe,repeat=True)
    z = full["free_scan"]
    assert z["free_runs"]>=12000
    print(TAG,"disk",maps["sparse"][1],*heights,full["delivered"])
    assert full["written"]==232
    print("XFS V5 tree totals",z["free_runs"],total,z["map_read_bytes"],full["read_bytes"])
    if prior:
        before = run("before",prior)
        assert z["map_read_bytes"]>before["free_scan"]["map_read_bytes"]
        assert z["free_bytes"]==before["free_scan"]["free_bytes"]
        assert full["read_bytes"]>before["read_bytes"]
        print("XFS V5 tree prior",before["free_scan"]["map_read_bytes"],before["read_bytes"])

    # Follow the count tree using its fixed on-disk key array.
    block = struct.unpack_from(">I",head,20)[0]
    pages = []
    for level in (2,1,0):
        at = target*stride+block*unit
        page = read_at(path,at,unit)
        assert page[:4]==b"AB3C" and struct.unpack_from(">H",page,4)[0]==level
        pages.append((at,page))
        if level:
            block = struct.unpack_from(">I",page,56+8*((unit-56)//12))[0]
    for i,(at,_) in enumerate(pages):
        run("gap-"+str(i),exe,skip=True,gaps=((at+57,1),))
    print(TAG,"missing",len(pages),1)

    # Shift one interior single-block extent, leaving every length,
    # ordering, sum, longest extent and CRC internally consistent.
    at,leaf = pages[-1]
    offset = 56+8*3
    left,n0,here,n1,right,n2 = struct.unpack_from(">IIIIII",leaf,offset-8)
    assert n0==n1==n2==1 and left<here<here+1<right
    changed = bytearray(leaf)
    struct.pack_into(">I",changed,offset,here+1)
    reseal(changed)
    try:
        write_at(path,at,changed)
        broken = run("different",exe,skip=True,repeat=True)
        if prior:
            earlier = run("prior-different",prior)
            print("XFS V5 tree disagreement",earlier["delivered"],broken["delivered"])
        print(TAG,"different",broken["free_scan"]["unknown_bytes"]//stride,broken["delivered"])
    finally:
        write_at(path,at,leaf)
    restored = run("restored",exe)
    assert restored["free_scan"]==z


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    previous = Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    with TemporaryDirectory() as tmp:
        check(exe,previous,Path(tmp))

"""FC07a.12. XFS logical zero runs with original data on both sides."""
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from ext4 import kernel_image
from file_free_scan import document, verify_file_scan
from freecarves import capture
from restart import Job, snapshot
from xfs_free_scan import FAST, FULL, encoded, spaces
from xfsdevices import CURRENT_XFS, require_lab, write_at
from xfsrefcount import read_at

TAG = "FC07a.12"
COUNT, UNIT = 37000, 1024


def check(exe,prior,worker,root):
    path = root/"disk"
    maps = {}
    path.write_bytes(kernel_image("xfs-groups-zeros-small",maps))
    assert maps["sparse"][1]==COUNT
    total,places,stride = spaces(path)
    output = capture(["xfs_db","-r","-c","freesp -d",path])
    free = {int(g)*stride+int(b)*UNIT for g,b,n in re.findall(r"^ *(\d+) +(\d+) +(\d+) *$",output,re.M) if int(n)==1}
    old = {}
    for loc,pos,size in maps["initial"]:
        assert loc==len(old)*UNIT and size%UNIT==0
        for j in range(size//UNIT):
            old[loc//UNIT+j] = pos+j*UNIT
    assert len(old)==2*COUNT+2
    first,last = old[0],old[2*COUNT]
    assert read_at(path,first,UNIT)==b"Q"*UNIT and read_at(path,last,UNIT)==b"G"*UNIT
    mid = next(k for k in range(33001,40001,2) if old[k] in free)
    hit = old[mid]
    unwritten = old[mid-1]
    body = encoded(9)
    assert unwritten not in free and not any(read_at(path,hit,len(body))) and not any(read_at(path,unwritten,len(body)))
    write_at(path,hit,body)
    write_at(path,unwritten,body)
    wanted = b"Q"*UNIT+bytes((2*COUNT-1)*UNIT)+b"G"*UNIT+bytes(UNIT)
    if prior:
        j = Job(prior,None,root/"prior",document(path),FAST)
        p = j.plan()
        j.call("run",p,fail=True)
        s = j.report(p)["summary"]
        assert p["filesystems"]==[dict(name="xfs",version="66")]
        assert s["status"]=="budget_exhausted" and s["stop_phase"]=="filesystem"
        assert s["candidates"]==1 and s["delivered"]==s["written"]==0 and not snapshot(j.out)
        cli(exe,"run","--plan",j.root/(p["id"]+".json"),"--approve",p["id"],fail=True)
        assert not snapshot(j.out)
        print("XFS zeroes prior",s["candidates"],s["delivered"],s["stop_phase"])

    def verify(j,p,live,ordinary=False):
        hits = {hit:(body,"free")}
        if ordinary:
            hits[unwritten]=(body,"used")
        s = verify_file_scan(j,p,hits,[wanted] if live else [],ordinary=ordinary)
        assert p["filesystems"]==[dict(name="xfs",version=CURRENT_XFS)]
        if not ordinary:
            assert s["free_scan"]["free_bytes"]==total and not s["free_scan"]["unknown_bytes"]
        if live:
            f, = [c["file"] for c in j.report(p)["candidates"] if c.get("file")]
            assert int(f["key"]["object"])==maps["sparse"][0] and f["size"]==len(wanted)
            l,z,r,t = f["runs"]
            assert l["state"]==r["state"]=="data" and l["physical"]==first and r["physical"]==last
            assert z==dict(offset=UNIT,length=(2*COUNT-1)*UNIT,state="known_zero",
                           reason="logical zeroes from 37888000 sparse bytes, 37886976 unwritten bytes")
            assert t==dict(offset=(2*COUNT+1)*UNIT,length=UNIT,state="known_zero",reason="unwritten extent")
        return s

    for key,opts in (("bounded",FAST),("full",FAST+("--include-live",)),
                     ("ordinary",FULL+("--include-live",))):
        j = Job(exe,worker,root/key,document(path),opts)
        p = j.plan()
        j.call("run",p)
        s = verify(j,p,key!="bounded",key=="ordinary")
        print(TAG,key,s["delivered"],s["written"],s["withheld"])
        if key=="full":
            baseline = j.report(p)
    stages = ("filesystem-batch","validated","published","done")
    for stage in stages:
        j = Job(exe,worker,root/stage,document(path),FAST+("--include-live",))
        p = j.plan()
        j.stop(p,stage)
        prev = None
        for _ in range(2):
            j.call("resume",p)
            s = verify(j,p,True)
            assert s["free_scan"]==baseline["summary"]["free_scan"]
            r = j.report(p)
            now = r["candidates"],r["receipts"],snapshot(j.out)
            assert prev is None or now==prev
            prev = now
    assert read_at(path,hit,len(body))==read_at(path,unwritten,len(body))==body
    print(TAG,"resume",len(stages),2,len(wanted),digest(wanted)[:12])


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    previous = Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    with TemporaryDirectory() as tmp:
        check(exe,previous,worker,Path(tmp))

"""A private ext4 volume and its own active external JBD2 member."""
from pathlib import Path
import json
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from extjournal import LOG, SIZE, be, job, manifest, change, change_jbd
from extmeta import u32
from xfsdevices import require_lab

LIST = ("--method","replay-points","--list-only")


def pair(bs, prefix="pending-"):
    require_lab()
    script = Path(__file__).with_name("create-extlog.sh")
    p = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                        "/bin/bash", "-s", "--", prefix+str(bs)],
                       input=script.read_bytes(), capture_output=True, timeout=90)
    assert p.returncode == 0 and len(p.stdout) == 2*(SIZE+LOG), p.stderr[-300:]
    before, prior = p.stdout[:SIZE], p.stdout[SIZE:SIZE+LOG]
    after, journal = p.stdout[SIZE+LOG:2*SIZE+LOG], p.stdout[2*SIZE+LOG:]
    return before, prior, after, journal


def frames(log, bs):
    # Only the freshly created, unwrapped kernel fixture. Walk payloads
    # consecutively and derive boundaries without consulting a DRE report.
    header = 2 if bs == 1024 else 1
    off = header*bs
    first = be(log, off+20)
    assert first == header+1 == be(log, off+28)
    seq = be(log, off+24)
    n = pos = first
    changes = writes = 0
    commits = []
    while be(log, pos*bs) == 0xc03b3998:
        p = pos*bs
        assert be(log, p+8) == seq
        kind = be(log, p+4)
        if kind == 1:
            q = p+12
            while True:
                assert q+16 <= p+bs-4
                flags = be(log, q+4)
                pos += 1
                writes += 1
                if flags & 8:
                    break
                q += 16 if flags & 2 else 32
        elif kind == 5:
            changes += (be(log, p+12)-16)//(8 if be(log, off+40)&2 else 4)
        else:
            assert kind == 2
            commits.append(dict(sequence=str(seq), start=n, commit=pos,
                                blocks=pos-n+1, writes=writes, revocations=changes))
            seq += 1
            n = pos+1
            writes = changes = 0
        pos += 1
    assert pos == n and commits and commits[0]["writes"] > 0
    return dict(bits=32, first=commits[0]["sequence"], last=commits[-1]["sequence"],
                count=len(commits), ring_start=first, ring_end=LOG//bs, head=pos,
                recent=commits[::-1])


def rotate(y, bs, w):
    first, end = w["ring_start"], w["ring_end"]
    # Shift by three so a descriptor and its tagged data cross the end.
    pos = end-3
    log = y[:first*bs]+y[(first+3)*bs:]+y[first*bs:(first+3)*bs]
    h = (first-1)*bs
    log = change_jbd(change_jbd(log,h,28,pos), h,88,pos)
    moved = lambda p: first + (p-first-3) % (end-first)
    detail = [dict(it, start=moved(it["start"]), commit=moved(it["commit"]))
              for it in w["recent"]]
    return log, dict(w, head=moved(w["head"]), recent=detail)


def window(exe, x, y, want, **kw):
    r, bodies = job(exe,x,y,*LIST,**kw)
    fs, = r["filesystems"]
    assert not bodies and not r.get("candidates") and not r.get("receipts")
    assert not r["summary"].get("index_id") and fs["objects"] == 0
    if want is None:
        assert fs["status"] == "partial" and not fs.get("replay_window"), fs
        assert any(x["check"] == "ext4 replay points" for x in fs["issues"])
        return fs["issues"][0]["reason"]
    assert fs["status"] == "completed" and fs["replay_window"] == want, (fs,want)


def conflicts(x, z, y, bs, w):
    gdt = (1+int(bs == 1024))*bs
    table = u32(x,gdt+8)*bs
    block = u32(x,gdt)*bs
    sb = (w["ring_start"]-1)*bs
    commit = w["recent"][0]["commit"]*bs
    assert x[gdt:gdt+bs] != z[gdt:gdt+bs]
    assert x[block:block+bs] != z[block:block+bs]
    # Two real pages, each independently present and checksummed, but
    # from incompatible committed states of the exact same filesystem.
    split = x[:gdt]+z[gdt:gdt+bs]+x[gdt+bs:]
    split2 = x[:block]+z[block:block+bs]+x[block+bs:]
    return [
        ("mixed descriptor",split,y,{}),("mixed allocation",split2,y,{}),
        ("wrong header",x,change(y,2044),{}),
        ("owner",x,change_jbd(y,sb,256),{}),
        ("users",x,change_jbd(y,sb,64,2),{}),
        ("journal",x,change_jbd(y,sb,48),{}),
        ("geometry",x,change_jbd(y,sb,20,1),{}),
        ("start",x,change_jbd(y,sb,28,1),{}),
        ("head",x,change_jbd(y,sb,88,1),{}),
        ("clean",x,change_jbd(y,sb,28,0),{}),
        ("fast",x,change_jbd(y,sb,40,50),{}),
        ("commit",x,change(y,commit+16),{}),
        ("checksums",x,change(y,sb+252),{}),
        ("missing",x,None,dict(missing=True)),
        ("absent",x,None,{}),
        ("short",x,y[:-1],{}),
        ("device",x,y,dict(log_gap=1031)),
        ("super",x,y,dict(log_gap=sb+7)),
        ("chain",x,y,dict(log_gap=commit+27)),
        ("ring",x,y,dict(log_gap=len(y)-1)),
        ("checkpoint",x,y,dict(data_gap=block+13)),
        ("changed table",change(x,table+bs+3),y,{}) if bs==4096 else
        ("changed allocation",change(x,block+3),y,{})
    ]


def plans(exe, old, x, y):
    with TemporaryDirectory() as name:
        root = Path(name).resolve()
        spec = manifest(root,x,y)
        work, out, path = root/"work",root/"out",root/"storage"
        work.mkdir()
        out.mkdir()
        path.write_text(json.dumps(spec))
        args = ["plan","--storage",path,"--work",work,"--output",out,"--driver","ext4"]
        if old:
            cli(old,*args,*LIST,fail=True)
        for method in ("fast-commit","replay-orphan"):
            cli(exe,*args,"--method",method,fail=True)
        spec["attachments"][0]["role"] = spec["members"][1]["role"] = "metadata"
        path.write_text(json.dumps(spec))
        cli(exe,*args,*LIST,fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())


def main(exe, old=None):
    for bs in (1024,2048,4096):
        x, prior, z, y = pair(bs)
        w = frames(y, bs)
        assert w["count"] >= 4
        window(exe,x,prior,frames(prior,bs))
        window(exe,x,y,w)
        window(exe,z,y,w)
        moved, expected = rotate(y,bs,w)
        window(exe,z,moved,expected,sliced=True)
        plans(exe,old,x,y)
        print("ET05c catalogs",bs,"4 checked 3 invalid plans")
        if bs!=4096:
            continue
        failures = conflicts(x,z,y,bs,w)
        for key,a,b,kw in failures:
            why = window(exe,a,b,None,**kw)
            if key.startswith("mixed "):
                assert "no common external metadata checkpoint" in why, (key,why)
        other = pair(bs)[3]
        assert "UUID" in window(exe,z,other,None)
        print("ET05c withheld",len(failures)+1,"including 2 inconsistent checkpoints")


if __name__ == "__main__":
    main(*sys.argv[1:])

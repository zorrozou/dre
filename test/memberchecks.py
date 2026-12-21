"""Independent member checks run before an FS scanner or an index is used."""
import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile

from acceptance import cli, record, run_job
from allocation import checked
from ext4 import tool
from indexed import deny
from partitions import MIB, make_table
from selectfiles import Job
from storage import storage_job, striped


def sig(b):
    return hashlib.sha256(b).hexdigest()


def flags(name,b):
    return "--member-sha256",name+"="+sig(b)


def verify(r,expected):
    assert r["verified_members"]==[dict(id=key,bytes=len(b),sha256=sig(b))
                                   for key,b in expected.items()]


def image(root):
    path = root/"partition"
    with path.open("xb") as f:
        f.truncate(32*MIB)
    tool("mkfs.ext4","-q","-F","-b","4096",path)
    body = record()
    source = root/"sample"
    source.write_bytes(body)
    tool("debugfs","-w","-f","-",path,data=f"write {source} /lost\nrm /lost\n".encode())
    return path.read_bytes(),body


def gpt(exe,raw,body):
    disk,_ = make_table(512,"gpt","start=2048,size=65536,type=linux\n",40*MIB)
    disk[MIB:33*MIB] = raw
    opts = ("--partition",1)
    pin = flags("data",raw)
    with tempfile.TemporaryDirectory() as tmp:
        j = Job(exe,Path(tmp),"ext4",bytes(disk))
        plain,bb = j.run(*opts)
        bound,after = j.run(*opts,*pin)
        verify(bound,{"data":raw})
        assert bb==after==[body]
        assert plain["summary"]["read_bytes"]==bound["summary"]["read_bytes"]
        assert "verified_members" not in plain
        deny(j,*opts,*flags("data",disk))
        deny(j,"--partition",7,*pin)
        j.plan("--layout",*pin,fail=True)
        j.plan("--find-volumes",*pin,fail=True)
        for x in ("fast="+sig(raw),"data=",sig(raw),"data="+"ff"*31,"DATA="+sig(raw),"data="+"fg"*32):
            j.plan("--member-sha256",x,fail=True)
        j.plan(*pin,*pin,fail=True)
        bad = j.plan(*opts,*pin)
        bad["request"]["member_sha256"][0]["sha256"] = sig(disk)
        path = j.root/"replaced.json"
        path.write_text(json.dumps(bad))
        cli(exe,"resume","--plan",path,"--approve",bad["id"],fail=True)
        assert not list((j.out/("job-"+bound["summary"]["job_id"])).glob("*.part"))
        assert cli(exe,"query","--work",j.work,"--job",bad["id"])["verified_members"]==bound["verified_members"]
        upper = ("--member-sha256","data="+sig(raw).upper())
        assert j.plan(*opts,*upper)==j.plan(*opts,*pin)
        quick,_ = j.run(*opts,"--list-only")
        preview,_ = j.run(*opts,"--list-only",*pin)
        verify(preview,{"data":raw})
        assert preview["summary"]["read_bytes"]-quick["summary"]["read_bytes"]==len(raw)
        assert preview["candidates"]==quick["candidates"]
        inventory,_ = j.run(*opts,"--list-only","--save-index",*pin)
        key = inventory["summary"]["index_id"]
        using,result = j.run(*opts,*pin,"--from-index",key)
        assert result==[body] and using["summary"]["reused_index"]==key
        verify(using,{"data":raw})
        deny(j,*opts,"--from-index",key)
        deny(j,*opts,"--from-index",key,*flags("data",disk))
        print("FS04 GPT selected 32 MiB, full disk rejected, full read delta 0, listing delta",
              len(raw),"index check and scope passed",flush=True)


def linear(exe,raw,body):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        doc = striped(root,raw,4096,2)
        r,b = storage_job(exe,root,doc,["--driver","ext4",*flags("data",raw)])
        assert b==[body]
        verify(r,{"data":raw})
        print("FS04 striped and GPT views share the logical digest",flush=True)


def region(exe,raw):
    front = b"guard"*419
    tail = b"other data"*885
    args = ("--read",f"{len(front)}:{len(raw)}")
    source = front+raw+tail
    pin = flags("data",raw)
    with tempfile.TemporaryDirectory() as tmp:
        j = Job(exe,Path(tmp),"ext4",source)
        deny(j,*args,*flags("data",source))
        off = len(front)+700
        deny(j,*args,*pin,"--gap",f"{off}:13")
        deny(j,*args,*flags("data",raw[:700]+raw[713:]),"--gap",f"{off}:13")
        deny(j,*args,*pin,"--max-read",len(raw)-1)
    base = None
    for extra in ((),pin):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            s,_,_ = run_job(exe,root,source,["--driver","ext4",*args,"--inspect-allocation","4096:4096",*extra])
            r = cli(exe,"query","--work",root/"work","--job",s["job_id"])
            a = checked(r,"ext4",4096,4096)
            if base is None:
                base = s["read_bytes"],a
            else:
                verify(r,{"data":raw})
                assert base[1]==a and s["read_bytes"]-base[0]==len(raw)
    print("FS04 nonzero origin, short budget, 13-byte gap, concatenated survivors rejected, allocation delta",len(raw),flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("designated lab only")
    binary = Path(sys.argv[1]).resolve()
    with tempfile.TemporaryDirectory() as tmp:
        raw,body = image(Path(tmp))
    gpt(binary,raw,body)
    linear(binary,raw,body)
    region(binary,raw)

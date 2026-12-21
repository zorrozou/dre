"""Fresh XFS log and data members, unprivileged recovery after unmount."""
import hashlib
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

from acceptance import cli
from extmeta import crc
from storage import MIB, storage_job

LOG = 128*MIB
SIZE = 1024*MIB


def originals(mode):
    name,n,step = ("rt",40,13001) if mode in ("rt","both") else ("d",50,2003)
    return {f"{name}/f{i}": hashlib.shake_256(f"{name}/f{i}".encode()).digest(step*i)
            for i in range(1,n+1)}


def require_lab():
    if (not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1"
            or os.getenv("DRE_PRIVATE_MOUNT")!="1"):
        raise SystemExit("Use an unprivileged user on the designated lab")


def create(root, mode):
    require_lab()
    assert mode in ("log","clean","rt","both")
    script = Path(__file__).with_name("create-xfs-members.sh")
    parts = [("image",SIZE)]
    if mode != "rt":
        parts.append(("log",LOG))
    if mode in ("rt","both"):
        parts.append(("rt",SIZE))
    with tempfile.TemporaryFile() as f:
        p = subprocess.run(["sudo","-n","unshare","--mount","--propagation","private",
                            "/bin/bash","-s","--",mode],input=script.read_bytes(),
                           stdout=f,stderr=subprocess.PIPE,timeout=120)
        assert p.returncode==0,p.stderr[-500:]
        assert f.tell()==sum(n for _,n in parts)
        f.seek(0)
        for name,n in parts:
            path = root/name
            with path.open("xb") as dst:
                subprocess.run(["dd","bs=1M",f"count={n//MIB}","conv=sparse","status=none"],
                               stdin=f,stdout=dst,check=True,timeout=60)
            assert path.stat().st_size==n
            path.chmod(0o400)


def spec(root, log="log", missing=False):
    doc = dict(members=[dict(id="main",path=str(root/"image"))],views=[],target="main")
    if log:
        member = dict(id="journal",role="xfs-log")
        if missing:
            member.update(missing_bytes=LOG)
        else:
            member.update(path=str(root/log))
        doc["members"].append(member)
        doc["attachments"] = [dict(id="wal",view="journal",role="xfs-log")]
    return doc


def trial(exe, root, doc, *args):
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        return storage_job(exe,Path(tmp),doc,["--driver","xfs",*args])


def listing(exe,root,doc,*args,invalid=False):
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        work = Path(tmp)
        path = root/"plan.json"
        path.write_text(json.dumps(doc))
        p = cli(exe,"plan","--storage",path,"--work",work,"--list-only","--driver","xfs",*args,fail=invalid)
        if invalid:
            assert not list(work.iterdir())
            return
        path.write_text(json.dumps(p))
        s = cli(exe,"run","--plan",path,"--approve",p["id"])
        assert s["list_only"] and not s["delivered"] and not s["written"]
        return cli(exe,"query","--job",p["id"],"--work",work)


def validate(report, bodies, mode, *, paths=True):
    files = originals(mode)
    assert sorted(bodies)==sorted(files.values()), (len(bodies),str(report["filesystems"])[:470])
    assert len(report["receipts"])==len(report["candidates"])==len(files)
    reverse = {b:name for name,b in files.items()}
    labels = {r["candidate_id"]:reverse[b] for r,b in zip(report["receipts"],bodies,strict=True)}
    for c in report["candidates"]:
        row = c["file"]
        assert row["status"]=="deleted" and c["grade"]=="mapped"
        assert row["key"]["snapshot"].startswith("xlog-")
        if mode!="rt":
            assert any(v["check"]=="external XFS log" and v["result"]=="bound"
                       and "member wal" in v["reason"] for v in c["evidence"])
        if mode=="log":
            assert any(v["result"]=="pending retirement" for v in c["evidence"])
        if paths:
            l, = row["links"]
            assert l["path"]==labels[c["id"]] and l["visibility"]=="deleted" and not l["proven"],l
    print("XF06",mode,"verified",len(files),"objects",sum(map(len,bodies)),"bytes",
          sum(bool(x["file"].get("links")) for x in report["candidates"]),"names",flush=True)


def headers(log):
    with log.open("rb") as f:
        while True:
            pos = f.tell()
            b = f.read(512)
            if len(b)<512 or b[:4]!=bytes.fromhex("feedbabe") or b[4:8]==bytes(4):
                return
            n = int.from_bytes(b[12:16],"big")
            assert n>0 and n<=32768
            yield pos,b+f.read(n)


def write_at(path, at, body):
    path.chmod(0o600)
    with path.open("r+b") as f:
        f.seek(at)
        f.write(body)
    path.chmod(0o400)


def seal_xlog(record):
    sizes = [size for size in (324,328)
             if crc(record[:32]+bytes(4)+record[36:size]+record[512:])^0xffffffff==
             int.from_bytes(record[32:36],"little")]
    size, = sizes
    def renewed(data):
        data[32:36] = bytes(4)
        struct.pack_into("<I",data,32,crc(data[:size]+data[512:])^0xffffffff)
    return renewed


def log_faults(exe,root):
    def deny(doc,reason):
        r = listing(exe,root,doc)
        assert not r.get("candidates") and reason in str(r["filesystems"]),str(r["filesystems"])[:490]
    for doc in (spec(root,None),spec(root,missing=True)):
        deny(doc,"unavailable")
    short = root/"short"
    short.write_bytes(bytes(4096))
    deny(spec(root,"short"),"truncated")
    for ident,role in [("wal","data"),("data","xfs-log"),("wal","ext4-journal")]:
        doc = spec(root)
        doc["attachments"][0].update(id=ident,role=role)
        listing(exe,root,doc,invalid=True)
    doc = spec(root)
    doc["members"].append(dict(id="two",missing_bytes=LOG))
    doc["attachments"].append(dict(id="two",role="xfs-log",view="two"))
    listing(exe,root,doc,invalid=True)
    log = root/"log"
    chain = list(headers(log))
    pos,head = chain[-1]
    refresh = seal_xlog(head)
    assert len(chain)>=3 and pos>1024
    doc = spec(root)
    doc["members"][1]["gaps"]=[dict(offset=pos+513,length=1)]
    deny(doc,"unreadable")
    doc = spec(root)
    for label,offset,why in [("uuid",304,"UUID mismatch"),("crc",700,"corrupt transaction"),
                             ("sector",23,"sector or cycle"),("tail",31,"active log tail"),
                             ("previous",39,"predecessor")]:
        changed = bytearray(head)
        changed[offset] ^= 1
        if label in ("previous","tail"):
            refresh(changed)
        write_at(log,pos,changed)
        deny(doc,why)
        write_at(log,pos,head)
    r = listing(exe,root,doc,"--directory","d")
    assert not any(c["disposition"]=="listed" for c in (r["candidates"] or []))
    print("XF06 external log missing, truncated, gap, conflicting roles, wrong UUID, CRC, sector, tail, predecessor and path grants",flush=True)


def main(exe):
    for mode in ("log","clean"):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            create(root,mode)
            r,b = trial(exe,root,spec(root))
            validate(r,b,mode,paths=mode=="log")
            assert all(z.get("source_id")=="main" for c in r["candidates"] for z in c["content"])
            if mode=="log":
                log_faults(exe,root)
                assert "no log replay" in str(r["candidates"])
            else:
                assert r["summary"]["status"]=="completed"


if __name__=="__main__":
    require_lab()
    main(Path(sys.argv[1]).resolve())

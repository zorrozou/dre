"""OS01d. Run without privilege in the private synthetic loop namespace."""
import gzip
import json
import os
from pathlib import Path
import sys
import zlib
from tempfile import TemporaryDirectory

from acceptance import cli,digest

M=1<<20
OFFSET=M+16385
TEXT=b"dre authorized block fixture"
DEV="--device"


def fixture(exe,d,sector,kind,mode,root):
    assert os.getuid()!=0 and d.parent==Path("/dev/shm") and d.name.startswith("dre-read-")
    assert "linux-block" in cli(exe,"capabilities")["sources"]
    work,out,path=root/"work",root/"out",root/"request"
    work.mkdir()
    out.mkdir()
    disk,part=d/"disk",d/"part"
    scope=("--work",work,"--output",out,"--driver","gzip")

    def deny(*args):
        cli(exe,"plan",*args,fail=True)
        assert not any(work.iterdir()) and not any(out.iterdir())

    if kind=="rw":
        for node in disk,part:
            deny(DEV,node,*scope)
        print("OS01d writable",sector,2)
        return
    assert kind=="ro"
    if mode=="unreadable":
        for node in disk,part:
            p=cli(exe,"plan",DEV,node,*scope)
            path.write_text(json.dumps(p))
            cli(exe,"run","--plan",path,"--approve",p["id"],fail=True)
            assert not any(work.iterdir()) and not any(out.iterdir())
        print("OS01d permission",sector,2)
        return

    for extra in [
        ("--source",disk),(DEV,d/"whole"),(DEV,d/"link"),(DEV,"/dev/null"),
        (DEV,disk,DEV,part),(DEV,disk,"--source",d/"whole"),(DEV,disk,"--storage",""),
        (DEV,disk,"--partition",1,"--sector-size",512 if sector==4096 else 4096),
        (DEV,part,"--read",f"{16*M-4}:5"),
    ]:
        deny(*scope,*extra)
    for args in [
        ("--work",d/"shared","--output",out),("--work",work,"--output",d/"alias"),
        ("--work",d/"alias","--report-only"),
    ]:
        deny(DEV,disk,"--driver","gzip",*args)
    with (d/"whole").open("rb") as src:
        src.seek(OFFSET)
        buf=src.read(256)
    stream=zlib.decompressobj(31)
    assert stream.decompress(buf)==TEXT and stream.eof
    expected=buf[:len(buf)-len(stream.unused_data)]
    assert gzip.decompress(expected)==TEXT
    from blockmembers import members
    members(exe,d,sector,expected)
    for node,opts in [
        (disk,("--read",f"{OFFSET-3}:511")),
        (part,("--read",f"{OFFSET-M-3}:511")),
        (disk,("--partition",1)),
    ]:
        p=cli(exe,"plan",DEV,node,*scope,*opts)
        assert p["request"]["device"] and p["request"]["source"]==str(node)
        assert p["view"]["kind"]=="block" and "+linux-block/1" in p["algorithm"]
        assert p["origin"]["size"]==(16 if node==part else 32)*M
        block=p["origin"]["block"]
        assert block["read_only"] and block["start"]==(M if node==part else 0)
        assert block["logical"]==sector and len(block["session"])==len(p["placement"])==64
        if opts[0]=="--partition":
            assert p["request"]["sector_size"]==sector
        job=p["id"]
        ref=("--work",work,"--job",job)
        auth=("--plan",path,"--approve",job)
        def untouched():
            assert not (work/("job-"+job)).exists() and not (out/("job-"+job)).exists()
        for kind2 in ("device","number","placement","view"):
            bad=json.loads(json.dumps(p))
            if kind2=="device":
                del bad["request"]["device"]
            elif kind2=="number":
                bad["origin"]["block"]["sequence"]+=1
            elif kind2=="placement":
                bad["placement"]="0"*64
            else:
                bad["view"]["kind"]="file"
            path.write_text(json.dumps(bad))
            cli(exe,"run",*auth,fail=True)
            untouched()
        path.write_text(json.dumps(p))
        cli(exe,"run","--plan",path,"--approve","1"*64,fail=True)
        held=os.open(node,os.O_RDONLY|os.O_EXCL)
        try:
            cli(exe,"run",*auth,fail=True)
            untouched()
        finally:
            os.close(held)
        summary=cli(exe,"run",*auth)
        r=cli(exe,"query",*ref)
        assert summary["delivered"]==1 and summary["unscanned"]==0,summary
        receipt,=r["receipts"]
        file=out/("job-"+job)/receipt["file"]
        assert receipt["verified"] and receipt["sha256"]==digest(expected)
        assert file.read_bytes()==expected
        inode=file.stat().st_ino
        cli(exe,"resume",*auth)
        assert cli(exe,"query",*ref)["receipts"]==r["receipts"] and file.stat().st_ino==inode
        held=os.open(node,os.O_RDONLY|os.O_EXCL)
        try:
            snap=cli(exe,"query",*ref,"--stats")["snapshot"]
            check=cli(exe,"verify",*auth,"--snapshot",snap)
            assert check["all_verified"] and check["matched_bytes"]==len(expected)
            cli(exe,"resume",*auth,fail=True)
        finally:
            os.close(held)
    print("OS01d cli",sector,"3 results, 3 resumes, 3 offline, 33 denials",len(expected))


if __name__=="__main__":
    exe,lab,sector,kind,mode=sys.argv[1:]
    with TemporaryDirectory(dir="/dev/shm") as tmp:
        fixture(exe,Path(lab),int(sector),kind,mode,Path(tmp))

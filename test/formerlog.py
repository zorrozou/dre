"""Real inline data from a previous ext4 on a freshly formatted member."""
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import uuid

from acceptance import cli, digest
from extbackup import positions
from extmeta import block_size, crc, inode, put32, u16, u32
from indexed import deny
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import require_lab, write_at

STRICT = "prior-journal"
ASSUME = "prior-unmount"
SIZES = (1,37,60,61,92)
WANT = {f"small{n}":bytes((47*i+83+k)&255 for i in range(n)) for k,n in enumerate(SIZES)}
WANT["change"] = bytes((47*i+80)&255 for i in range(79))


def make(block):
    require_lab()
    script = Path(__file__).with_name("create-former-log.sh")
    cmd = ["sudo","-n","unshare","--mount","--propagation","private","/bin/bash","-s","--",str(block)]
    result = subprocess.run(cmd,input=script.read_bytes(),capture_output=True,timeout=180)
    assert result.returncode==0,result.stderr[-1200:]
    raw = result.stdout
    assert len(raw)==64<<20 and block_size(raw)==block
    info = next(s for s in result.stderr.decode().splitlines() if s.startswith("DRE-FORMER "))
    records = json.loads(info.split(" ",1)[1])
    assert len(set(records.values()))==len(records)==9
    assert u16(raw,inode(raw,records["alias"])+26)==1
    assert u16(raw,inode(raw,records["truncated"])+26)==1
    for name,value in WANT.items():
        at = inode(raw,records[name])
        assert u32(raw,at+32)&0x10000000 and u16(raw,at+26)==0 and u32(raw,at+4)==len(value)
    return raw,records


def reformat(raw,fmt):
    require_lab()
    with tempfile.TemporaryDirectory() as tmp:
        image = Path(tmp)/"image"
        with image.open("xb") as out:
            out.write(raw)
            if fmt=="ntfs":
                out.truncate(256<<20)
        assert image.is_file() and not image.is_symlink()
        cmd = {"exfat":["mkfs.exfat","-q","-K","-c","4096","-s","512"],
               "fat":["mkfs.fat","-F","32","-s","1","-S","512","-f","2"],
               "ntfs":["mkntfs","-Q","-F","-s","512","-c","4096","-p","0","-H","255","-S","63","-z","2"]}[fmt]
        p = subprocess.run([*cmd,image],capture_output=True,timeout=120)
        assert p.returncode==0,p.stderr[-400:]
        return image.read_bytes()


def args(ident,fmt,method=ASSUME):
    return ("--method",method,"--prior-volume",ident,"--current-driver",fmt)


def verify(report,bodies,records,ident,fmt,basis):
    assert report["summary"]["status"]=="partial"
    assert sorted(bodies)==sorted(WANT.values()),list(map(len,bodies))
    [fs] = report["filesystems"]
    assert fs["probe"]["volume_id"]==uuid.UUID(ident).hex
    assert f"current {fmt}/" in fs["probe"]["reason"]
    assert len(report["candidates"])==len(WANT)+1
    inventory = {}
    for c in report["candidates"]:
        f = c["file"]
        assert f["status"]=="historical" and not f.get("links")
        assert f["key"]["volume"]==fs["probe"]["volume_id"] and c["version"].startswith("prior-jbd2-")
        assert any(a["check"]=="prior log tail" and a["result"]==basis for a in f["evidence"])
        assert any(a["check"]=="release continuity" and a["result"]=="checked" for a in f["evidence"])
        if f.get("unresolved"):
            assert f["key"]["object"]==str(records["grow"]) and f.get("require_digest")
            assert c["disposition"]=="withheld"
        else:
            inventory[c["id"]] = int(f["key"]["object"])
    assert sorted(inventory.values())==sorted(records[k] for k in WANT)
    for rec,body in zip(report["receipts"],bodies):
        assert rec["verified"] and rec["sha256"]==digest(body)
        [name] = [k for k in WANT if records[k]==inventory[rec["candidate_id"]]]
        assert body==WANT[name]


def control(exe,img,ident,fmt,records,weak):
    basis = "assumed_clean_unmount" if weak else "anchored"
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe,root,"ext4",img)
        p = j.plan(*args(ident,fmt))
        assert p["current_filesystem"]["name"]==fmt and p["current_filesystem"]["version"]
        assert "+prior-volume/1" in p["algorithm"]
        r,b = j.run(*args(ident,fmt,STRICT))
        if weak:
            assert not b and not r.get("candidates") and "unanchored" in str(r["filesystems"])
        else:
            verify(r,b,records,ident,fmt,"anchored")
        r,b = j.run(*args(ident,fmt))
        verify(r,b,records,ident,fmt,basis)
        assert (root/"source").read_bytes()==img
        print("ET06b prior",fmt,len(img)>>20,"MiB",basis,len(b),sum(map(len,b)),"bytes, read",r["summary"]["read_bytes"],flush=True)
        return r


def log_blocks(img):
    b = block_size(img)
    off = inode(img,8)+40
    assert u16(img,off)==0xf30a and u16(img,off+6)==0
    blocks = []
    for i in range(u16(img,off+2)):
        entry = off+12+i*12
        assert u32(img,entry)==len(blocks)
        start = u32(img,entry+8)+(u16(img,entry+6)<<32)
        blocks.extend(range(start,start+u16(img,entry+4)))
    assert len(set(blocks))==len(blocks)==u32(img,off-36)//b
    return [n*b for n in blocks]


def header(img):
    b = block_size(img)
    pages = log_blocks(img)
    at = pages[0]
    seq = struct.unpack_from(">I",img,at+24)[0]
    commits = [struct.unpack_from(">I",img,k+8)[0] for k in pages[1:] if img[k:k+8]==bytes.fromhex("c03b399800000002")]
    assert commits and seq-max(commits) in (1,2)
    return pages,seq,max(commits)


def faults(exe,raw,img,records,ident):
    b = block_size(raw)
    assert b==4096
    pages,seq,last = header(raw)
    start = pages[0]
    sb = raw[start:start+1024]
    head = struct.unpack_from(">I",sb,88)[0]
    assert 0<head<len(pages) and not any(raw[pages[head]:pages[head]+b])
    def superblock(sequence,ptr):
        new = bytearray(sb)
        struct.pack_into(">I",new,24,sequence)
        struct.pack_into(">I",new,88,ptr)
        new[252:256] = bytes(4)
        struct.pack_into(">I",new,252,crc(new))
        return start,new
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        path = root/"original"
        path.write_bytes(raw)
        copies = positions(path,b)
        primary = root/"disk"
        primary.write_bytes(img)
        primary.chmod(0o400)
        attempts = 0
        def check(changes=(),expected=0,mode=ASSUME,extra=(),fmt="exfat",uid=ident):
            nonlocal attempts
            for pos,data in changes:
                write_at(primary,pos,data)
            try:
                with tempfile.TemporaryDirectory(dir=root) as tmp2:
                    w = Path(tmp2)
                    p = cli(exe,"plan","--driver","ext4","--source",primary,"--work",w,"--list-only",*args(uid,fmt,mode),*extra)
                    plan = root/"plan"
                    plan.write_text(json.dumps(p))
                    cli(exe,"run","--plan",plan,"--approve",p["id"])
                    r = cli(exe,"query","--work",w,"--job",p["id"])
                    assert not r.get("receipts") and r["summary"]["written"]==0
                    assert len(r.get("candidates") or [])==expected,(attempts,str(r["filesystems"])[:1200])
                    attempts += 1
            finally:
                for pos,data in changes:
                    write_at(primary,pos,img[pos:pos+len(data)])
        check([superblock(last+1,head)],7,STRICT)
        check([superblock(last+2,head)],7)
        check([superblock(last+2,head)],0,STRICT)
        check([superblock(last+2,0)],7)
        check([superblock(last+2,0)],0,STRICT)
        check([superblock(last+3,head)])
        check([superblock(last+1,0)])
        check([superblock(last+2,head+1)])
        check([superblock(last+2,head),(pages[head]+11,b"!")])
        check([superblock(last+2,head),(pages[-1]+b-1,b"!")])
        check([(pages[1]+44,bytes([img[pages[1]+44]^1]))])
        check([(start+252,bytes([img[start+252]^1]))])
        for at in (start+200,pages[1]+100,pages[-1]+b-1):
            check(extra=("--gap",f"{at}:1"))
        # An agreeing old header needs an agreeing journal root as well.
        def edit(slot,off,value):
            a = copies[slot][1]
            h = bytearray(img[a:a+1024])
            h[off] = value
            put32(h,1020,crc(h[:1020]))
            return a,h
        check([edit(1,288,img[copies[1][1]+288]^1)])
        check([edit(1,253,0)])
        check([edit(i,253,0) for i in range(len(copies))],7)
        check([edit(i,253,2) for i in range(len(copies))])
        check([(a,bytes(1024)) for _,a in copies[:-1]])
        check([(a,bytes(1024)) for _,a in copies[:-2]],7)
        check([(a+b+30,bytes([img[a+b+30]^1])) for _,a in copies[:-1]])
        check(uid="11"*16)
        check(fmt="ntfs")
        check(extra=("--read",f"0:{len(raw)-1}"))
        assert primary.read_bytes()==img
        print("ET06b prior",attempts,"tail, map, backup, ownership, gap and range checks passed",flush=True)


def replay(exe,worker,raw,ident,records,basis):
    opts = args(ident,"exfat")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root,raw,1<<20,4)
        def execute(stage=None):
            j = Restart(exe,worker,root/(stage or "direct"),spec,("--driver","ext4"))
            p = j.plan(*opts,"--save-index")
            if stage:
                j.stop(p,stage)
                j.call("resume",p)
            else:
                j.call("run",p)
            r = j.report(p)
            verify(r,j.files(p,r),records,ident,"exfat",basis)
            j.call("resume",p)
            compare(j.report(p),r)
            return r
        reference = execute()
        for stage in ("probe","filesystem-batch","validated","published","index-ready"):
            compare(execute(stage),reference)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe,root,"ext4",b"!"*513+raw+b"!"*103)
        grant = ("--read",f"513:{len(raw)}")
        for flags in (("--method",ASSUME),("--prior-volume",ident),("--current-driver","exfat"),
                      ("--method",STRICT,"--prior-volume",ident),args("0"*32,"exfat"),args("invalid","exfat"),
                      args(ident,"gzip"),args(ident,"romfs"),opts+("--include-live",),opts+("--method",STRICT),
                      opts+("--prior-block-size",4096),args(ident,"exfat","journal")):
            j.plan(*flags,fail=True)
        r,_ = j.run(*grant,*opts,"--list-only","--save-index")
        key = r["summary"]["index_id"]
        for flags in (args(ident,"fat"),args(ident,"exfat",STRICT),args("11"*16,"exfat"),("--method","journal")):
            deny(j,*grant,*flags,"--from-index",key)
        target = WANT["change"]
        r,data = j.run(*grant,*opts,"--from-index",key,"--object",str(records["change"]),"--match-sha256",digest(target))
        assert data==[target] and r["summary"]["reused_index"]==key
        r,data = j.run(*grant,*opts,"--from-index",key,"--directory","missing")
        assert not data
        r,data = j.run(*grant,*opts,"--match-sha256","0"*64)
        assert not data
        print("ET06b prior four sources, five restarts, plan scope, offset 513, index and digest passed",flush=True)


def run(exe):
    for b in (1024,2048,4096):
        raw,records = make(b)
        ident = str(uuid.UUID(bytes=raw[1128:1144]))
        _,seq,last = header(raw)
        for fmt in ("ntfs","fat","exfat"):
            img = reformat(raw,fmt)
            control(exe,img,ident,fmt,records,seq-last==2)
    faults(exe,raw,img,records,ident)
    replay(exe,Path(os.environ["DRE_RESTART_TEST"]),img,ident,records,"assumed_clean_unmount" if seq-last==2 else "anchored")


if __name__=="__main__":
    require_lab()
    run(Path(sys.argv[1]).resolve())

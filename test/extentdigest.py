"""Kernel ext4 deletion and an independently known complete payload."""
from pathlib import Path
import json
import os
import struct
import subprocess
import sys
import tempfile
import uuid

from acceptance import cli, digest
from extmeta import crc, inode, u16, u32, block_size
from formerlog import args, reformat, header, STRICT, ASSUME
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import require_lab

MAGIC = bytes.fromhex("c03b3998")


def create(bs,mode="extent"):
    require_lab()
    script = Path(__file__).with_name("create-former-log.sh")
    cmd = ["sudo","-n","unshare","--mount","--propagation","private","/bin/bash","-s","--",str(bs),mode]
    proc = subprocess.run(cmd,input=script.read_bytes(),capture_output=True,timeout=180)
    assert proc.returncode==0,proc.stderr[-1600:]
    assert len(proc.stdout)==128<<20
    before,after = proc.stdout[:64<<20],proc.stdout[64<<20:]
    info = next(s for s in proc.stderr.decode().splitlines() if s.startswith("DRE-FORMER "))
    records = json.loads(info.split(" ",1)[1])
    assert len(records)==len(set(records.values()))==4 and block_size(before)==block_size(after)==bs
    assert before[1128:1144]==after[1128:1144]
    return before,after,records


def expected(bs,key):
    index = ("stream","escape","empty-tail","unused").index(key)
    n = (9*bs+7,3*bs+27,3*bs+39,2*bs+3)[index]
    val = bytearray((43*i+131+17*index)%251+1 for i in range(n))
    if key=="escape":
        val[:4] = val[bs:bs+4] = val[3*bs:3*bs+4] = MAGIC
    if key=="empty-tail":
        val[bs:] = bytes(n-bs)
    return bytes(val)


def actual(original,no,body):
    bs = block_size(original)
    at = inode(original,no)
    assert u16(original,at+26)==1 and u32(original,at+4)==len(body)
    assert u16(original,at+40)==0xf30a and u16(original,at+46)==0
    result = bytearray(len(body))
    blocks = {}
    for i in range(u16(original,at+42)):
        r = at+52+12*i
        first,count = u32(original,r),u16(original,r+4)
        phys = (u16(original,r+6)<<32)|u32(original,r+8)
        assert 0<count<=32768
        for j in range(count):
            index = first+j
            offset = (phys+j)*bs
            assert index not in blocks and offset+bs<=len(original)
            pos = index*bs
            if pos<len(body):
                blocks[index] = offset
                take = min(len(body)-pos,bs)
                result[pos:pos+take] = original[offset:offset+take]
    assert result==body
    return blocks,u32(original,at+100)


def flags(no,gen,body):
    return ("--expect-extent-sha256",f"{no}:{gen}:{len(body)}:{digest(body)}")


def inspect(exe,raw,options,want):
    with tempfile.TemporaryDirectory() as tmp:
        d = Path(tmp)
        j = Job(exe,d,"ext4",bytes(raw))
        p = j.plan(*options)
        assert "+expected-file/1" in p["algorithm"]
        t = p["request"]["expected_file"]
        assert p["request"]["match_sha256"]==[t["sha256"]] and p["request"]["object_ids"]==[t["object"]]
        r,data = j.run(*options)
        assert data==([want] if want else []),(list(map(len,data)),r["filesystems"][0],str(r.get("candidates"))[:540])
        assert (d/"source").read_bytes()==raw
        if not want:
            assert not list((d/"out").rglob("*.bin"))
            return r
        [rec] = r["receipts"]
        assert rec["verified"] and rec["sha256"]==t["sha256"]
        [c] = r["candidates"]
        assert c["checked_sha256"]==rec["sha256"]
        obj = c["file"]
        assert obj["key"]["generation"]==t["generation"] and obj["key"]["object"]==t["object"]
        assert obj["size"]==len(want) and obj["require_digest"] and not obj.get("links")
        assert c["disposition"]=="mapped"
        return r


def note(r):
    [c] = r["candidates"]
    [row] = [e for e in c["file"]["evidence"] if e["check"]=="expected extent"]
    return row["reason"]


def basic(exe,bs,original,after,numbers):
    native = ("--method","journal")
    for name,no in numbers.items():
        body = expected(bs,name)
        where,gen = actual(original,no,body)
        opts = native+flags(no,gen,body)
        if name=="unused":
            inspect(exe,after,opts,None)
            continue
        r = inspect(exe,after,opts,body)
        assert note(r).startswith("current bytes")
        if name=="empty-tail":
            assert any(run["state"]=="known_zero" for run in r["candidates"][0]["file"]["runs"])
        edit = bytearray(after)
        for i,off in where.items():
            edit[off:off+bs] = b"!"*bs
        r = inspect(exe,edit,opts,body)
        print("ET06b.4",bs,name,no,"overwritten",note(r),flush=True)
        assert note(r).startswith("prefer verified")
        if name=="escape":
            restored = [run for run in r["candidates"][0]["file"]["runs"] if "escaped JBD2" in run["reason"]]
            assert len(restored)==3 and all(a["length"]==4 for a in restored)


def scope(exe,after,opts,target):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe,root,"ext4",after)
        value = opts[-1]
        parts = value.split(":")
        cases = []
        for idx,bad in enumerate((("0","001","-1","4294967296"),("x","-1","4294967296"),
                                  ("0","-2","+1","18446744073709551616"),("a","g"*64,parts[-1][1:]))):
            for item in bad:
                c = list(parts)
                c[idx] = item
                cases.append(opts[:-1]+(":".join(c),))
        for more in (opts[-2:],("--list-only",),("--include-live",),("--allow-partial",),("--save-index",),
                     ("--object",parts[0]),("--match-sha256",digest(target)),("--candidate","ext4-"+"0"*64),
                     ("--from-index","0"*64+"."+"0"*64),("--directory","root"),("--method","orphan"),
                     ("--max-record",len(target)-1),("--check-stream","zip")):
            cases.append(opts+more)
        for name in ("normal","orphan","aggressive","backup","backup-gdt"):
            cases.append(("--method",name)+opts[-2:])
        for c in cases:
            j.plan(*c,fail=True)
        assert not list(j.out.iterdir()) and not list(j.work.iterdir())
        p = j.plan(*opts)
        path = root/"forged"
        p["request"]["expected_file"]["generation"] = "123"
        path.write_text(json.dumps(p))
        cli(exe,"run","--plan",path,"--approve",p["id"],fail=True)
        assert not list(j.out.iterdir()) and not list(j.work.iterdir())
        for limit,value in (("--max-read",4096),("--max-write",len(target)-1)):
            p = j.plan(*opts,limit,value)
            path.write_text(json.dumps(p))
            cli(exe,"run","--plan",path,"--approve",p["id"],fail=True)
            assert not [z for z in j.out.rglob("*") if z.is_file()]
        print("ET06b.4",len(cases),"invalid plans, modified grant and two budgets rejected",flush=True)


def variations(exe,original,after,numbers):
    bs = block_size(after)
    no = numbers["stream"]
    body = expected(bs,"stream")
    where,gen = actual(original,no,body)
    native = ("--method","journal")
    opts = native+flags(no,gen,body)
    scope(exe,after,opts,body)
    for ino,g,other in ((no,gen^1,body),(no+1,gen,body),(no,gen,body[:-1]),(no,gen,body[:-1]+b"!")):
        inspect(exe,after,native+flags(ino,g,other),None)
    inspect(exe,after,opts[-2:],body)
    gap = ("--gap",f"{where[9]+6}:1")
    r = inspect(exe,after,opts+gap,body)
    assert note(r).startswith("prefer verified")
    # A controlled mixed truth deliberately picks bytes from both sources.
    # Only the last byte of each changed block differs.
    changed = bytearray(after)
    wanted = bytearray(body)
    for i in range(9):
        changed[where[i]+bs-1] ^= 137
        if i in (0,2,3,6):
            wanted[(i+1)*bs-1] ^= 137
        if i==7:
            mixed = native+flags(no,gen,wanted)
            r = inspect(exe,changed,mixed,bytes(wanted))
            assert note(r).startswith("mixed block") and "8 different" in note(r)
            print("ET06b.4 eight changed",note(r),flush=True)
    r = inspect(exe,changed,mixed,None)
    assert "9 different" in note(r) and "variant limit reached true" in note(r)
    # Matching all-journal remains legal even beyond eight differences.
    r = inspect(exe,changed,opts,body)
    assert note(r).startswith("prefer verified")
    return bytes(changed),opts


def cross(exe,original,after,numbers):
    bs = block_size(after)
    no = numbers["escape"]
    body = expected(bs,"escape")
    where,gen = actual(original,no,body)
    changed = bytearray(after)
    for off in where.values():
        changed[off:off+bs] = b"~"*bs
    raw = reformat(changed,"exfat")
    old = str(uuid.UUID(bytes=original[1128:1144]))
    pages,seq,last = header(after)
    head = pages[0]
    strict = args(old,"exfat",STRICT)+flags(no,gen,body)
    opt = args(old,"exfat",ASSUME)+flags(no,gen,body)
    def adjust(ptr):
        x = bytearray(raw)
        struct.pack_into(">I",x,head+88,ptr)
        struct.pack_into(">I",x,head+24,last+1)
        x[head+252:head+256] = bytes(4)
        struct.pack_into(">I",x,head+252,crc(x[head:head+1024]))
        return bytes(x)
    r = inspect(exe,raw,opt,body)
    assert note(r).startswith("prefer verified")
    inspect(exe,raw,strict,body if seq==last+1 else None)
    absent = adjust(0)
    inspect(exe,absent,strict,None)
    r = inspect(exe,absent,opt,body)
    assert "inferred_missing_head" in str(r["filesystems"])
    with tempfile.TemporaryDirectory() as tmp:
        j = Job(exe,Path(tmp),"ext4",absent)
        r,data = j.run(*args(old,"exfat",ASSUME))
        assert not data and not r.get("candidates")
    broken = bytearray(absent)
    assert not any(broken[pages[-1]:pages[-1]+bs])
    broken[pages[-1]+bs-1] = 19
    inspect(exe,broken,opt,None)
    inspect(exe,absent,opt+("--gap",f"{pages[-1]}:1"),None)
    inspect(exe,absent,(*opt[:-1],opt[-1][:-64]+"0"*64),None)
    print("ET06b.4 exFAT missing head, strict, assumption, marker, gap, extra byte and mismatched digest",flush=True)


def recoveries(exe,raw,opts,body):
    worker = Path(os.environ["DRE_RESTART_TEST"])
    ref = None
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        graph = striped(root,raw,1<<20,4)
        for stage in ("direct","listing-batch","validated","reserved","writing","intent","published"):
            j = Restart(exe,worker,root/stage,graph,("--driver","ext4"))
            p = j.plan(*opts)
            if stage!="direct":
                j.stop(p,stage)
                j.call("resume",p)
            else:
                j.call("run",p)
            r = j.report(p)
            assert j.files(p,r)==[body]
            if ref is None:
                ref = r
            compare(r,ref)
            j.call("resume",p)
            compare(j.report(p),ref)
    print("ET06b.4 four sources, six stops, one digest-bound delivery after repeated resume",flush=True)


def run(exe):
    require_lab()
    for bs in (1024,2048,4096):
        o,a,n = create(bs)
        basic(exe,bs,o,a,n)
    edited,opts = variations(exe,o,a,n)
    cross(exe,o,a,n)
    recoveries(exe,edited,opts,expected(4096,"stream"))
    o,a,n = create(4096,"remount")
    no = n["stream"]
    body = expected(4096,"stream")
    _,gen = actual(o,no,body)
    inspect(exe,a,("--method","journal")+flags(no,gen,body),None)
    print("ET06b.4 discontinuity across remount withheld",flush=True)


if __name__=="__main__":
    run(Path(sys.argv[1]).resolve())

"""FC07a.7. Compare full and confirmed-free discovery on independent ext volumes."""
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record
from ext4 import CURRENT_EXT4, tool
from file_free_scan import M, document, options, scoped, restart_file_scan, verify_file_scan
from lucene import make
from restart import Job, snapshot
from xfsdevices import require_lab

TAG = "FC07a.7"
FULL = options("ext4")
FAST = scoped("ext4")


def encoded(i):
    return make(b"Lucene90CompoundData",i,bytes([i])*71)


def fixture(root,block):
    v = root/"volume"
    with v.open("xb") as f:
        f.truncate(48*M)
    tool("mkfs.ext4","-Fq","-b",block,v)
    deleted,live = record(),encoded(1)
    for name,body in (("kept",live),("deleted",deleted)):
        src = root/name
        src.write_bytes(body)
        tool("debugfs","-w","-R",f"write {src} /{name}",v)
    tool("debugfs","-w","-R","rm /deleted",v)
    info = tool("dumpe2fs",v).decode()
    raw = bytearray(v.read_bytes())
    at,used = raw.index(deleted),raw.index(live)
    assert not at%block and not used%block
    bitmap = int(re.search(r"Block bitmap at (\d+)",info)[1])*block
    first = int(re.search(r"First block:\s+(\d+)",info)[1])
    assert first == int(block==1024)
    runs = re.search(r"^  Free blocks: (.*)$",info,re.M)[1]
    intervals = [(int(m[1])*block,(int(m[2])+1)*block) for m in re.finditer(r"(\d+)-(\d+)",runs)]
    tail = at+len(deleted)+11
    assert any(a<=at and tail+len(encoded(2))<=b for a,b in intervals)
    assert (tail+len(encoded(2))-1)//block == (at+len(deleted)-1)//block
    free = next(max(a,at+12*block) for a,b in intervals if max(a,at+12*block)+block<b)
    limit = len(raw)
    # Filesystem and partition lengths need not coincide.
    raw.extend(bytes(1001))
    hits = {at:(deleted,"claimed"), tail:(encoded(2),"claimed"), free:(encoded(3),"free")}
    extra = {used:(live,"used"), limit+127:(encoded(4),"unknown")}
    if first:
        extra[511] = encoded(5),"reserved"
    for pos,(body,_) in {**hits,**extra}.items():
        if pos in (used,at):
            continue
        assert not any(raw[pos:pos+len(body)])
        raw[pos:pos+len(body)] = body
    v.write_bytes(raw)
    v.chmod(0o400)
    return v,hits,extra,deleted,live,bitmap,digest(raw),info


def known_totals(info,block):
    # Independently derive coverage from e2fsprogs. Ignore even positive
    # free counts if the group's bitmap has not been initialized.
    unknown = free = 0
    groups = re.split(r"^Group \d+: ",info,flags=re.M)[1:]
    assert groups
    for group in groups:
        start,end = map(int,re.match(r"\(Blocks (\d+)-(\d+)\)",group).groups())
        if "BLOCK_UNINIT" in group.splitlines()[0]:
            unknown += (end+1-start)*block
        else:
            free += int(re.search(r"^\s+(\d+) free blocks?,",group,re.M)[1])*block
    return free,unknown


def limit_reads(exe,root,doc,hits,deleted,full,fast):
    cap = 150_000_000
    assert fast["read_bytes"]<cap<full["read_bytes"]
    for name,opts in (("ordinary",FULL),("bounded",FAST)):
        j = Job(exe,None,root/name,doc,opts+("--max-read",cap))
        p = j.plan()
        j.call("run",p,fail=opts==FULL)
        if opts==FULL:
            r = j.report(p)
            assert r["summary"]["status"]=="budget_exhausted"
            assert not r.get("receipts") and not snapshot(j.out)
        else:
            z = verify_file_scan(j,p,hits,[deleted],partial=True)
            assert z["read_bytes"]==fast["read_bytes"] and z["free_scan"]==fast["free_scan"]


def versions(exe,prior,root,doc,all_hits,deleted):
    # Backward comparison of the original mode and bidirectional
    # plan rejection across a changed driver identity.
    old = Job(prior,None,root/"old",doc,FULL)
    op = old.plan()
    assert op["filesystems"]==[dict(name="ext4",version="40")]
    cli(exe,"run","--plan",old.root/(op["id"]+".json"),"--approve",op["id"],fail=True)
    assert not snapshot(old.work) and not snapshot(old.out)
    old.call("run",op)
    before = verify_file_scan(old,op,all_hits,[deleted],ordinary=True,partial=True)
    new = Job(exe,None,root/"new",doc,FAST)
    p = new.plan()
    cli(prior,"run","--plan",new.root/(p["id"]+".json"),"--approve",p["id"],fail=True)
    assert not snapshot(new.work) and not snapshot(new.out)
    cli(prior,"plan","--storage",new.spec,"--work",new.work,"--report-only",*FAST,fail=True)
    assert not snapshot(new.work)
    return before


def journal(exe,root):
    # Emulate a small envelope left inside an already deleted file
    # and in its final cluster. The extents and journal are left intact.
    from ext4 import kernel_image
    raw = bytearray(kernel_image("ext4"))
    body = bytearray(b"DRE-kernel-data\n"*8192+b"EndOfRecord")
    at = raw.index(body)
    assert at%4096==0
    head,tail = encoded(11),encoded(12)
    body[176:176+len(head)] = head
    raw[at:at+len(body)] = body
    extra = at+len(body)+7
    assert not any(raw[extra:extra+len(tail)])
    raw[extra:extra+len(tail)] = tail
    path = root/"journal"
    path.write_bytes(raw)
    path.chmod(0o400)
    hits = {at+176:(head,"claimed"),extra:(tail,"claimed")}
    for name,args in (("journal-full",FULL),("journal-fast",FAST)):
        j = Job(exe,None,root/name,document(path),args)
        p = j.plan()
        j.call("run",p)
        for turn in range(2):
            if turn:
                j.call("resume",p)
            s = verify_file_scan(j,p,hits,[bytes(body),b"",b"abc"],ordinary=args==FULL)
            fs = [x for x in j.report(p)["candidates"] if x.get("file")]
            assert len(fs)==3 and all(x["version"].startswith("jbd2-") for x in fs)
            assert s["delivered"]==3 and s["withheld"]==2
    assert path.read_bytes()==raw
    print(TAG,"journal",2,len(hits),len(fs),s["written"])


def check(exe,worker,root,block,prior):
    path,hits,extra,deleted,live,bitmap,original,info = fixture(root,block)
    doc = document(path)
    results = {}
    for mode,args,body in (("full",FULL,[deleted]),("fast",FAST,[deleted]),
                             ("report",FAST,[deleted]),("live",FAST+("--include-live",),[deleted,live])):
        j = Job(exe,None,root/mode,doc,args)
        p = j.plan(*(["--report-only"] if mode=="report" else []))
        assert p["filesystems"] == [dict(name="ext4",version=CURRENT_EXT4)]
        j.call("run",p)
        all_hits = {**hits,**extra} if mode=="full" else hits
        s = verify_file_scan(j,p,all_hits,body,ordinary=mode=="full",report=mode=="report",partial=True)
        results[mode] = s
    z = results["fast"]["free_scan"]
    free,unknown = known_totals(info,block)
    assert z["unknown_bytes"]==1001+unknown and z["length"]==path.stat().st_size
    assert z["free_bytes"]==free and z["initial_read_bytes"]==z["length"]
    assert z["occupied_bytes"]==48*M-free-unknown
    assert all(results[k]["free_scan"]==z for k in ("report","live"))
    assert (block==4096)==(unknown==0)
    assert 0<=z["search_read_bytes"]-free<=4096
    guard = Job(exe,None,root/"method",doc,FAST)
    for name in ("normal","journal","backup","replay"):
        cli(exe,"plan","--work",guard.work,"--storage",guard.spec,"--report-only",*FAST,"--method",name,fail=True)
    assert not snapshot(guard.work)
    if prior:
        prior_s = versions(exe,prior,root,doc,{**hits,**extra},deleted)
        for field in ("status","delivered","candidates","written","withheld","read_bytes"):
            assert prior_s[field]==results["full"][field]
        print("ext4 prior default",block,prior_s["read_bytes"])
    print("ext4 scope reads",block,results["full"]["read_bytes"],results["fast"]["read_bytes"],free,unknown,z["search_read_bytes"])
    limit_reads(exe,root,doc,hits,deleted,results["full"],results["fast"])
    print(TAG,"budget",block,150000000,results["fast"]["delivered"],results["fast"]["written"])
    if block == 4096:
        j = Job(exe,None,root/"missing",document(path,(bitmap+7,1)),FAST)
        p = j.plan()
        j.call("run",p)
        r = j.report(p)
        s = r["summary"]
        broken = s["free_scan"]
        assert s["status"]=="partial" and s["gaps"]==[dict(offset=bitmap+7,length=1)]
        assert broken["unknown_bytes"]==broken["length"] and broken["free_bytes"]==broken["search_read_bytes"]==0
        assert not r.get("receipts") and not snapshot(j.out)
        assert all(c.get("file") for c in r.get("candidates") or [])
        print(TAG,"bitmap",1,broken["unknown_bytes"],broken["search_read_bytes"],s["delivered"])
        n = restart_file_scan(exe,worker,root,path,"ext4",hits,[deleted],z,partial=True)
        print(TAG,"restart",4,513,n,2)
        mismatch = Job(exe,None,root/"mismatch",document(path,(1024+56,2)),FAST)
        plan = mismatch.plan()
        mismatch.call("run",plan,fail=True)
        assert not snapshot(mismatch.out)
        print(TAG,"mismatch",1,0)
    assert digest(path.read_bytes()) == original
    print(TAG,"volume",block,len(hits),len(extra))


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    for block in (4096,1024):
        with TemporaryDirectory() as d:
            check(exe,worker,Path(d),block,prior)
    with TemporaryDirectory() as d:
        journal(exe,Path(d))

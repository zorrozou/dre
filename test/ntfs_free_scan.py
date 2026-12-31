"""FC07a.8. NTFS primary mapping and bounded marker discovery on test images."""
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, record
from ext4 import kernel_image, tool
from file_free_scan import M, document, options, scoped, restart_file_scan, verify_file_scan
from lucene import make
from ntboot import CURRENT_NTFS, num
from ntfs import layout
from restart import Job, snapshot
from xfsdevices import require_lab

TAG = "FC07a.8"
FULL = options("ntfs")
FAST = scoped("ntfs")


def encoded(i):
    return make(b"Lucene90CompoundData",i,bytes([i])*71)


def cluster_at(path,n):
    rows = re.findall(rb"^\s+0\s+(\d+)\s+\d+\s*$",tool("ntfscluster","-I",n,path),re.M)
    assert len(rows)==1
    return int(rows[0])


def fixture(root,sector,unit):
    path,src = root/"volume",root/"original"
    with path.open("xb") as f:
        f.truncate(48*M)
    tool("mkntfs","-Q","-F","-s",sector,"-c",unit,path)
    body = record()
    src.write_bytes(body)
    tool("ntfscp",path,src,"/live")
    bitmap = tool("ntfscat","-i",6,path)
    table = cluster_at(path,6)*unit
    raw = bytearray(path.read_bytes())
    _,cluster,_ = layout(raw)
    assert cluster==unit and (num(raw,40)+1)*sector==len(raw)
    used = raw.index(body)
    count = num(raw,40)*sector//unit
    assert not used%unit and raw[table:table+len(bitmap)]==bitmap
    active = {i for i in range(count) if bitmap[i//8] & 1<<(i%8)}
    assert used//unit in active
    start = next(i for i in range(64,count-16,8) if bitmap[i//8:i//8+2]==bytes(2))
    free = start*unit+31
    value = encoded(3)
    assert not any(raw[free:free+len(value)])
    raw[free:free+len(value)] = value
    path.write_bytes(raw)
    path.chmod(0o400)
    return path, {free:(value,"free")}, {used:(body,"used")}, table, (count-len(active))*unit


def previous(exe,prior,root,doc,hits):
    old = Job(prior,None,root/"old",doc,FULL)
    op = old.plan()
    assert op["filesystems"]==[dict(name="ntfs",version="17")]
    cli(exe,"run","--plan",old.root/(op["id"]+".json"),"--approve",op["id"],fail=True)
    assert not snapshot(old.work) and not snapshot(old.out)
    old.call("run",op)
    before = verify_file_scan(old,op,hits,[],ordinary=True)
    j = Job(exe,None,root/"new",doc,FAST)
    p = j.plan()
    cli(prior,"run","--plan",j.root/(p["id"]+".json"),"--approve",p["id"],fail=True)
    cli(prior,"plan","--storage",j.spec,"--work",j.work,"--report-only",*FAST,fail=True)
    assert not snapshot(j.work) and not snapshot(j.out)
    return before


def limits(exe,root,doc,hits,full,fast):
    cap = 102_000_000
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
            z = verify_file_scan(j,p,hits,[])
            assert z["read_bytes"]==fast["read_bytes"] and z["free_scan"]==fast["free_scan"]


def protection(exe,root,path,table,hits,extra,free):
    from allocation import inspect
    raw = bytearray(path.read_bytes())
    mft,c,_ = layout(raw)
    assert c==4096
    # Simulate a report of free space disagreeing with known system
    # locations in our disposable image. Keep the system payloads intact.
    system = {0,mft//c,num(raw,56),table//c,cluster_at(path,2)}
    assert len(system)==5
    for i in system:
        assert raw[table+i//8] & 1<<(i%8)
        raw[table+i//8] &= ~(1<<(i%8))
    for i in sorted(system):
        a = inspect(exe,raw,"ntfs",i*c+13,c-29)
        assert a["unknown_bytes"]==c-29 and a["free_bytes"]==0
    other = root/"uncertain"
    other.write_bytes(raw)
    other.chmod(0o400)
    j = Job(exe,None,root/"system",document(other),FAST)
    p = j.plan()
    j.call("run",p)
    s = verify_file_scan(j,p,hits,[],partial=True)
    assert s["free_scan"]["unknown_bytes"]==len(system)*c
    assert s["free_scan"]["free_bytes"]==free
    assert other.read_bytes()==raw
    print(TAG,"system",len(system),len(system)*c,s["delivered"])

    raw = bytearray(path.read_bytes())
    a = len(raw)-c+73
    b = len(raw)+57
    raw.extend(bytes(1001))
    extras = {a:(encoded(6),"reserved"),b:(encoded(7),"unknown")}
    for pos,(body,_) in extras.items():
        assert not any(raw[pos:pos+len(body)])
        raw[pos:pos+len(body)] = body
    other = root/"extended"
    other.write_bytes(raw)
    other.chmod(0o400)
    for name,opts in (("tail-full",FULL),("tail-fast",FAST)):
        j = Job(exe,None,root/name,document(other),opts)
        p = j.plan()
        j.call("run",p)
        ordinary = opts==FULL
        expect = {**hits,**extra,**extras} if ordinary else hits
        s = verify_file_scan(j,p,expect,[],partial=True,ordinary=ordinary)
        if not ordinary:
            z = s["free_scan"]
            assert z["unknown_bytes"]==1001 and z["free_bytes"]==free
    assert other.read_bytes()==raw
    print(TAG,"end",c,z["unknown_bytes"],len(extras),s["delivered"])

    # An unavailable mandatory record cannot prove free space.
    mft,_,rs = layout(raw)
    missing = (mft+7*rs,1)
    j = Job(exe,None,root/"metadata",document(path,missing),FAST)
    p = j.plan()
    j.call("run",p)
    s = verify_file_scan(j,p,{},[],partial=True)
    z = s["free_scan"]
    assert z["unknown_bytes"]==free and z["free_bytes"]==z["search_read_bytes"]==0
    assert not snapshot(j.out)
    print(TAG,"metadata",z["free_bytes"],z["search_read_bytes"],s["delivered"])


def check(exe,worker,root,sector,unit,prior):
    path,hits,extra,table,free = fixture(root,sector,unit)
    raw = path.read_bytes()
    doc = document(path)
    results = {}
    for mode,args,body in (("full",FULL,[]),("fast",FAST,[]),("report",FAST,[]),
                             ("live",FAST+("--include-live",),[record()])):
        j = Job(exe,None,root/mode,doc,args)
        p = j.plan(*(["--report-only"] if mode=="report" else []))
        assert p["filesystems"]==[dict(name="ntfs",version=CURRENT_NTFS)]
        j.call("run",p)
        all_hits = {**hits,**extra} if mode=="full" else hits
        s = verify_file_scan(j,p,all_hits,body,ordinary=mode=="full",report=mode=="report")
        results[mode] = s
    z = results["fast"]["free_scan"]
    assert z["unknown_bytes"]==0 and z["free_bytes"]==free and z["occupied_bytes"]==len(raw)-free,z
    assert z["initial_read_bytes"]==z["length"]==len(raw)
    assert all(results[k]["free_scan"]==z for k in ("report","live"))
    print("ntfs scope reads",sector,unit,results["full"]["read_bytes"],results["fast"]["read_bytes"],free,z["search_read_bytes"],flush=True)
    limits(exe,root,doc,hits,results["full"],results["fast"])
    if prior:
        before = previous(exe,prior,root,doc,{**hits,**extra})
        for field in ("status","delivered","candidates","written","withheld"):
            assert before[field]==results["full"][field]
        print("ntfs prior default",sector,unit,before["read_bytes"])
    if sector==512 and unit==4096:
        guard = Job(exe,None,root/"methods",doc,FAST)
        for name in ("standard","directory-index","root-index","backup-boot","bitmap-mirror"):
            cli(exe,"plan","--work",guard.work,"--storage",guard.spec,"--report-only",*FAST,"--method",name,fail=True)
        assert not snapshot(guard.work)
        protection(exe,root,path,table,hits,extra,free)
        n = restart_file_scan(exe,worker,root,path,"ntfs",hits,[],z)
        print(TAG,"restart",4,513,n,2)
        pos, = hits
        gap = table+pos//unit//8
        j = Job(exe,None,root/"missing",document(path,(gap,1)),FAST)
        p = j.plan()
        j.call("run",p)
        s = verify_file_scan(j,p,{},[],partial=True)
        assert s["gaps"]==[dict(offset=gap,length=1)]
        assert s["free_scan"]["unknown_bytes"]==8*unit and s["free_scan"]["free_bytes"]==free-8*unit
        print(TAG,"gap",1,8*unit,s["delivered"])
    assert path.read_bytes()==raw
    print(TAG,"volume",sector,unit,len(hits),len(extra),102000000,results["fast"]["written"])


def deleted(exe,root):
    raw = bytearray(kernel_image("ntfs"))
    body = bytearray(b"DRE-kernel-data\n"*8192+b"EndOfRecord")
    at = raw.index(body)
    _,cluster,_ = layout(raw)
    assert not at%cluster
    head,tail = encoded(11),encoded(12)
    body[176:176+len(head)] = head
    raw[at:at+len(body)] = body
    extra = at+len(body)+7
    assert (extra+len(tail)-1)//cluster == (at+len(body)-1)//cluster
    assert not any(raw[extra:extra+len(tail)])
    raw[extra:extra+len(tail)] = tail
    path = root/"removed"
    path.write_bytes(raw)
    path.chmod(0o400)
    hits = {at+176:(head,"claimed"),extra:(tail,"claimed")}
    for name,args in (("nt-full",FULL),("nt-fast",FAST)):
        j = Job(exe,None,root/name,document(path),args)
        p = j.plan()
        for action in ("run","resume"):
            j.call(action,p)
            s = verify_file_scan(j,p,hits,[bytes(body),b"",b"abc"],ordinary=args==FULL)
            fs = [x for x in j.report(p)["candidates"] if x.get("file")]
            assert len(fs)==3 and all(x["file"]["status"]=="deleted" for x in fs)
            assert s["delivered"]==3 and s["withheld"]==2
    assert path.read_bytes()==raw
    print(TAG,"deleted",2,len(hits),len(fs),s["written"])


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    for sector,unit in ((512,4096),(512,512),(4096,4096),(512,65536)):
        with TemporaryDirectory() as d:
            check(exe,worker,Path(d),sector,unit,prior)
    with TemporaryDirectory() as d:
        deleted(exe,Path(d))

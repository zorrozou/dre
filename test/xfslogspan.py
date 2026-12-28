"""XF06e. Inter-record XFS transactions with retained inode chunks."""
import hashlib
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from xfsdevices import require_lab,create,trial,listing,spec,seal_xlog,write_at
from restart import Job,snapshot


def originals():
    return {hashlib.shake_256(f"stage-{i}".encode()).digest(71047):i for i in range(240)}


def legacy(prior,root,doc,want):
    if not prior:
        return
    r,b=trial(prior,root,doc)
    assert len(b)==len(set(b)) and set(b)<=set(want)
    print("XF06e prior",len(b),"exact, issues",len(r["filesystems"][0].get("issues",[])),flush=True)


def num(b,off,n=4):return int.from_bytes(b[off:off+n],"big")


def records(root):
    # Independent physical decoder. Keep only the envelopes required
    # to establish which records share one explicit start/commit pair.
    with (root/"image").open("rb") as f:
        sb=f.read(512)
        raw=num(sb,48,8)
        start=((raw>>sb[124])*num(sb,84)+(raw&((1<<sb[124])-1)))*num(sb,4)
        end=start+num(sb,96)*num(sb,4)
        f.seek(start)
        while f.tell()<end:
            pos=f.tell()
            h=f.read(512)
            if num(h,0)!=0xfeedbabe or num(h,4)==0:break
            n=num(h,12)
            assert 0<n<=32768 and n%512==0
            block=f.read(n)
            r=bytearray(block)
            if num(h,32)!=0:seal_xlog(h+block)
            for i in range(0,n,512):
                assert num(r,i)==num(h,4)
                src=44+i//128
                r[i:i+4]=h[src:src+4]
            ops=[]
            at=0
            for _ in range(num(h,40)):
                tid,length,client,flags,pad=struct.unpack_from(">IIBBH",r,at)
                assert at+12+length<=len(r)
                ops.append((tid,flags,at))
                at+=length+12
            yield pos,(pos-start)//512,h+block,ops


def group(root):
    spanning=[]
    for entry in records(root):
        pos,sector,raw,ops=entry
        if ops[0][1]==1:spanning=[]
        if not spanning and ops[0][1]!=1:continue
        spanning.append(entry)
        if ops[-1][1]!=2:continue
        if len(spanning)>=3:
            assert len({row[0] for item in spanning for row in item[3]})==1
            for a,b in zip(spanning,spanning[1:]):
                assert num(b[2],36)==a[1] and a[0]+len(a[2])==b[0]
                assert bool(a[3][-1][1]&4)==bool(b[3][0][1]&8)
            return spanning
        spanning=[]
    raise AssertionError("no three-record transaction in fresh fixture")


def faults(exe,root,doc,seq):
    path=root/"image"
    # All alterations are local to the freshly generated test volume.
    def check(index,off,reseal=True):
        pos,sector,record,ops=seq[index]
        damaged=bytearray(record)
        damaged[off]^=1
        if reseal:seal_xlog(record)(damaged)
        try:
            write_at(path,pos,damaged)
            r=listing(exe,root,doc)
            assert r["summary"]["status"]=="partial"
            assert any(a["check"]=="XFS historical log" for a in r["filesystems"][0]["issues"])
            stamp="xlog-"+format(num(seq[0][2],16,8),"016x")
            assert all(a["file"]["key"].get("snapshot")!=stamp for a in r.get("candidates") or [])
        finally:
            write_at(path,pos,record)
    check(0,32,False)
    check(1,32,False)
    check(-1,32,False)
    check(1,39)
    check(1,44)
    check(1,521)
    check(0,512+seq[0][3][1][2]+12+12)
    print("XF06e 3 bad checksums and 4 internally inconsistent records excluded",flush=True)



def restart(exe,root,doc,report,b):
    if not os.environ.get("DRE_RESTART_TEST"):return
    worker=os.environ["DRE_RESTART_TEST"]
    items=report["candidates"]
    x=next((a for a in items if any(e["check"]=="XFS spanning transaction" for e in a["evidence"])),items[0])
    expected,=[v for r,v in zip(report["receipts"],b,strict=True) if r["candidate_id"]==x["id"]]
    for at in ("listing-batch","validated","published"):
        j=Job(exe,worker,root/at,doc,("--driver","xfs","--candidate",x["id"]))
        p=j.plan()
        j.stop(p,at)
        j.call("resume",p)
        r=j.report(p)
        assert j.files(p,r)==[expected] and r["candidates"]==[x]
        state=snapshot(j.output(p))
        j.call("resume",p)
        assert state==snapshot(j.output(p))
    print("XF06e 3 interrupted selections and repeat resume",flush=True)

def check(exe,prior):
    with TemporaryDirectory() as td:
        root=Path(td)
        create(root,"span")
        doc=spec(root,None,rt="rt")
        want=originals()
        seq=group(root)
        print("XF06e observed",len(seq),"frames",[(k[3][0][1],k[3][-1][1]) for k in seq],flush=True)
        legacy(prior,root,doc,want)
        r,b=trial(exe,root,doc)
        print("XF06e current",len(b),"unique",len(set(b)),"total bytes",sum(map(len,b)),"issues",str(r["filesystems"][0].get("issues",[]))[:296],flush=True)
        assert len(b)==len(want) and set(b)==set(want)
        assert len(r["candidates"])==len(r["receipts"])==240
        assert all(a["file"]["status"]=="deleted" and a["grade"]=="mapped" for a in r["candidates"])
        assert all(a["verified"] and a["sha256"]==hashlib.sha256(data).hexdigest() for a,data in zip(r["receipts"],b,strict=True))
        print("XF06e identified spanning evidence",sum(any(y["check"]=="XFS spanning transaction" for y in x["evidence"]) for x in r["candidates"]),flush=True)
        restart(exe,root,doc,r,b)
        faults(exe,root,doc,seq)
        final=listing(exe,root,doc)
        assert {c["id"] for c in final["candidates"]}=={c["id"] for c in r["candidates"]}
        print("XF06e fixed 240 originals all receipts and restored listing",flush=True)


if __name__=="__main__":
    require_lab()
    check(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None)

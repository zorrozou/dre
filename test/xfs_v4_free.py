"""FC07a.2. Current and historical exclusions with no V4 file export."""
from collections import Counter
from pathlib import Path
from tempfile import TemporaryDirectory
import os
import sys

from acceptance import cli, digest
from carve_thin import picture
from ext4 import tool
from lucene import make
from pdfdocs import original, append
from restart import Job, compare
from storage import striped
from xfsbackup import field
from xfsdevices import require_lab, write_at
from xfsv4 import Classic

TAG = "FC07a.2"
MODE = ("--driver","xfs","--method","v4-free")
DRIVERS = ("--driver","lucene","--driver","pdf","--driver","png")
FREE = ("--free-carves-only",)
ARGS = (*MODE,*DRIVERS,*FREE,"--max-read",16<<30)


def fixture(s,path):
    x,b=s.raw,s.block
    path.write_bytes(x)
    path.chmod(0o400)
    rows=tool("xfs_db","-f","-r","-c","freesp -d",path).decode().splitlines()
    positions=[]
    for line in rows[1:]:
        if line.lstrip().startswith("from"):
            break
        group,k,count=map(int,line.split())
        if count*b<4<<20:
            continue
        pos=group*s.stride+(k+count//2)*b
        if not any(x[pos:pos+(1<<20)]):
            positions.append(pos)
    assert positions
    p=positions[-1]
    roll=append(original(),7)
    png=picture("v4-free")
    def item(label):
        return make(b"Lucene90CompoundData",4,(label.encode()*24)[:64])
    # Use on-disk addresses measured before deletion. Place independent
    # signatures only after unmount, never touching the original images.
    hits={}
    def put(at,rule,body,status):
        assert at>0 and at+len(body)<=len(x)
        assert all(at+len(body)<=off or at>=off+len(v[1]) for off,v in hits.items())
        hits[at]=rule,body,status
        write_at(path,at,body)
    put(p+73,"pdf",roll,"free")
    put(p+(128<<10)+31,"png",png,"free")
    put(p+(640<<10),"lucene",item("free"),"free")
    live=sorted(i for i in s.want if s.want[i][1]=="live")
    dead=sorted((i for i in s.want if s.want[i][1]=="prior"),key=lambda i:len(s.want[i][2]))
    inode=field(x,104,2)
    off=(dead[0]>>s.shift)*s.stride+(dead[0]%(1<<s.shift))*inode
    assert x[off:off+2]==b"IN" and not field(x,off+2,2) and len(item("meta"))<inode-100
    put(off+100,"lucene",item("meta"),"reserved")
    put(s.want[live[0]][3]+73,"pdf",original(),"used")
    put(s.want[dead[0]][3]+73,"pdf",original(version=b"1.4"),"claimed")
    put(s.want[dead[1]][3]+103,"lucene",item("old"),"claimed")
    last=next(s.want[i] for i in dead[2:] if 0<len(s.want[i][2])%b<b-len(item("tail")))
    tail=last[3]+len(last[2])
    assert tail%b and tail%b+len(item("tail"))<b
    put(tail,"lucene",item("tail"),"claimed")
    return hits, p


def validate(j,p,hits,unknown=False,report_only=False):
    r=j.report(p)
    fs,=r["filesystems"]
    assert fs["objects"]==0 and not any(c.get("file") for c in r["candidates"])
    assert fs["status"]==("partial" if unknown else "completed"),fs.get("issues")
    # An incremental PDF has two valid versions at the same byte. Key by
    # start and length so neither version can hide the other.
    found={(c["region"]["offset"],c["region"]["length"]):c for c in r["candidates"]}
    expanded={(pos,len(v[1])):v for pos,v in hits.items()}
    roll,=[pos for pos,(k,raw,_) in hits.items() if k=="pdf" and raw==append(original(),7)]
    expanded[roll,len(original())]="pdf",original(),"free"
    assert len(found)==len(r["candidates"])==len(expanded) and found.keys()==expanded.keys(),(found.keys(),expanded.keys())
    assert [found[roll,n]["version"] for n in (len(original()),len(hits[roll][1]))]==["revision-1","revision-2"]
    for (off,size),(driver,raw,expected) in expanded.items():
        c=found[off,size]
        state="unknown" if unknown else expected
        assert c["driver"]==driver and c["region"]["length"]==len(raw),(driver,len(raw),c["region"])
        space=c["carve_space"]
        assert space["driver"]["name"]=="xfs" and space["state"]==state,(off,state,space)
        if state!="free":
            assert c["disposition"]=="withheld" and space["blocker"]["length"]>0
            assert not any(v["candidate_id"]==c["id"] for v in r.get("receipts") or [])
    good=[v[1] for v in expanded.values() if v[2]=="free"]
    if not report_only:
        assert sorted(j.files(p,r))==([] if unknown else sorted(good))
        assert r["summary"]["delivered"]==(0 if unknown else len(good))
    else:
        assert r["summary"]["written"]==0 and not r.get("receipts")
    return r


def run(exe,worker,prev,s,root):
    path=root/"input"
    hits,at=fixture(s,path)
    doc=dict(members=[dict(id="data",path=str(path))],views=[],target="data")
    j=Job(exe,worker,root/"base",doc,ARGS)
    if prev:
        cli(prev,"plan","--source",path,"--work",j.work,"--output",j.out,*ARGS,fail=True)
        print("guard prior denied",s.name,flush=True)
    p=j.plan()
    assert p["request"]["methods"]==["xfs.v4-free"]
    j.call("run",p)
    r=validate(j,p,hits)
    j.call("resume",p)
    compare(j.report(p),r)
    counts=Counter(c["carve_space"]["state"] for c in r["candidates"])
    print(TAG,"checked",s.name,len(hits),len(r["candidates"]),r["summary"]["delivered"],*[counts[k] for k in ("free","used","reserved","claimed")],flush=True)
    return hits,at,doc,path


def controls(exe,worker,s,root,hits,doc,path):
    base=path.read_bytes()
    work=root/"denied-w"
    out=root/"denied-o"
    out.mkdir()
    work.mkdir()
    refused=[
        (*MODE,),(*MODE,*DRIVERS),(*MODE,*FREE),(*ARGS,"--include-live"),
        (*ARGS,"--object","128"),(*ARGS,"--directory","set-00"),
        (*MODE,"--inspect-allocation","0:4096"),
        ("--driver","xfs","--method","v4-owners",*DRIVERS,*FREE),
        ("--driver","xfs","--method","v4-primary",*DRIVERS,*FREE),
        (*ARGS,"--method","v4-owners"),
    ]
    for args in refused:
        cli(exe,"plan","--source",path,"--work",work,"--output",out,*args,fail=True)
    assert not list(work.iterdir()) and not list(out.iterdir())
    j=Job(exe,worker,root/"index",doc,ARGS)
    p=j.plan("--report-only","--save-index")
    j.call("run",p)
    r=validate(j,p,hits,report_only=True)
    key=r["summary"]["index_id"]
    q=j.plan("--from-index",key)
    j.call("run",q)
    delivered=validate(j,q,hits)
    assert all(c.get("carve_space") for c in delivered["candidates"])
    for state in ("reserved","claimed","used"):
        chosen=next(c for c in r["candidates"] if c["carve_space"]["state"]==state)
        q=j.plan("--from-index",key,"--candidate",chosen["id"],"--allow-partial")
        j.call("run",q)
        res=j.report(q)
        assert not j.files(q,res)
        row,=[c for c in res["candidates"] if c["id"]==chosen["id"]]
        assert row["disposition"]=="withheld" and row["carve_space"]["state"]==state
    latest=append(original(),7)
    for extra,expected in [((),[latest,picture("v4-free"),next(v[1] for v in hits.values() if v[0]=="lucene" and v[2]=="free")]),
                           (("--match-sha256",digest(original())),[original()])]:
        pick=j.plan("--from-index",key,"--outer-only",*extra)
        j.call("run",pick)
        assert sorted(j.files(pick,j.report(pick)))==sorted(expected)
    print(TAG,"scope",len(refused),3,len(j.files(p,r)),2,flush=True)
    inode=field(base,104,2)
    def slot(n):
        return (n>>s.shift)*s.stride+(n%(1<<s.shift))*inode
    live=[i for i in s.want if s.want[i][1]=="live"]
    first=slot(next(n for n in live if not n>>s.shift))
    other=slot(next(n for n in live if n>>s.shift))
    logpos=(field(base,48,8)%(1<<base[124]))*s.block+s.log*s.stride
    def check(j,other):
        job=Job(exe,worker,root/("bad-%d"%j),other,(*ARGS,"--allow-partial","--join-fragments"))
        p=job.plan()
        job.call("run",p)
        r=validate(job,p,hits,unknown=True)
        assert any(v["check"]=="XFS V4 carving exclusions" for v in r["filesystems"][0]["issues"])
        job.call("resume",p)
        compare(job.report(p),r)
    counter=0
    for pos in (other+90,logpos+4,s.stride+field(base,s.stride+s.sector+16)*s.block+11):
        gap=dict(offset=pos,length=1)
        check(counter,dict(members=[dict(id="data",path=str(path),gaps=[gap])],views=[],target="data"))
        counter+=1
    flip=slot(field(base,56,8))+31
    for pos,body in [(first+100,base[other+100:other+116]),(flip,bytes([base[flip]^1]))]:
        assert body!=base[pos:pos+len(body)]
        try:
            write_at(path,pos,body)
            check(counter,doc)
            counter+=1
        finally:
            write_at(path,pos,base[pos:pos+len(body)])
    assert path.read_bytes()==base
    print(TAG,"blocked",counter,len(hits)+1,flush=True)


def restart(exe,worker,root,hits,path):
    shift=513
    raw=path.read_bytes()
    volume=bytes(shift)+raw+bytes(-(len(raw)+shift)%(4<<20))
    spec=striped(root,volume,1<<20,4)
    args=(*ARGS,"--read",f"{shift}:{len(raw)}")
    relocated={k+shift:v for k,v in hits.items()}
    direct=None
    for stage in ("direct","filesystem-batch","validated","published"):
        j=Job(exe,worker,root/("striped-"+stage),spec,args)
        p=j.plan()
        if stage=="direct":
            j.call("run",p)
        else:
            j.stop(p,stage)
            j.call("resume",p)
        r=validate(j,p,relocated)
        if direct is None:
            direct=r
        else:
            compare(r,direct)
        j.call("resume",p)
        compare(j.report(p),r)
    print(TAG,"restart",4,shift,3,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    prev=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True) if os.getenv("DRE_RESTART_TEST") else None
    for kind in ("mid","large","small"):
        s=Classic("xfs-groups-v4-tree-"+kind)
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            hits,at,doc,path=run(exe,worker,prev,s,root)
            if kind=="mid":
                controls(exe,worker,s,root,hits,doc,path)
                if worker:
                    restart(exe,worker,root,hits,path)
        del s

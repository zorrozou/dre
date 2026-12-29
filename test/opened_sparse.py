"""ET03l. Post-unlink updates with separately allocated data and holes."""
from hashlib import shake_256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from extmeta import inode,u16,u32
from heldmodes import originals
from opened_data import DEFAULT,PROOF,versions
from opened_fragments import LAYOUT,extent_rows
from baseline import store_image,run_one
from heldmodes import OLD,MODES
from xfsphases import require_lab
from orphans import snapshot
from preview import Pair
from releasedmodes import issue,JOURNAL

KINDS=("data","grow","append","shrink","reduce","skip")


def truth_for(what,b,seq=2):
    size=161201
    initial=shake_256(b"large").digest(size)
    base=initial[:3*b]+bytes(4*b)+initial[7*b:]
    if not seq:return base
    if what=="skip":
        for i in range(1,seq+1):
            base+=bytes((-len(base))%b+5*b)+shake_256(b"write"+bytes([i])).digest(b+37)
        return base
    steps=dict(data=0,grow=111,append=b+111,shrink=-b-111,reduce=-b-111)
    length=size+seq*steps[what]
    if what=="shrink":return base[:length]
    return base[:7*b]+shake_256(b"write"+bytes([seq])).digest(length)[7*b:]


HOLES="post-unlink interior holes"


def legacy(paths,kind,raw,truth,tag='ET03l'):
    if not paths:return
    evidence,runner,exe=paths
    assert digest(exe.read_bytes())==OLD
    with TemporaryDirectory(dir=evidence) as td:
        img=store_image(Path(td),"input",raw,truth,sparse=True)
        union=set()
        for mode in MODES:
            out=run_one(img,"earlier-"+mode,[runner,exe,"--"+mode,"$OUT","$INPUT"],truth,
                        lambda name:not name.endswith((".json",".jsonl",".log",".csv")),create=True)
            assert out["exit"]==0
            good=set(out["confirmed"])
            union.update(good)
            unconfirmed=[x for x in out["items"] if x.get("role")=="payload"
                         and not x.get("alias") and not x.get("matches")]
            for entry in unconfirmed:
                print(tag,"unconfirmed",kind,mode,entry["length"],flush=True)
            print(tag,"legacy",kind,mode,len(good),int("large" in good),flush=True)
        assert union<=truth.keys()
        print(tag,"union",kind,len(union),int("large" in union),flush=True)
        return union


def holes(rows):
    result=[]
    end=0
    for pos,_,length in rows:
        assert pos>=end
        if pos>end:result.append((end,pos-end))
        end=pos+length
    return result


def check(exe,what,k,prior,paths):
    kind=f"hole-{what}{k}k"
    raw,ids=snapshot(kind+"-pair")
    assert len(raw)==128<<20
    held,after=raw[:64<<20],raw[64<<20:]
    del raw
    b=k*1024
    truth=originals(kind,b)
    body=truth["large"]=truth_for(what,b)
    key,closed=str(ids["large"]),str(ids["closed"])
    expected=sorted((str(ids[name]),0,v) for name,v in truth.items())
    stages=versions(after,ids,b)
    off,first,change,final,release,pages=stages
    for seq,row in enumerate((first,change,final)):
        spans=extent_rows(after,row[2],b)
        assert 2<=len(spans)<=4
        assert u32(after,row[2]+4)==len(truth_for(what,b,seq))
        count=sum((n+b-1)//b for _,_,n in spans)
        assert u32(after,row[2]+28)==count*(b//512)
        missing=holes(spans)
        assert missing[0]==(3*b,4*b)
        assert len(missing)==(seq+1 if what=="skip" else 1)
    assert sum(n for _,n in missing)==b*(14 if what=="skip" else 4)
    assert all(n%b==0 and pos%b==0 for pos,n in missing)
    for src in (held,after):
        reconstructed=bytearray(len(body))
        for logical,address,n in spans:
            reconstructed[logical:logical+n]=src[address:address+n]
        assert bytes(reconstructed)==body
    with TemporaryDirectory() as td:
        _,_,got=issue(Pair(exe,Path(td),held),(*DEFAULT,"--method","orphan"))
        assert sorted(got)==[v for v in expected if v[0]!=closed]
    with TemporaryDirectory() as td:
        j=Pair(exe,Path(td),after)
        _,r,got=issue(j,DEFAULT)
        assert sorted(got)==expected
        p,r,got=issue(j,(*JOURNAL,"--save-index"))
        assert sorted(got)==expected and r["summary"]["status"]=="completed"
        x,=[v for v in r["candidates"] if v["file"]["key"]["object"]==key]
        assert x["file"]["key"]["snapshot"]==f"jbd2-{final[0]:08x}" and not x["file"].get("links")
        notes={e["check"]:e for e in x["evidence"]}
        for name in (LAYOUT,PROOF,HOLES):
            assert notes[name]["result"]=="matched"
        assert notes["historical ownership"]["result"]=="unknown"
        assert ("intermediate extent versions" in notes)==(what=="reduce")
        assert notes[HOLES]["reason"].startswith(f"{sum(n for _,n in missing)//b} full sparse blocks")
        for runs in (x["content"],x["file"]["runs"]):
            assert [(v["offset"],v["length"]) for v in runs if v["state"]=="known_zero"]==missing,runs
            assert sum(v["length"] for v in runs if v["state"]=="data")==sum(v[2] for v in spans)
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        _,_,got=issue(j,(*JOURNAL,"--from-index",r["summary"]["index_id"],"--object",key))
        assert got==[(key,0,body)]
        assert j.src.read_bytes()==after
    if prior:
        with TemporaryDirectory() as td:
            j=Pair(prior,Path(td),after)
            for args in (DEFAULT,JOURNAL):
                _,_,got=issue(j,args)
                assert sorted(got)==[v for v in expected if v[0]!=key]
        print("ET03l prior",kind,3,4,flush=True)
    if prior and kind=="hole-append2k":
        from extstructure import upgrade
        from orphans import LIVE
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            image=root/"held"
            image.write_bytes(held)
            image.chmod(0o400)
            spec=dict(members=[dict(id="data",path=str(image))],target="data")
            upgrade(exe,prior,root,"ext4",spec,[*truth.values(),LIVE],old_version="24")
            assert image.read_bytes()==held
            print("ET03l versions",24,25,len(truth)+1,flush=True)
    if os.getenv("DRE_RESTART_TEST") and kind=="hole-skip4k":
        restart(exe,after,key,body,truth)
    legacy(paths,kind,after,truth)
    faults(exe,what,kind,after,ids,b,stages,body,spans)
    print("ET03l checked",kind,len(spans),len(missing),len(expected),len(body),
          sum(n for _,n in missing),sum(map(len,truth.values())),flush=True)


def restart(exe,raw,key,body,truth,tag='ET03l'):
    from restart import Job,compare,snapshot as saved
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    with TemporaryDirectory() as td:
        root=Path(td)
        path=root/"image"
        path.write_bytes(raw)
        path.chmod(0o400)
        spec=dict(members=[dict(id="data",path=str(path))],target="data")
        control=None
        for stage in ("run","created","filesystem-batch","published","receipt","index-ready","done"):
            j=Job(exe,worker,root/stage,spec,JOURNAL)
            p=j.plan("--save-index")
            if stage=="run":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            result=j.report(p)
            if control is None:control=result
            compare(control,result)
            assert sorted(j.files(p,result))==sorted(truth.values())
            out=saved(j.output(p))
            j.call("resume",p)
            compare(control,j.report(p))
            assert saved(j.output(p))==out
            fetch=j.plan("--from-index",result["summary"]["index_id"],"--object",key)
            j.call("run",fetch)
            assert j.files(fetch,j.report(fetch))==[body]
        assert path.read_bytes()==raw
        print(tag,"exits",6,len(truth),len(body),flush=True)


def faults(exe,what,kind,after,ids,b,stages,body,spans):
    from ext4 import tool
    from extmeta import fix_inode,put32
    from opened_data import reseal_bitmap
    from releasedmodes import adjust_inode
    key=str(ids["large"])
    off,first,change,final,release,_=stages
    partial=("--allow-partial","--join-fragments")

    def run(raw,*opts):
        with TemporaryDirectory() as td:
            j=Pair(exe,Path(td),raw)
            _,r,got=issue(j,(*JOURNAL,"--object",key,*opts))
            assert all(x[0]==key for x in got) and j.src.read_bytes()==raw
            return [(i,v) for _,i,v in got],r

    if what=="reduce":
        refused=0
        def deny(raw):
            nonlocal refused
            got,r=run(raw,*partial)
            assert not got
            assert not any(e["check"]==HOLES for x in r["candidates"] for e in x["evidence"])
            refused+=1
        for item,field in ((first,64),(change,28),(change,52),(change,56),(change,60),
                           (change,64),(change,68),(change,72),(final,42),(final,64),
                           (release,64),(release,68),(release,72)):
            altered=bytearray(after)
            altered[item[2]+field]^=1
            adjust_inode(altered,ids,b,item[1],off)
            if item==release:
                altered[inode(after,ids["large"])+field]^=1
                fix_inode(altered,ids["large"])
            deny(altered)
        # Both extents are nonempty but collide on the device.
        altered=bytearray(after)
        put32(altered,change[2]+72,u32(after,change[2]+60))
        adjust_inode(altered,ids,b,change[1],off)
        deny(altered)
        for _,addr,n in spans:
            for i in (0,(n-1)//b):
                altered=bytearray(after)
                reseal_bitmap(altered,b,stages,release[0],addr//b,i,False)
                deny(altered)
        assert refused==18
        print("ET03l conflicts",kind,refused,flush=True)
    if what=="skip":
        assert len(spans)==4
        for pos,addr,n in spans[1:]:
            assert n>b
            expected=[(0,body[:pos]),(pos+b,body[pos+b:])]
            gap=("--gap",f"{addr}:{b}")
            got,r=run(after,*partial,*gap)
            assert got==expected,(kind,pos,[(i,len(v)) for i,v in got])
            assert r["summary"]["status"]=="partial"
            assert not run(after,*gap,"--match-sha256",digest(body))[0]
            with TemporaryDirectory() as td:
                path=Path(td)/"busy"
                path.write_bytes(after)
                tool("debugfs","-w","-R",f"setb {addr//b}",path)
                got,r=run(path.read_bytes(),*partial)
                assert got==expected
        assert run(after,"--match-sha256",digest(body))[0]==[(0,body)]
        altered=bytearray(after)
        altered[spans[-1][1]+11]^=1
        assert not run(altered,"--match-sha256",digest(body))[0]
        print("ET03l boundaries",kind,3,3,3,2,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    args=[Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0,1,3,4)
    prior=args.pop(0) if len(args) in (1,4) else None
    for what in KINDS:
        for k in (1,2,4):
            check(exe,what,k,prior,args)

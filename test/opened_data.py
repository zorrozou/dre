"""ET03j. Two writes or shrinks to ordinary data after the last unlink."""
from hashlib import shake_256
from pathlib import Path
from tempfile import TemporaryDirectory
import sys

from acceptance import digest
from baseline import run_one, store_image
from extmeta import fix_inode, crc, inode, put16, put32, seed, u16, u32
from extstructure import upgrade
from heldmodes import MODES, OLD, originals
from orphans import LIVE, snapshot
from preview import Pair
from releasedmodes import JOURNAL, adjust_inode, issue, retained, update
from xfsphases import require_lab

KINDS = ("data", "grow", "append", "shrink", "reduce")
DEFAULT = ("--driver", "ext4")
PROOF = "post-unlink extent version"


def earlier(paths,kind,raw,truth):
    if not paths:
        return
    evidence,runner,old=paths
    assert digest(old.read_bytes())==OLD
    with TemporaryDirectory(dir=evidence) as td:
        img=store_image(Path(td),"input",raw,truth,sparse=True)
        for mode in MODES:
            result=run_one(img,"previous-"+mode,[runner,old,"--"+mode,"$OUT","$INPUT"],truth,
                           lambda s:not s.endswith((".csv",".json",".jsonl",".log")),create=True)
            actual=set(result["confirmed"])
            assert result["exit"]==0 and actual<=truth.keys()
            if mode=="journal":
                assert truth.keys()-{"large"}<=actual
            else:
                assert not actual
            print("ET03j legacy",kind,mode,len(actual),int("large" in actual),flush=True)


def versions(raw,ids,b):
    target,off=divmod(inode(raw,ids["large"]),b)
    pages=retained(raw,b)
    slots=sorted((s,record,record[2]+off) for (s,no),record in pages.items() if no==target)
    rows=[row for row in slots if u16(raw,row[2]+26)==0 and u32(raw,row[2]+4)>0]
    assert len(rows)>=3
    first=rows[0]
    initial=u32(raw,first[2]+36)
    change=next(row for row in rows if u32(raw,row[2]+36)>initial)
    final=rows[-1]
    release=next(row for row in slots if row[0]>final[0])
    assert first[0]<change[0]<final[0]<release[0]
    assert u32(raw,release[2]+4)==0
    assert u32(raw,release[2]+36)==u32(raw,final[2]+36)>u32(raw,change[2]+36)
    return off,first,change,final,release,pages


def reseal_bitmap(buf,b,stages,revision,start,count,used):
    # Falsify the ownership of one block in a committed bitmap and renew
    # both layers of checksums. Preserve the descriptor's local free count.
    pages=stages[-1]
    first=u32(buf,1044)
    bpg=u32(buf,1056)
    group,index=divmod(start+count-first,bpg)
    width=u16(buf,1024+254)
    assert width==64 and (group+1)*width<=b
    page=first+1
    directory=pages[revision,page]
    at=directory[2]+group*width
    bitmap=pages[revision,u32(buf,at)]
    pos=bitmap[2]+index//8
    bit=1<<(index%8)
    assert bool(buf[pos]&bit)==used
    buf[pos]^=bit
    count=u16(buf,at+12)
    put16(buf,at+12,count+(1 if used else -1))
    mark=crc(buf[bitmap[2]:bitmap[2]+bpg//8],seed(buf))
    put16(buf,at+24,mark&65535)
    put16(buf,at+56,mark>>16)
    put16(buf,at+30,0)
    start=crc(group.to_bytes(4,"little"),seed(buf))
    put16(buf,at+30,crc(buf[at:at+width],start)&65535)
    update(buf,b,bitmap)
    update(buf,b,directory)


def mutations(raw,ids,b,stages):
    off,first,change,final,release,_=stages
    for name,item,field in (
            ("uid",change,2),("counter",change,36),("birth",change,144),("clock",final,136),
            ("mapping",change,60),("length",change,56),("flags",change,32),("links",change,26),
            ("blocks",change,28),("depth",final,46),("external",final,104),("start",first,52),
            ("terminal-count",release,36),("terminal-fork",release,60)):
        buf=bytearray(raw)
        if name=="clock":
            for pos in (16,136):
                put32(buf,item[2]+pos,u32(raw,change[2]+pos))
        else:
            buf[item[2]+field]^=1
        adjust_inode(buf,ids,b,item[1],off)
        if item==release:
            home=inode(raw,ids["large"])
            buf[home+field]^=1
            fix_inode(buf,ids["large"])
        yield name,buf
    start=u32(raw,final[2]+60)
    for label,item,delta,used in (
            ("lost-core",change,1,True),("first-cut",change,u16(raw,change[2]+56),False),
            ("second-cut",final,u16(raw,final[2]+56),False),("never-freed",release,1,False)):
        buf=bytearray(raw)
        reseal_bitmap(buf,b,stages,item[0],start,delta,used)
        yield label,buf


def controls(exe,kind,later,ids,b,stages,body,place,others):
    key=str(ids["large"])
    def run(raw,*args):
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),raw)
            _,r,got=issue(j,(*JOURNAL,*args))
            if "--object" not in args and "--match-sha256" not in args:
                assert (str(ids["closed"]),0,shake_256(b"closed").digest(3431)) in got
            assert all(row in others or row[0]==key for row in got)
            assert j.src.read_bytes()==raw
            return [(off,v) for n,off,v in got if n==key],r
    if kind.startswith("reduce"):
        total=0
        for label,buf in mutations(later,ids,b,stages):
            print("ET03j change",kind,label,flush=True)
            got,r=run(buf,"--allow-partial")
            assert not got and not any(e["check"]==PROOF for c in r["candidates"] for e in c["evidence"]),label
            total+=1
        assert total==18
        print("ET03j withheld",kind,total,flush=True)
    if not kind.startswith("append"):
        return
    at=place+7*b
    partial=("--allow-partial","--join-fragments")
    expected=[(0,body[:7*b]),(8*b,body[8*b:])]
    assert run(later,*partial,"--gap",f"{at}:{b}")[0]==expected
    damaged=bytearray(later)
    damaged[at+11]^=1
    assert run(later,"--match-sha256",digest(body))[0]==[(0,body)]
    assert not run(damaged,"--match-sha256",digest(body))[0]
    with TemporaryDirectory() as t:
        from ext4 import tool
        image=Path(t)/"busy"
        image.write_bytes(damaged)
        tool("debugfs","-w","-R",f"setb {at//b}",image)
        assert run(image.read_bytes(),*partial)[0]==expected
    print("ET03j controls",kind,2,2,flush=True)


def check(exe,what,k,prior,paths,controls=None):
    kind=f"{what}{k}k"
    raw,ids=snapshot(kind+"-pair")
    assert len(raw)==128<<20
    held,later=raw[:64<<20],raw[64<<20:]
    del raw
    b=1024*k
    assert 1024<<u32(later,1048)==b
    step={"data":0,"grow":111,"append":b+111,"shrink":-b-111,"reduce":-b-111}[what]
    body=shake_256(b"large" if what=="shrink" else b"write\x02").digest(161201+step*2)
    truth=originals(kind,b)
    truth["large"]=body
    key=str(ids["large"])
    expected=sorted((str(ids[name]),0,v) for name,v in truth.items())
    others=[row for row in expected if row[0]!=key]
    stages=versions(later,ids,b)
    _,first,change,final,release,_=stages
    place=u32(later,final[2]+60)*b
    assert u16(later,final[2]+42)==1 and u16(later,final[2]+58)==0
    assert u32(later,final[2]+4)==len(body)
    assert later[place:place+len(body)]==body==held[place:place+len(body)]
    assert u32(later,change[2]+4)==161201+step
    for a,z in ((first,change),(change,final)):
        assert u32(later,z[2]+36)-u32(later,a[2]+36)==(2 if what=="reduce" else 1)
    earlier(paths,kind,later,truth)
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),held)
        _,_,opened=issue(j,(*DEFAULT,"--method","orphan"))
        assert sorted(opened)==[v for v in expected if v[0]!=str(ids["closed"])]
    if prior:
        with TemporaryDirectory() as tmp:
            j=Pair(prior,Path(tmp),later)
            for opts in (DEFAULT,JOURNAL):
                _,r,got=issue(j,opts)
                assert sorted(got)==others and r["summary"]["status"]=="partial"
        print("ET03j prior",kind,3,3,flush=True)
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),later)
        _,r,got=issue(j,DEFAULT)
        assert sorted(got)==expected and r["summary"]["status"]=="completed"
        p,r,got=issue(j,(*JOURNAL,"--save-index"))
        assert sorted(got)==expected and r["summary"]["status"]=="completed"
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        c,=[v for v in r["candidates"] if v["file"]["key"]["object"]==key]
        assert c["file"]["key"]["snapshot"]==f"jbd2-{final[0]:08x}" and not c["file"].get("links")
        run,=c["file"]["runs"]
        assert run==dict(offset=0,length=len(body),physical=place,state="data",member="data")
        checks={v["check"]:v for v in c["evidence"]}
        assert checks[PROOF]["result"]=="matched" and "2 version changes" in checks[PROOF]["reason"]
        assert checks["historical ownership"]["result"]=="unknown"
        assert ("intermediate extent versions" in checks)==(what=="reduce")
        idx=r["summary"]["index_id"]
        _,_,got=issue(j,(*JOURNAL,"--from-index",idx,"--object",key))
        assert got==[(key,0,body)]
        assert j.src.read_bytes()==later
    if controls:
        controls(exe,kind,later,ids,b,stages,body,place,others)
    if prior and kind=="append2k":
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            image=root/"held"
            image.write_bytes(held)
            image.chmod(0o400)
            spec=dict(members=[dict(id="data",path=str(image))],target="data")
            upgrade(exe,prior,root,"ext4",spec,[*truth.values(),LIVE],old_version="21")
            assert image.read_bytes()==held
    print("ET03j checked",kind,3,4,len(body),sum(map(len,truth.values())),flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    args=[Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0,1,3,4)
    prior=args.pop(0) if len(args) in (1,4) else None
    for what in KINDS:
        for k in (1,2,4):
            check(exe,what,k,prior,args,controls)

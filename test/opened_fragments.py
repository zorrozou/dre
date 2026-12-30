"""ET03k. Multi-extent, multi-group edits through last close."""
from hashlib import shake_256
from pathlib import Path
from tempfile import TemporaryDirectory
import sys

from acceptance import digest
from baseline import run_one, store_image
from extmeta import fix_inode, inode, put32, u16, u32
from heldmodes import MODES, OLD, originals
from opened_data import DEFAULT, KINDS, PROOF, reseal_bitmap, versions
from orphans import snapshot
from preview import Pair
from releasedmodes import JOURNAL, adjust_inode, be, issue, physical_pages
from xfsphases import require_lab

LAYOUT = "post-unlink extent layout"


def earlier(paths,kind,raw,truth,tag="ET03k"):
    if not paths:
        return
    evidence,runner,old=paths
    assert digest(old.read_bytes())==OLD
    with TemporaryDirectory(dir=evidence) as td:
        img=store_image(Path(td),"input",raw,truth,sparse=True)
        union = set()
        for mode in MODES:
            result=run_one(img,"previous-"+mode,[runner,old,"--"+mode,"$OUT","$INPUT"],truth,
                           lambda s:not s.endswith((".csv",".json",".jsonl",".log")),create=True)
            actual=set(result["confirmed"])
            assert result["exit"]==0 and actual<=truth.keys()
            union.update(actual)
            print(tag,"legacy",kind,mode,len(actual),int("large" in actual),flush=True)
        print(tag,"union",kind,len(union),int("large" in union),flush=True)
        return union


def extent_rows(raw, at, block):
    count = u16(raw,at+42)
    assert 0 < count <= 4 and u16(raw,at+46)==0
    out = []
    for i in range(count):
        r = at+52+12*i
        pos = u32(raw,r)*block
        length = u16(raw,r+4)*block
        address = (u32(raw,r+8)+(u16(raw,r+6)<<32))*block
        assert length and address
        out.append((pos, address, min(length, u32(raw,at+4)-pos)))
    return out


def revoked(raw, b, stages, no):
    # Read the raw 32/64-bit revoke payload independently of the driver.
    pages = physical_pages(raw)
    base = pages[0]*b
    width = 8 if be(raw,base+40)&2 else 4
    at, off = divmod(inode(raw,no),b)
    linked = [(seq, r[2]+off) for (seq,n),r in stages[-1].items()
              if n==at and u32(raw,r[2]+off+4)>0 and u16(raw,r[2]+off+26)]
    seq, row = max(linked)
    (_,address,length), = extent_rows(raw,row,b)
    assert length == 3431
    hits = []
    for p in pages[1:be(raw,base+88)]:
        pos = p*b
        if be(raw,pos)!=0xc03b3998 or be(raw,pos+4)!=5 or be(raw,pos+8)<=seq:
            continue
        end = be(raw,pos+12)
        assert 16 <= end <= b-4 and (end-16)%width==0
        for i in range(pos+16,pos+end,width):
            if int.from_bytes(raw[i:i+width],"big")==address//b:
                hits.append(be(raw,pos+8))
    if not hits:
        return None
    assert len(hits)==1 and length < b
    return address,hits[0]


def check(exe, what, k, prior, paths, controls=None):
    kind=f"multi-{what}{k}k"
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
    closed=str(ids["closed"])
    expected=sorted((str(ids[name]),0,v) for name,v in truth.items())
    stages=versions(later,ids,b)
    _,first,change,final,release,_=stages
    spans=extent_rows(later,final[2],b)
    assert len(spans) in (3,4)
    groups={(p//b-u32(later,1044))//u32(later,1056) for _,p,_ in spans}
    assert len(groups)>=1 and len(groups)<=4
    assert spans[2][1] < spans[0][1] < spans[1][1]
    assert len(extent_rows(later,first[2],b))==3
    assert u32(later,final[2]+4)==len(body)
    for src in (held,later):
        assert b"".join(src[off:off+n] for _,off,n in spans)==body
    assert u32(later,change[2]+4)==161201+step
    for a,z in ((first,change),(change,final)):
        assert u32(later,z[2]+36)-u32(later,a[2]+36)==(2 if what=="reduce" else 1)

    conflict=revoked(later,b,stages,ids["closed"])
    plain=[v for v in expected if not conflict or v[0]!=closed]
    others=[v for v in plain if v[0]!=key]
    baseline=earlier(paths,kind,later,truth)
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),held)
        _,_,opened=issue(j,(*DEFAULT,"--method","orphan"))
        assert sorted(opened)==[v for v in expected if v[0]!=closed]
    if prior:
        with TemporaryDirectory() as tmp:
            j=Pair(prior,Path(tmp),later)
            for opts in (DEFAULT,JOURNAL):
                _,r,got=issue(j,opts)
                assert sorted(got)==others and r["summary"]["status"]=="partial"
        print("ET03k prior",kind,len(others),len(others),flush=True)
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),later)
        _,r,got=issue(j,DEFAULT)
        assert sorted(got)==plain and r["summary"]["status"]=="completed"
        p,r,got=issue(j,(*JOURNAL,"--save-index"))
        assert sorted(got)==plain and r["summary"]["status"]=="completed"
        labels={str(ids[name]):name for name in truth}
        delivered={labels[no] for no,_,data in got if data==truth[labels[no]]}
        matched_names=delivered.copy()
        assert j.run(p,"resume")["receipts"]==r["receipts"]
        c,=[v for v in r["candidates"] if v["file"]["key"]["object"]==key]
        assert c["file"]["key"]["snapshot"]==f"jbd2-{final[0]:08x}" and not c["file"].get("links")
        assert c["file"]["runs"]==[dict(offset=a,length=n,physical=p,state="data",member="data") for a,p,n in spans]
        checks={v["check"]:v for v in c["evidence"]}
        assert checks[PROOF]["result"]=="matched" and "2 version changes" in checks[PROOF]["reason"]
        assert checks[LAYOUT]["result"]=="matched"
        assert checks["historical ownership"]["result"]=="unknown"
        assert ("intermediate extent versions" in checks)==(what=="reduce")
        idx=r["summary"]["index_id"]
        _,_,got=issue(j,(*JOURNAL,"--from-index",idx,"--object",key))
        assert got==[(key,0,body)]
        if conflict:
            at,seq=conflict
            assert later[at:at+3431]==truth["closed"]
            other,=[v for v in r["candidates"] if v["file"]["key"]["object"]==closed]
            notes={v["check"]:v for v in other["evidence"]}
            assert other["disposition"]=="withheld" and not other["file"].get("links")
            assert other["file"]["require_digest"] and other["file"]["status"]=="historical"
            assert notes["revoked data match"]["result"]=="conditional"
            assert f"block {at//b} revoked in transaction {seq}" in notes["journal data revocation"]["reason"]
            _,_,matched=issue(j,(*JOURNAL,"--from-index",idx,"--match-sha256",digest(truth["closed"])))
            assert matched==[(closed,0,truth["closed"])]
            matched_names.add(labels[matched[0][0]])
        assert j.src.read_bytes()==later
    assert matched_names==set(truth)
    if baseline is not None:
        assert baseline<=matched_names and baseline-delivered<={"closed"}
        print("ET03k compared",kind,len(baseline),len(baseline-delivered),len(baseline-matched_names),flush=True)
    if controls:
        controls(exe,kind,later,ids,b,stages,body,spans,conflict,truth["closed"])
    print("ET03k checked",kind,len(spans),len(groups),len(plain),int(bool(conflict)),len(body),sum(map(len,truth.values())),flush=True)


def controls(exe,kind,raw,ids,b,stages,body,spans,conflict,closed):
    large_id, closed_id = str(ids["large"]), str(ids["closed"])
    off, first, change, final, release, _ = stages

    def run(data, key, *opts):
        with TemporaryDirectory() as td:
            j = Pair(exe,Path(td),data)
            _, report, got = issue(j,(*JOURNAL,"--object",key,*opts))
            assert all(name==key for name, _, _ in got)
            assert j.src.read_bytes()==data
            return [(pos,v) for _,pos,v in got],report

    def mark_busy(at):
        from ext4 import tool
        with TemporaryDirectory() as td:
            p=Path(td)/"busy"
            p.write_bytes(raw)
            tool("debugfs","-w","-R",f"setb {at//b}",p)
            return p.read_bytes()

    partial=("--allow-partial","--join-fragments")
    if "reduce" in kind:
        counter=0
        def reject(buf):
            nonlocal counter
            got,r=run(buf,large_id,*partial)
            assert not got
            assert not any(e["check"]==LAYOUT for c in r["candidates"] for e in c["evidence"])
            counter+=1
        for item,field in ((first,72),(change,64),(change,68),(change,72),
                           (change,76),(change,80),(final,84),(final,42),
                           (release,64),(release,68),(release,84),(release,96)):
            buf=bytearray(raw)
            buf[item[2]+field]^=1
            adjust_inode(buf,ids,b,item[1],off)
            if item==release:
                buf[inode(raw,ids["large"])+field]^=1
                fix_inode(buf,ids["large"])
            reject(buf)
        for start in (60,72):
            buf=bytearray(raw)
            put32(buf,change[2]+84,u32(raw,change[2]+start))
            adjust_inode(buf,ids,b,change[1],off)
            reject(buf)
        for _,p,_ in spans:
            buf=bytearray(raw)
            reseal_bitmap(buf,b,stages,release[0],p//b,0,False)
            reject(buf)
        assert counter==17
        print("ET03k refused",kind,counter,flush=True)

    if "append" in kind:
        for logical,physical,n in (spans[1],spans[2]):
            assert n>=2*b
            expected=[(0,body[:logical]),(logical+b,body[logical+b:])]
            got,_=run(raw,large_id,*partial,"--gap",f"{physical}:{b}")
            assert got==expected
            got,_=run(mark_busy(physical),large_id,*partial)
            assert got==expected
        assert run(raw,large_id,"--match-sha256",digest(body))[0]==[(0,body)]
        damaged=bytearray(raw)
        damaged[spans[2][1]+7]^=1
        assert not run(damaged,large_id,"--match-sha256",digest(body))[0]
        print("ET03k boundary",kind,2,2,2,flush=True)

    if not conflict:
        return
    at,seq=conflict
    allow=("--match-sha256",digest(closed))
    assert run(raw,closed_id,*allow)[0]==[(0,closed)]
    assert not run(raw,closed_id,*partial)[0]
    assert not run(raw,closed_id,"--match-sha256",digest(closed[:-1]))[0]
    assert not run(raw,closed_id,*allow,"--directory","absent")[0]
    assert not run(raw,closed_id,*allow,"--gap",f"{at+13}:1","--allow-partial")[0]
    assert not run(mark_busy(at),closed_id,*allow)[0]
    buf=bytearray(raw)
    buf[at+15]^=1
    assert not run(buf,closed_id,*allow)[0]
    buf=bytearray(raw)
    # Change a retained copy of the cleared inode table, keeping the
    # journal and inode checksum layers intact.
    inode_page, within=divmod(inode(raw,ids["closed"]),b)
    row=stages[-1][release[0],inode_page]
    buf[row[2]+within+2]^=1
    adjust_inode(buf,ids,b,row,within,"closed")
    assert not run(buf,closed_id,*allow)[0]
    print("ET03k revoked",kind,len(closed),1,7,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve()
    args=[Path(s).resolve(strict=True) for s in sys.argv[2:]]
    assert len(args) in (0,1,3,4)
    prior=args.pop(0) if len(args) in (1,4) else None
    for what in KINDS:
        for k in (1,2,4):
            check(exe,what,k,prior,args,controls)

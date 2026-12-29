"""XF04c. Find detached XFS records when their log addresses are unavailable."""
import argparse
from contextlib import contextmanager
from hashlib import sha256
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

from restart import Job
from xfsdatareleased import check_content, legacy, originals
from xfsdevices import create, listing, require_lab, spec, trial, write_at
from xfsfragmented import gaps, pieces
from xfsrefcount import read_at, reseal
from xfsreleased import historical, numbers, restart

MODE = ("--method","physical-search")
PART = (*MODE,"--allow-partial")
JOIN = (*PART,"--join-fragments")
BOTH = (*JOIN,"--method","residue-trim")
RAW = (*JOIN,"--method","residue")


def log_extent(image,*,expected_block=4096):
    b = read_at(image,0,512)
    def rd(index,n):
        return int.from_bytes(b[index:index+n],"big")
    encoded = rd(48,8)
    block = rd(4,4)
    group,relative = divmod(encoded,1 << b[124])
    pos = (group*rd(84,4)+relative)*block
    size = rd(96,4)*block
    assert block == expected_block and block in (1024,4096) and 0 < pos < pos+size <= image.stat().st_size
    assert read_at(image,pos,4) == bytes.fromhex("feedbabe")
    return dict(offset=pos,length=size)


def blank_copy(source,root,log):
    # Materialize the same absence for programs that cannot consume a
    # logical member with declared gaps. Never edit the original image.
    root.mkdir()
    image = root/"image"
    subprocess.run(["cp","--sparse=always","--reflink=never","--",source,image],check=True)
    assert source.stat().st_ino != image.stat().st_ino and not source.stat().st_mode & 0o222
    image.chmod(0o600)
    try:
        with image.open("r+b") as f:
            f.seek(log["offset"])
            for at in range(0,log["length"],1<<20):
                f.write(bytes(min(1<<20,log["length"]-at)))
    finally:
        image.chmod(0o400)
    assert read_at(source,log["offset"],4)==bytes.fromhex("feedbabe")
    return image


@contextmanager
def alternate(image,n,edit):
    pos=n*512
    saved=read_at(image,pos,512)
    row=bytearray(saved)
    edit(row)
    reseal(row,100)
    try:
        write_at(image,pos,row)
        yield
    finally:
        write_at(image,pos,saved)
        assert read_at(image,pos,512)==saved


def conflict(exe,root,truth,indexed):
    image=root/"image"
    doc=spec(root,None)
    missing=set(truth)-indexed
    n,other=sorted(i for i in missing if len(truth[i][0])==1)[:2]
    base=min(indexed)
    def redirect(block,count=18):
        def update(row):
            assert row[5]==2 and block>0
            row[176:192]=(block<<21|count).to_bytes(16,"big")
            if count!=18 and row[2]&128:
                row[56:64]=(count*4096).to_bytes(8,"big")
                row[64:72]=count.to_bytes(8,"big")
        return update
    def block(no):
        return truth[no][0][0][1]//4096
    assert block(n)!=block(other)!=block(base)
    def check(lost):
        r,b=trial(exe,root,doc,*BOTH)
        check_content(r,b,set(truth)-lost,truth)
    for target in (other,base):
        with alternate(image,n,redirect(block(target))):
            check({n,target})
    # A re-sealed record may not expose a different detached group,
    # the allocation header, a live inode range or the internal log.
    for origin in (n,base):
        with alternate(image,origin,redirect(1408//8,1)):
            check({origin})
    for start in (1,128//8,131077):
        with alternate(image,n,redirect(start,1)):
            check({n})
    # Redirect exactly one segment, keeping the other disjoint.
    segmented = min(i for i in missing if len(truth[i][0])==2)
    runs,body = truth[segmented]
    first=runs[0][2]
    assert first==8*4096
    with alternate(image,n,redirect(block(segmented),first//4096)):
        r,b=trial(exe,root,doc,*JOIN,"--object",str(segmented))
        assert b==[body[first:]]
        item,=r["candidates"]
        receipt,=r["receipts"]
        assert item["grade"]=="partial" and item["readable"]==len(body)-first
        assert receipt["logical"]==dict(offset=first,length=len(body)-first)
        assert receipt["verified"] and receipt["sha256"]==sha256(b[0]).hexdigest()
        assert item["file"]["runs"][0]["state"]=="missing"
        assert item["file"]["runs"][1]["physical"]==runs[1][1]
    print("XF04c overlap",first,len(body)-first,flush=True)
    check(set())
    print("XF04c conflicts",2,5,240,flush=True)

def budget(exe,root,doc,expected):
    args=("--driver","xfs",*MODE)
    job=Job(exe,None,root/"budget",doc,args)
    plan=job.plan("--list-only")
    job.call("run",plan)
    r=job.report(plan)
    used=r["summary"]["read_bytes"]
    assert numbers(r)==expected and not r.get("receipts") and not list(job.out.iterdir())
    cap=used-(4<<20)
    assert cap>0
    limit=job.plan("--list-only","--max-read",str(cap))
    job.call("run",limit,fail=True)
    restricted=job.report(limit)
    assert restricted["summary"]["read_bytes"]<=cap
    assert not restricted.get("receipts") and not restricted.get("candidates")
    assert not list(job.out.iterdir())
    print("XF04c budget",len(expected),used,cap,restricted["summary"]["read_bytes"],flush=True)


def damage(exe,root,doc,truth,missing):
    n=min(missing)
    image=root/"image"
    raw=read_at(image,n*512,512)
    assert int.from_bytes(raw[152:160],"big")==n and raw[4]==3
    def check(variant,exclude):
        r,data=trial(exe,root,variant,*JOIN)
        check_content(r,data,missing-exclude,truth)
    for offset in (5,19,71,95,119,151,159,175,191):
        def damage_one(row):
            if offset in (19,95,119,151):
                length={19:4,95:4,119:8,151:8}[offset]
                row[offset-length+1:offset+1]=bytes(length)
            else:
                row[offset]^=1
        with alternate(image,n,damage_one):
            check(doc,{n})
    try:
        bad=bytearray(raw)
        bad[100]^=1
        write_at(image,n*512,bad)
        check(doc,{n})
    finally:
        write_at(image,n*512,raw)
    # Simultaneous loss of both leading signatures must not conceal
    # the remaining valid slots. This is real damage on a private copy.
    assert n%64==0
    lead={i:read_at(image,i*512,512) for i in (n,n+32)}
    try:
        for i in lead:
            write_at(image,i*512,b"\0")
        check(doc,set(lead))
        print("XF04c second headers",len(missing)-len(lead),flush=True)
    finally:
        for i,row in lead.items():
            write_at(image,i*512,row)
    # The other 32 slots remain discoverable with the first probe
    # missing. A lone intact slot cannot establish its own cluster.
    for at,size,lost in ((n*512,1,1),(n*512,31*512,32),(n*512,32*512,32),(n*512,64*512,64)):
        denied=spec(root,None)
        denied["members"][0]["gaps"]=[dict(offset=at,length=size)]
        check(denied,set(range(n,n+lost)))
    check(doc,set())
    print("XF04c damaged",10,4,len(missing)-1,len(missing)-32,len(missing)-64,flush=True)

def grants(exe,root,doc,r,by_id):
    target=r["candidates"][-1]
    expected=by_id[target["id"]]
    for args in (MODE, (*JOIN,"--directory","d"), (*PART,"--match-sha256",sha256(expected).hexdigest())):
        result,none=trial(exe,root,doc,*args)
        assert not none and not result["summary"]["written"]
    for method in ("physical-inodes","physical-search","released","journal","standard","no-log","current","link-target","user-xattr","truncated","v4"):
        listing(exe,root,doc,*MODE,"--method",method,invalid=True)
    print("XF04c grants",3,11,flush=True)


def check(exe,root,mode,tools,prior):
    create(root,mode)
    truth,indexed=originals(root,mode=="xphysmulti")
    missing=set(truth)-indexed
    multi={n for n,(ranges,_) in truth.items() if len(ranges)>1}
    assert len(missing)==181 and len(indexed)==59
    source=root/"image"
    log=log_extent(source)
    gap=spec(root,None)
    gap["members"][0]["gaps"]=[log]
    out,body=trial(exe,root,gap,*JOIN)
    check_content(out,body,missing,truth)
    assert any(i["check"]=="XFS historical log" and i["result"]=="incomplete"
               for i in out["filesystems"][0]["issues"])
    print("XF04c unavailable",mode,len(body),sum(map(len,body)),flush=True)
    root=root/"without-log"
    image=blank_copy(source,root,log)
    doc=spec(root,None)
    if prior:
        listing(prior,root,doc,*MODE,invalid=True)
        report,previous=trial(prior,root,doc,"--method","physical-inodes","--method","residue-trim","--allow-partial","--join-fragments")
        check_content(report,previous,indexed,truth)
        print("XF04c prior",mode,len(previous),flush=True)
    alone,got=trial(exe,root,doc,*JOIN)
    check_content(alone,got,missing,truth)
    by_id=historical(alone,got,"main",physical=True)
    assert alone["summary"]["status"]=="partial"
    for c in alone["candidates"]:
        assert c["file"]["key"]["snapshot"].startswith("physical-search-")
        assert any(v["check"]=="XFS physical search" and v["result"]=="inferred" for v in c["evidence"])
        assert not any(v["check"]=="XFS physical history" for v in c["evidence"])
    report,combined=trial(exe,root,doc,*BOTH)
    check_content(report,combined,set(truth),truth)
    for c in report["candidates"]:
        n=int(c["file"]["key"]["object"])
        assert c["grade"]=="partial" and not c["file"].get("links")
        assert any(e["check"]=="fragment length" and e["result"]=="estimated" for e in c["evidence"])==(n in indexed)
    print("XF04c blank",mode,len(indexed),len(got),len(combined),sum(map(len,combined)),len(multi),flush=True)
    raw,parts=trial(exe,root,doc,*RAW)
    assert numbers(raw)==set(truth) and len(parts)==len(truth)
    by_candidate={c["id"]:c for c in raw["candidates"]}
    for rec,b in zip(raw["receipts"],parts,strict=True):
        c=by_candidate.pop(rec["candidate_id"])
        n=int(c["file"]["key"]["object"])
        data=truth[n][1]
        if n in indexed:
            at=truth[n][0][0][1]
            assert len(b)==18*4096 and b==read_at(image,at,len(b)) and b.startswith(data)
        else:
            assert b==data
    assert not by_candidate
    print("XF04c padded",mode,len(parts),sum(map(len,parts)),flush=True)
    if tools:
        old=legacy(root,tools,truth,missing,"XF04c")
        union=set.union(*old.values())
        assert set(old)=={"xfsrecover","xfsrecover-go"} and union<=numbers(report)
        print("XF04c comparison",mode,len(union),len(truth)-len(union),len(union-numbers(report)),flush=True)
    if mode=="xphys":
        grants(exe,root,doc,alone,by_id)
        restart(exe,root,doc,alone,by_id,"main",options=PART,physical=True,tag="XF04c")
        budget(exe,root,doc,missing)
    else:
        conflict(exe,root,truth,indexed)
        damage(exe,root,doc,truth,missing)
        pieces(exe,root,doc,truth,missing,args=PART,tag="XF04c")
        gaps(exe,root,truth,multi,args=JOIN,tag="XF04c")


if __name__=="__main__":
    require_lab()
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    parser.add_argument("--tools",type=Path)
    args=parser.parse_args()
    for mode in ("xphys","xphysmulti"):
        with TemporaryDirectory() as temp:
            check(args.exe.resolve(strict=True),Path(temp),mode,args.tools,args.previous)

"""XF04b. Corroborate a former XFS inode location outside today's inobt."""
import argparse
from collections import Counter
from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory

from xfsattrleaf import edit
from xfsdatareleased import check_content, legacy, originals
from xfsdevices import create, listing, require_lab, spec, trial, write_at
from xfsfragmented import gaps, pieces
from xfsrefcount import read_at
from xfsreleased import historical, numbers, restart

MODE=("--method","physical-inodes")
PART=(*MODE,"--allow-partial")
JOIN=(*PART,"--join-fragments")
BOTH=("--method","standard",*JOIN)


def variants(exe,root,doc,truth,missing):
    image=root/"image"
    n=min(missing)
    at=n*512
    raw=read_at(image,at,512)
    assert raw[:2]==b"IN" and raw[5]==2 and int.from_bytes(raw[152:160],"big")==n
    other=missing-{n}

    def one(variant):
        r,data=trial(exe,root,variant,*JOIN)
        check_content(r,data,other,truth)
        assert not any(c["file"]["key"]["object"]==str(n) for c in r["candidates"])
    broken=spec(root,None)
    broken["members"][0]["gaps"]=[dict(offset=at+178,length=1)]
    one(broken)
    faults=[(100,1,False),(2,64),(5,1),(19,3),(63,1),(71,1),(82,255),
            (95,1),(119,1),(151,1),(159,1),(174,1),(187,16),(191,1)]
    for fault in faults:
        with edit(image,at,raw,*fault,checksum=100):
            one(doc)
    assert read_at(image,at,512)==raw
    print("XF04b isolation",len(faults),1,len(other),flush=True)

    # Remove only the former physical copies in our disposable image.
    # The next run must not silently fall back to a log-only result.
    homes=sorted({(n&~63)*512 for n in missing})
    saved={pos:read_at(image,pos,64*512) for pos in homes}
    try:
        for pos in homes:
            write_at(image,pos,bytes(64*512))
        r,data=trial(exe,root,doc,*JOIN)
        assert not data and not numbers(r)
        r,data=trial(exe,root,doc,*BOTH)
        check_content(r,data,set(truth)-missing,truth)
    finally:
        for pos,payload in saved.items():
            write_at(image,pos,payload)
    r,data=trial(exe,root,doc,*JOIN)
    check_content(r,data,missing,truth)
    print("XF04b empty",len(homes),0,len(truth)-len(missing),len(data),flush=True)


def check(exe,root,mode,tools,prior):
    create(root,mode)
    doc=spec(root,None)
    truth,active=originals(root,mode=="xphysmulti")
    missing=set(truth)-active
    multi={n for n,(ranges,_) in truth.items() if len(ranges)>1}
    assert multi<missing and len(active)==59 and len(missing)==181
    if mode=="xphysmulti":
        assert Counter(len(truth[n][0]) for n in multi)=={2:8,3:8,4:8}
    else:
        assert not multi
    if prior:
        listing(prior,root,doc,*MODE,invalid=True)
        base,data=trial(prior,root,doc)
        prior_found=numbers(base)
        assert prior_found and prior_found<=active
        check_content(base,data,prior_found,truth)
        print("XF04b prior",mode,len(data),flush=True)
    base,data=trial(exe,root,doc)
    print("XF04b standard",mode,len(data),sorted(active-numbers(base))[:12],flush=True)
    check_content(base,data,active,truth)
    if prior:
        confirmed={int(c["file"]["key"]["object"]) for c in base["candidates"]
                   if any(x["check"] in ("XFS checkpointed unlink","XFS split unlink") for x in c["evidence"])}
        assert active-prior_found<=confirmed
    alone,got=trial(exe,root,doc,*JOIN)
    print("XF04b detached",mode,len(got),sorted(missing-numbers(alone))[:12],flush=True)
    check_content(alone,got,missing,truth)
    by_id=historical(alone,got,"main",physical=True)
    for c in alone["candidates"]:
        n=int(c["file"]["key"]["object"])
        support={x["check"]:x for x in c["evidence"]}
        assert f"at byte {n*512}," in support["XFS physical inode"]["reason"]
        assert support["XFS physical history"]["result"]=="corroborated"
        assert not c["file"].get("links")
    assert len(by_id)==181 and sum(map(len,got))==12859507
    full,bodies=trial(exe,root,doc,*BOTH)
    check_content(full,bodies,set(truth),truth)
    assert {c["id"] for c in full["candidates"]}==set(by_id)|{c["id"] for c in base["candidates"]}
    combined,again=trial(exe,root,doc,*BOTH,"--method","released")
    check_content(combined,again,set(truth),truth)
    print("XF04b physical",mode,len(data),len(got),len(bodies),sum(map(len,bodies)),len(multi),flush=True)
    if tools:
        matched=legacy(root,tools,truth,missing,"XF04b")
        assert set(matched)=={"xfsrecover","xfsrecover-go"}
        for old in matched.values():
            assert active<=old and old&missing
        union=set.union(*matched.values())
        assert union<=numbers(combined)
        print("XF04b comparison",mode,len(union),len(truth)-len(union),len(union-numbers(combined)),flush=True)
    if mode=="xphysmulti":
        pieces(exe,root,doc,truth,missing,args=PART,tag="XF04b")
        gaps(exe,root,truth,multi,args=JOIN,tag="XF04b")
        return
    target=alone["candidates"][-1]
    for args in (MODE,(*JOIN,"--directory","d"),(*PART,"--match-sha256",sha256(by_id[target["id"]]).hexdigest())):
        r,none=trial(exe,root,doc,*args)
        assert not none and not r["summary"]["written"]
    for method in ("current","no-log","physical-inodes","truncated","v4","user-xattr","link-target"):
        listing(exe,root,doc,*MODE,"--method",method,invalid=True)
    print("XF04b grants",3,7,flush=True)
    restart(exe,root,doc,alone,by_id,"main",options=PART,physical=True)
    variants(exe,root,doc,truth,missing)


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

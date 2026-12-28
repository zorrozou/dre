"""FC07b. Score independently placed originals, not old output names."""
from pathlib import Path
import os
import sys
from tempfile import TemporaryDirectory
from acceptance import digest, record
from baseline import run_one
from freecarves import xfs_files
import binary
import ruleledger


def originals():
    import matroska
    import mp4boxes
    ref=ruleledger.originals()
    order=[13,4,1,5,7,11,12,28,31,19,9,10,20,43]
    cases={f"X{i:03}":ref[f"F{k:03}"] for i,k in enumerate(order,1)}
    cases["X015"]=("mp4",mp4boxes.samples()["basic"])
    cases["X016"]=("mkv",matroska.samples()["checksum"])
    cases["X018"]=("lucene",record())
    assert cases["X011"][1][:2]==b"II" and cases["X012"][1][:2]==b"MM"
    return cases


def free_data(items,shift=0):
    # Additional batches start after the initial 17 positions. Even when
    # an old program reads to the end, keep output under the scoring cap.
    first=0 if "X001" in items else 17
    image,_,base=xfs_files({"regular":b"ordinary unrelated data"},need=1024*(first+len(items)))
    base+=first*(4<<20)
    positions={}
    for i,(key,b) in enumerate(items.items()):
        at=base+(4<<20)*i+shift
        assert len(b)<=1<<20 and image[at:at+len(b)]==bytes(len(b))
        image[at:at+len(b)]=b
        positions[at]=key
    return image,positions


FROZEN={
    "xfsrecover":"2897a73222ffa0dff55e20387c33896a958708f25e96806a02a15f0938cdad89",
    "xfsrecover-go":"e919d0c35b3b5840e722fc597b899c886cc18b983d990d59104562c930bcd413",
}


def legacy(root,image,src,old,*,aligned=False,live=False):
    for name,sha in FROZEN.items():
        assert digest((old/name).read_bytes())==sha
    _,names=ruleledger.register()
    p=root/"data"
    p.write_bytes(image)
    p.chmod(0o400)
    programs={
        "xfs-c":[old/"xfsrecover","-q","-o","$OUT","$INPUT"],
        "xfs-go":[old/"xfsrecover-go","-out","$OUT","$INPUT"]}
    exact={}
    for mode,cmd in programs.items():
        got=run_one(p,mode,cmd,src,lambda rel:rel.startswith(("files/","raw/")))
        assert got["exit"]==0,(mode,got["exit"])
        exact[mode]=set(got["confirmed"])
        also=set()
        padded=set()
        for row in got["items"]:
            if row.get("role")!="payload": continue
            assert "digest" in row
            item=root/mode/"out"/row["name"]
            b=item.read_bytes()
            if aligned and mode=="xfs-c":
                k,=[key for key,value in src.items() if b.startswith(value)]
                assert item.suffix=="."+names[k] and k not in also
                also.add(k)
                if len(b)>len(src[k]) and not any(b[len(src[k]):]): padded.add(k)
            else:
                also.update(k for k,v in src.items() if v in b)
        if live: assert not also
        if aligned and mode=="xfs-c":
            assert also==set(src) and padded==also-exact[mode]
        print("FC07b old",mode,"intact",len(exact[mode]),"contained including intact",len(also),"padded",len(padded),flush=True)
    return exact


def report(exe,old,cases=None):
    if cases is None:
        cases=originals()
    src={k:b for k,(_,b) in cases.items()}
    assert len(src)==len(set(map(digest,src.values())))
    rules=sorted(set(driver for driver,_ in cases.values()))
    result={k:{} for k in cases}
    for layout,shift in (("sector",0),("shift",73)):
        data,positions=free_data(src,shift)
        with TemporaryDirectory() as d:
            exact=legacy(Path(d),data,src,old,aligned=not shift)
        summary,c,r=binary.trial(exe,data,["xfs",*rules],"--free-carves-only")
        assert len(c)==len(r)==len(cases) and summary["status"]=="completed"
        assert summary["written"]==sum(map(len,src.values()))
        by_id={i["candidate_id"]:i for i in r}
        delivered=set()
        for x in c:
            key=positions[x["region"]["offset"]]
            driver,b=cases[key]
            assert key not in delivered and x["driver"]==driver and x["provenance"]=="unknown"
            assert x["carve_space"]["state"]=="free" and x["disposition"]=="complete"
            assert x["region"]["length"]==len(b) and by_id[x["id"]]["sha256"]==digest(b)
            result[key][layout]=[mode for mode,group in exact.items() if key in group]
            delivered.add(key)
        assert delivered==set(src) and all(s<=delivered for s in exact.values())
        print("FC07b free",layout,len(delivered),summary["written"],flush=True)
        del data
    for cut in (False,True):
        mapped(exe,old,cases,src,rules,cut)
    return result


def mapped(exe,old,cases,src,rules,cut):
    items={k:(v[:-1] if cut else v) for k,v in src.items()}
    data,loc,_=xfs_files(items)
    if cut:
        for key,b in src.items():
            # Physically present behind EOF in the same block.
            end=loc[key]+len(b)-1
            assert len(b)%4096!=1
            data[end]=b[-1]
    with TemporaryDirectory() as d:
        old_hits=legacy(Path(d),data,items,old,live=True)
        assert not any(old_hits.values())
    flags=[v for t in rules for v in ("--check-stream",t)]
    summary,c,r=binary.trial(exe,data,["xfs",*rules],"--include-live","--free-carves-only",*flags)
    assert len(r)==len(items) and len(c)==2*len(items)
    assert summary["streams_checked"]==summary["withheld"]==len(items)
    assert summary["written"]==sum(map(len,items.values()))
    positions={v:k for k,v in loc.items()}
    by_id={i["candidate_id"]:i for i in r}
    carved=set()
    mapped=set()
    complete=set()
    for x in c:
        if x["driver"]!="xfs":
            k=positions[x["region"]["offset"]]
            assert k not in carved and x["driver"]==cases[k][0]
            assert x["region"]["length"]==len(src[k]) and x["grade"] in ("verified","structured")
            assert x["carve_space"]["state"]=="used" and x["disposition"]=="withheld"
            assert x["id"] not in by_id
            carved.add(k)
            continue
        k=positions[x["file"]["runs"][0]["physical"]]
        assert k not in mapped and x["file"]["size"]==len(items[k])
        assert by_id[x["id"]]["sha256"]==digest(items[k])
        mapped.add(k)
        records=x["stream_check"].get("records") or []
        assert len(records)<=1
        for row in records:
            assert row["driver"]==cases[k][0] and row["region"]["offset"]==0
            assert row["region"]["length"]<=len(items[k])
            if row["grade"] in ("verified","structured"):
                assert row["region"]["length"]==len(items[k])
                complete.add(k)
    assert mapped==carved==set(items)
    # Dropping the final newline still leaves a complete PDF at %%EOF.
    assert complete==({"X006"} & set(items) if cut else set(items)),complete
    print("FC07b mapped",len(mapped),"cut",cut,"complete streams",len(complete),"separate raw",0,flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    print(report(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve()))

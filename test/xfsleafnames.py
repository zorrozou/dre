"""XF07h. Historical names in a two-page XFS directory with a leaf1 index."""
import argparse
import re
from pathlib import Path

from xfsaliases import CURRENT,FORMER,PAYLOADS,check_report,compare,path_hint,references,saved,scope
from xfsblockaliases import operations,record
from xfsdevices import create,listing,retained_case,require_lab,seal_xlog,spec,trial,write_at
from xfsfinalnames import upgrade
from xfsrefcount import read_at,reseal


def header(buf, parent, *, index):
    marker, offset = (bytes(8)+b"\x3d\xf1", 48) if index else (b"XDD3", 40)
    # Require one actual payload start, not merely one matching prefix
    # in the unfolded sectors or inside an unrelated operation.
    hit, = [(i, stop) for i, stop in operations(buf)
            if stop-i >= 64 and buf[i:i+len(marker)] == marker
            and int.from_bytes(buf[i+offset:i+offset+8], "big") == parent]
    return hit


def faults(exe,root,doc,ids,got,split):
    image=root/"image"
    link,=[v for v in got["raw"]["file"]["links"] if v["path"]=="d/plain"]
    order=int(re.search(r"log record ([0-9a-f]{16}),",link["reason"]).group(1),16)
    at,body,buf,word=record(image,order)
    parent=int(link["parent"])
    page, data_end = header(buf, parent, index=False)
    index, leaf_end = header(buf, parent, index=True)
    name=buf.index(b"plain",page,data_end)
    assert buf[name-1]==5 and int.from_bytes(buf[name-9:name-1],"big")==ids["raw"]
    tag=name-9+24-2
    offset=int.from_bytes(buf[tag:tag+2],"big")
    assert 96<=offset<=4096-24 and offset%8==0
    count=int.from_bytes(buf[index+56:index+58],"big")
    assert 54<count<96
    pos,=[x for x in range(index+64,min(index+64+8*count,leaf_end)-7,8)
          if int.from_bytes(buf[x+4:x+8],"big")==offset//8]
    # Change the leaf, a referenced entry, or a binding field. Recompute
    # the covering log record CRC so that this exercises the name checks.
    changes=[index+i for i in (3,7,9,11,23,47,55,57,59,63)]
    changes.extend([pos+3,pos+6,pos+7])
    changes.extend(page+i for i in (3,15,39,47,49,51,53,55,57,59,71,87))
    changes.extend([name,tag+1])
    assert len(changes)==len(set(changes))==27
    seal=seal_xlog(body)
    for off in changes:
        raw=bytearray(body)
        raw[word(off)]^=1
        seal(raw)
        try:
            write_at(image,at,raw)
            report,bodies=trial(exe,root,doc,"--include-live")
            required=set(got)-({"raw"} if split else set())
            assert sorted(bodies)==sorted(PAYLOADS[k] for k in required),(off,split)
            seen={c["id"]:c for c in report["candidates"]}
            assert set(seen)=={got[k]["id"] for k in required}
            for key in required:
                c=got[key]
                current=seen[c["id"]]
                assert current["content"]==c["content"] and current["grade"]==c["grade"]
                links=current["file"]["links"]
                if key!="raw":
                    assert links==c["file"]["links"],(off,key)
                else:
                    other,=links
                    assert path_hint(other)=="d/raw-ff" and not other["proven"]
                    assert "name_change" not in other and other["visibility"]=="deleted"
        finally:
            write_at(image,at,body)
    report,bodies=trial(exe,root,doc,"--include-live")
    assert check_report(report,bodies,ids,PAYLOADS,leaf=True)==got
    print("XF07h conflicts",len(changes),len(required)*len(changes),int(split),flush=True)


def transition_faults(exe,root,doc,ids,got,witness,dependent):
    image=root/"image"
    parent,={int(v["parent"]) for v in got["raw"]["file"]["links"]}
    stamps=re.findall(r"(?:observations at|rename|unlink) ([0-9a-f]{16})",witness["reason"])
    # The file evidence also includes the last unlink before the directory proof.
    before,middle,after=(int(x,16) for x in stamps[-3:])
    assert before<middle<after
    n=0

    def reject(at,body,bad,missing):
        nonlocal n
        try:
            write_at(image,at,bad)
            r,b=trial(exe,root,doc,"--include-live")
            assert {c["id"] for c in r["candidates"]}=={got[k]["id"] for k in got if k not in missing},(n,missing)
            assert sorted(b)==sorted(v for k,v in PAYLOADS.items() if k not in missing)
            n+=1
        finally:
            write_at(image,at,body)

    for stamp in (before,after):
        at,body,buf,word=record(image,stamp)
        seal=seal_xlog(body)
        page, _ = header(buf, parent, index=False)
        index, leaf_end = header(buf, parent, index=True)
        count=int.from_bytes(buf[index+56:index+58],"big")
        assert 54<count<96
        # Change only the offset of a surviving entry on the page
        # that was not logged. No name bytes exist here to consult.
        slots={int.from_bytes(buf[x+4:x+8],"big"):x
               for x in range(index+64,min(index+64+8*count,leaf_end)-7,8)}
        slot=next(s for s in slots if 520<=s<1000 and (s^1) not in slots)
        for off in (page+47,index+55,slots[slot]+7):
            raw=bytearray(body)
            raw[word(off)]^=1
            seal(raw)
            reject(at,body,raw,{"raw","replace"} if dependent and stamp==before else {"raw"})
    pos=ids["raw"]*512
    slot=read_at(image,pos,512)
    assert slot[:2]==b"IN" and int.from_bytes(slot[152:160],"big")==ids["raw"]
    assert not any(slot[176:])
    for off in (95,119,176,193):
        raw=bytearray(slot)
        raw[off]^=1
        reseal(raw,100)
        reject(pos,slot,raw,{"raw"})
    assert n==10
    r,b=trial(exe,root,doc,"--include-live")
    assert check_report(r,b,ids,PAYLOADS,leaf=True)==got
    print("XF07h transition",n,n*4-3*int(dependent),flush=True)


def other_faults(exe,root,doc,ids,got):
    image=root/"image"
    n=0
    def check(at,body,bad,key,*,live_generation=False):
        nonlocal n
        try:
            write_at(image,at,bad)
            r,b=trial(exe,root,doc,"--include-live")
            # The live generation is part of its candidate ID. Match
            # by inode and bytes when that generation itself is the edit.
            by_number={int(c["file"]["key"]["object"]):c for c in r["candidates"]}
            assert len(r["candidates"])==4 and set(by_number)==set(ids.values())-{ids[key]},(n,key,by_number.keys())
            for label,number in ids.items():
                if label==key:continue
                item=by_number[number]
                if live_generation and label=="new":
                    assert item["id"]!=got[label]["id"]
                    assert item["file"]["status"]=="live" and item["content"]==got[label]["content"]
                else:assert item["id"]==got[label]["id"],(n,label)
            assert sorted(b)==sorted(v for k,v in PAYLOADS.items() if k!=key)
            n+=1
        finally:
            write_at(image,at,body)

    for key in ("old","replace","new"):
        pos=ids[key]*512
        slot=read_at(image,pos,512)
        assert slot[:2]==b"IN" and int.from_bytes(slot[152:160],"big")==ids[key]
        if key!="new":assert not any(slot[176:])
        for off in ((95,151,511) if key=="new" else (95,119,176,193)):
            raw=bytearray(slot)
            raw[off]^=1
            reseal(raw,100)
            check(pos,slot,raw,"replace" if key=="new" else key,live_generation=key=="new" and off==95)

    for key,path in (("old","archive/save"),("old","archive/revised"),("replace","d/target")):
        link,=[l for l in got[key]["file"]["links"] if l["path"]==path]
        parent=int(link["parent"])
        order=int(re.search(r"log record ([0-9a-f]{16}),",link["reason"]).group(1),16)
        at,body,buf,word=record(image,order)
        index, _ = header(buf, parent, index=True)
        raw=bytearray(body)
        raw[word(index+55)]^=1
        seal_xlog(body)(raw)
        check(at,body,raw,key)
    assert n==14
    r,b=trial(exe,root,doc,"--include-live")
    assert check_report(r,b,ids,PAYLOADS,leaf=True)==got
    print("XF07h others",n,n*4,flush=True)


def compare_lists(exe,prior,root,mode):
    create(root,mode)
    ids=references(root)
    doc=spec(root,None)

    def identify(tool):
        r=listing(tool,root,doc,"--include-live")
        objects=[c["file"] for c in r["candidates"] or []]
        by_id={int(o["key"]["object"]):o for o in objects}
        selected={k:by_id[v] for k,v in ids.items() if v in by_id}
        assert len(objects)==len(by_id)==len(selected)
        names={k:{path_hint(v) for v in obj.get("links",[])}
               for k,obj in selected.items() if k in FORMER}
        return selected,names

    first,previous=identify(prior)
    got,names=identify(exe)
    assert CURRENT.keys()<=first.keys()<=got.keys()==ids.keys()
    assert not any(previous.values())
    assert all(names[k]==set(v) for k,v in FORMER.items())
    print("XF07h list",mode,len(first),len(got),sum(map(len,names.values())),flush=True)


def audit(exe,root,mode,prior,tools,*,exports_only=False):
    create(root,mode)
    doc=spec(root,None)
    ids=references(root)
    if tools:compare(root,tools,mode,"XF07h")
    r,b=trial(exe,root,doc,"--include-live")
    got=check_report(r,b,ids,PAYLOADS,leaf=True)
    assert sum(len(got[k]["file"]["links"]) for k in FORMER)==8
    evidence=got["raw"]["file"]["evidence"]
    witness=[e for e in evidence if e["check"]=="XFS linked versions"
             and "leaf1 directory observations" in e["reason"]]
    split=bool(witness)
    if "held" in mode or "last" in mode:assert split
    if split:
        proof,=witness
        assert proof["result"]=="corroborated"
        assert any(e["check"]=="historical ownership" and e["result"]=="unknown" for e in evidence)
        links=got["raw"]["file"]["links"]
        for link in links:
            stamp=re.search(r"log record ([0-9a-f]{16}),",link["reason"]).group(1)
            expected="rename " if path_hint(link)=="d/plain" else "observations at "
            assert expected+stamp in proof["reason"]
    changes={"raw"} if split else set()
    for key,label in (("old","leaf1 two hard links"),("replace","leaf1 pair at")):
        proof=[e for e in got[key]["file"]["evidence"] if e["check"]=="XFS linked versions" and label in e["reason"]]
        if proof:
            assert len(proof)==1 and proof[0]["result"]=="corroborated"
            changes.add(key)
    if "last" in mode:assert changes==set(FORMER)
    before_keys=set(got)-changes
    if prior:
        earlier,files=trial(prior,root,doc,"--include-live")
        first=check_report(earlier,files,ids,before_keys,previous=True,leaf=True)
        assert len(earlier["candidates"])==len(first)
        for k in first:
            a,before=got[k],first[k]
            assert a["id"]==before["id"] and a["grade"]==before["grade"]
            assert a["content"]==before["content"]
            assert a["file"]["runs"]==before["file"]["runs"]
            if k in CURRENT:assert a["file"]["links"]==before["file"]["links"]
        print("XF07h compared",mode,len(first),len(got),sum(map(len,files)),sum(map(len,b)),flush=True)
    print("XF07h complete",mode,len(got),sum(map(len,b)),8,len(changes),flush=True)
    if exports_only:return
    if mode=="xaliasleafheld":
        transition_faults(exe,root,doc,ids,got,witness[0],"replace" in changes)
    if mode=="xaliasleaflast":
        other_faults(exe,root,doc,ids,got)
        scope(exe,root,doc,ids,leaf=True,tag="XF07h")
        saved(exe,root,doc,ids,leaf=True,tag="XF07h")
        if prior:upgrade(exe,prior,root,doc,ids,old="32",tag="XF07h",leaf=True,previous_keys=before_keys)
    if mode in ("xaliasleaf","xaliasleafheld"):
        faults(exe,root,doc,ids,got,split)


if __name__=="__main__":
    require_lab()
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    parser.add_argument("--tools",type=Path)
    paired=parser.add_mutually_exclusive_group()
    paired.add_argument("--list-rounds",type=int)
    paired.add_argument("--export-rounds",type=int)
    args=parser.parse_args()
    repeats=args.list_rounds if args.list_rounds is not None else args.export_rounds
    if repeats is not None and (not 1<=repeats<=100 or not args.previous):
        parser.error("paired rounds require --previous and 1 to 100 rounds")
    for _ in range(repeats or 1):
        for mode in ("xaliasleaf1k","xaliasleaf4k","xaliasleafheld1k","xaliasleafheld4k",
                     "xaliasleaflast1k","xaliasleaflast4k","xaliasleaflast","xaliasleafheld","xaliasleaf"):
            with retained_case(mode) as root:
                exe=args.exe.resolve(strict=True)
                if args.list_rounds:compare_lists(exe,args.previous,root,mode)
                else:audit(exe,root,mode,args.previous,args.tools,exports_only=bool(args.export_rounds))

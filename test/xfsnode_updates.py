"""XF07j. Check later updates without assigning current path authority."""
from pathlib import Path
import argparse
import re

from xfsaliases import FORMER,PAYLOADS,path_hint,references
from xfsdevices import create,require_lab,retained_case,seal_xlog,spec,trial,write_at
from xfsblockaliases import record
from xfsdirnode import objects,unchanged

LATER = {"d/copy":"old","d/revised":"old","d/plain":"raw"}


def later(got):
    stamps = {}
    for path,key in LATER.items():
        hint, = [x for x in got[key]["file"]["links"] if path_hint(x)==path]
        m = re.fullmatch(r"XFS node \(base ([0-9a-f]{16})\) index and data in log record ([0-9a-f]{16}), historical name hint only, ancestors not proven",hint["reason"])
        assert m and not hint["proven"] and "name_change" not in hint
        stamps[path] = tuple(int(v,16) for v in m.groups())
    assert len({start for start,_ in stamps.values()})==1
    order = [at for _,at in stamps.values()]
    assert order==sorted(set(order))
    return stamps


def damage(exe,root,doc,got,ids):
    image = root/"image"
    stamps = later(got)
    parent, = {int(x["parent"]) for k in FORMER for x in got[k]["file"]["links"]
               if path_hint(x) in LATER}
    count,withdrawn,retained = 0,0,0
    for path,(anchor,at) in stamps.items():
        assert anchor<at
        pos,body,buf,word = record(image,at)
        def value(off,n):
            return int.from_bytes(buf[off:off+n],"big")
        name = path.split("/")[1].encode()
        p, = [i for i in range(521,len(buf)-len(name)) if buf[i:i+len(name)]==name
              and buf[i-1]==len(name) and value(i-9,8)==ids[LATER[path]]]
        leaf, = [i for i in range(512,len(buf)-72)
                 if buf[i+8:i+10]==b"\x3d\xff" and value(i+48,8)==parent]
        renew = seal_xlog(body)
        # Keep directory owner, sibling order, tag and assignment tests
        # independent from the containing record's transport checksum.
        for off in (p,leaf+7,leaf+23,leaf+55,leaf+59):
            raw = bytearray(body)
            raw[word(off)] ^= 1
            renew(raw)
            try:
                write_at(image,pos,raw)
                r,b = trial(exe,root,doc,"--include-live")
                output = {int(c["file"]["key"]["object"]):c for c in r["candidates"]}
                mapped = {k:output[n] for k,n in ids.items()}
                assert len(output)==len(r["candidates"])==len(mapped)==5
                assert sorted(b)==sorted(PAYLOADS.values())
                unchanged(got,mapped)
                for key in FORMER:
                    expected = []
                    for hint in got[key]["file"]["links"]:
                        namekey = path_hint(hint)
                        if namekey in LATER and stamps[namekey][1]>=at:
                            withdrawn += 1
                            continue
                        expected.append(hint)
                        retained += 1
                    assert mapped[key]["file"]["links"]==expected,(path,key,off)
                count += 1
            finally:
                write_at(image,pos,body)
    r,b = trial(exe,root,doc,"--include-live")
    assert objects(r,b,ids,PAYLOADS,grown=True)==got
    print("XF07j isolation",count,withdrawn,retained,count*5,flush=True)


def exercise(exe,prior,root,mode):
    create(root,mode)
    ids,doc = references(root),spec(root,None)
    r,b = trial(exe,root,doc,"--include-live")
    got = objects(r,b,ids,PAYLOADS,grown=True)
    stamps = later(got)
    if prior:
        before,files = trial(prior,root,doc,"--include-live")
        known = objects(before,files,ids,PAYLOADS,grown=True,updates=False)
        unchanged(known,got)
        first = sum(len(known[k]["file"]["links"]) for k in FORMER)
        assert first==5
        print("updates prior",mode,first,first+len(stamps),flush=True)
    print("XF07j grow",mode,len(got),sum(map(len,b)),len(stamps),flush=True)
    if mode=="xaliasgrow":
        damage(exe,root,doc,got,ids)


if __name__=="__main__":
    require_lab()
    p = argparse.ArgumentParser()
    p.add_argument("exe",type=Path)
    p.add_argument("--previous",type=Path)
    args = p.parse_args()
    for mode in ("xaliasgrow","xaliasgrow1k","xaliasgrow4k"):
        with retained_case(mode) as root:
            exercise(args.exe.resolve(strict=True),args.previous,root,mode)

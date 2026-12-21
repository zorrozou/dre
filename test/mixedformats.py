"""Spot collisions across format drivers and re-score independent fixture groups."""
import json
import os
from pathlib import Path
from random import Random
import sys
from tempfile import TemporaryDirectory

import binary
import pictures
import ziparchives
import pdfdocs
import elfobjects
import peobjects
import machobjects
from acceptance import digest


def groups():
    thin={str(64 if w else 32)+("-be" if b else "-le"):machobjects.object_file(w,b)
          for w in (False,True) for b in (False,True)}
    thin.update(machobjects.build_go("darwin",["amd64","arm64"]))
    a,b=machobjects.object_file(True,True,901),machobjects.object_file(True,False,902)
    universal={"llvm":machobjects.external(thin),"fat":machobjects.multi([a,b]),
               "fat64":machobjects.multi([a,b,machobjects.object_file(False,False,903)],wide=True,reverse=True)}
    elf={str(64 if w else 32)+("-be" if b else "-le"):elfobjects.obj(w,b)
         for w in (False,True) for b in (False,True)}
    elf.update(elfobjects.native())
    pe={("64" if w else "32")+("-"+tail if tail else ""):peobjects.sample(w,tail)
        for w in (False,True) for tail in [None,"symbols","debug","inside","attributes"]}
    pe.update(peobjects.compiler())
    return [
        ("length",binary.RULES,binary.samples(True)),
        ("image",pictures.RULES,pictures.pictures(True)),
        ("zip",["zip"],ziparchives.originals()),
        ("pdf",["pdf"],pdfdocs.docs(True)),
        ("elf",["elf"],elf),
        ("pe",["pe"],pe),
        ("mach",["macho"],thin),
        ("universal",["macho"],universal),
    ]


def score(exe,suites,legacy):
    with TemporaryDirectory() as tmp:
        total=[0,0,0]
        for label,rules,items in suites:
            root=Path(tmp)/label
            binary.baseline(exe,items,legacy,root,rules,label)
            counts=[]
            for layout in ("sector","shift"):
                hit=set()
                inventories=list((root/layout).glob("old-*/inventory.json"))
                assert len(inventories)==6
                for path in inventories:
                    row=json.loads(path.read_text())
                    assert row["exit"]==0
                    hit.update(row["confirmed"])
                current=json.loads((root/layout/"dre/inventory.json").read_text())
                assert hit<=set(current["confirmed"])==set(items)
                counts.append(len(hit))
            counts.append(len(items))
            total=[n+c for n,c in zip(total,counts)]
            print("FC03 summary",label,*counts)
            if label=="pdf":
                pdfdocs.suffixes(root,items)
        print("FC03 summary all",*total)


def mixed(exe,suites):
    rules=sorted(set(rule for _,rs,_ in suites for rule in rs))
    src={(suite,name):b for suite,_,items in suites for name,b in items.items()}
    truth={(suite,name):rs[0] if len(rs)==1 else name.split("-")[0]
           for suite,rs,items in suites for name in items}
    assert len(src)==113 and len(rules)==13
    for aligned in (False,True):
        image,pos=binary.packed(src,aligned)
        expected={(p,len(src[name]),truth[name],digest(src[name])) for p,name in pos.items()}
        for opts in ([],["--outer-only"]):
            s,c,r=binary.trial(exe,image,rules,*opts)
            byid={x["id"]:x for x in c}
            results=set()
            for rec in r:
                x=byid[rec["candidate_id"]]
                results.add((x["region"]["offset"],x["region"]["length"],x["driver"],rec["sha256"]))
            if not opts:
                for x in c:
                    if x["disposition"]=="withheld":
                        off=x["region"]["offset"]
                        earlier=[k for k in pos if k<=off]
                        prev=max(earlier) if earlier else 0
                        print("FC03 withheld",x["driver"],pos.get(prev),off-prev,x["grade"])
            assert expected<=results,sorted(expected-results)[:3]
            extras=results-expected
            for p,n,kind,h in extras:
                assert kind=="macho" and digest(image[p:p+n])==h
                assert any(pos[k][0]=="universal" and k<p and p+n<=k+len(src[pos[k]]) for k in pos)
            assert len(extras)==(0 if opts else 7) and len(r)==len(results)
            print("FC03 mixed",aligned,opts,len(expected),"locations",len(extras),"nested",len(c)-len(r),"not delivered",s["written"],"bytes")
    noise=Random(98).randbytes((8<<20)+19)
    _,c,r=binary.trial(exe,noise,rules)
    assert not r
    print("FC03 random",len(noise),"bytes",len(c),"candidates",len(r),"delivered")


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or len(sys.argv) not in (2,3):
        raise RuntimeError("isolated remote test lab required")
    suites=groups()
    mixed(sys.argv[1],suites)
    if len(sys.argv)==3:
        score(sys.argv[1],suites,sys.argv[2])

"""Exercise overlapping old rule names on independent CodecUtil envelopes."""
import gzip
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
import binary
import lucene
import ruleledger as r


def envelopes():
    _, names = r.register()
    return {k:lucene.make(name.encode("ascii"),3,bytes([int(k[1:])])*6021)
            for k,name in names.items() if k.startswith("L")}


def prior(legacy, root, data, aligned=True, n=4096):
    raw,offsets=lucene.image_for(data,aligned)
    p,out=root/"source",root/"out"
    p.write_bytes(raw)
    p.chmod(0o400)
    args=[legacy,p,"--recover",out,"--json"]
    if n: args+=["--blocksize",str(n),"--min-conf","0"]
    proc=subprocess.run(args,capture_output=True,timeout=40)
    assert proc.returncode==0 and p.read_bytes()==raw
    facts=[json.loads(row) for row in proc.stdout.splitlines()]
    assert facts[0]["event"]=="summary"
    hits={}
    for row in facts[1:]:
        if "block" not in row: continue
        at=row["block"]*(n or 1024)
        key=offsets.get(at)
        if key is not None:
            assert key not in hits,(key,row["type"])
            hits[key]=row["type"]
    truth={digest(item):k for k,item in data.items()}
    short={digest(item[:-8]):k for k,item in data.items()}
    matched=set()
    prefixes=set()
    for item in out.rglob("*"):
        if item.is_symlink() or not item.is_file(): continue
        value=digest(item.read_bytes())
        if value in truth: matched.add(truth[value])
        if value in short: prefixes.add(short[value])
    return hits,matched,prefixes


LABELS = {
    "F050":"L003", "F051":"L004", "F052":"L005", "F054":"L018",
    "F055":"L021", "F056":"L123", "F057":"L121", "F061":"L058",
}
# Independent extension targets; a generic match is not evidence of
# the corresponding special rule firing in the older binary.
FAMILIES = {
    "F053":"Lucene85FieldsIndexIdx", "F058":"Lucene90DocValuesMetadata",
    "F059":"BlockTreeTermsDict", "F060":"BlockTreeTermsIndex", "F062":"Lucene90PointsFormatData",
}

def positive(legacy):
    data=envelopes()
    _,names=r.register()
    with TemporaryDirectory() as root:
        labels,hits,prefixes=prior(legacy,Path(root),data)
    selected={k:v for k,v in labels.items() if v!="Lucene"}
    assert selected=={assigned:names[k] for k,assigned in LABELS.items()}
    assert prefixes==set(selected) and hits==set(labels)-set(selected) and len(hits)==111
    return {key:("lucene",data[assigned]) for key,assigned in LABELS.items()}


def canonical(exe, legacy, oracle):
    _,registry=r.register()
    src=envelopes()
    values={rkey:lucene.envelope(b)[0] for rkey,b in src.items()}
    assert len(src)==len(set(map(digest,src.values())))==123
    expected={assigned:registry[key] for key,assigned in LABELS.items()}
    for driver,name in FAMILIES.items():
        assert name in values.values() and driver not in LABELS
    with TemporaryDirectory() as tmp:
        p=Path(tmp)
        (p/"names").write_text("\n".join(values[k] for k in sorted(values))+"\n",encoding="ascii")
        lucene.java(oracle.parent,"envelopes",p/"names",p/"data")
        assert {f.name:f.read_bytes() for f in (p/"data").iterdir()}==src
    hints={row["codec"]:row["extension"] for row in json.loads(oracle.read_text())["items"]}
    extensions={key:hints[name] for key,name in values.items()}
    for key,name in FAMILIES.items():
        assert hints[name]==registry[key].split("-")[-1]
    for aligned in (True,False):
        for n in (0,512,1024,2048,4096,65536):
            with TemporaryDirectory() as tmp:
                labels,hits,prefixes=prior(legacy,Path(tmp),src,aligned,n)
                if not aligned or n==65536:
                    assert not labels and not hits and not prefixes
                    continue
                selected={k:v for k,v in labels.items() if v!="Lucene"}
                assert selected==expected and prefixes==set(selected), (n,selected,prefixes)
                assert hits==set(labels)-set(selected)
                assert set(src)-set(labels)=={"L114","L116","L118","L119"}
                for family in FAMILIES.values():
                    assert labels[next(k for k,v in values.items() if v==family)]=="Lucene"
        print("CP03c legacy aligned",aligned,"labels",119 if aligned else 0,
              "exact",111 if aligned else 0,"missing final 8 bytes",8 if aligned else 0,flush=True)
        with TemporaryDirectory() as temp:
            for damage in (False,True):
                _,a,b=lucene.recover(exe,Path(temp)/str(damage),src,extensions,aligned=aligned,damage=damage)
                assert not a and not b
    print("CP03c 123 names, 8 special labels, 5 generic targets, 2 layouts",flush=True)


def variants():
    # Use actual lengths and versions in self-consistent CodecUtil envelopes.
    # A shared prefix is never enough to assert an extension or index type.
    _,nm=r.register()
    labels=[
        ("F053",nm["L015"],29),
        ("F058",nm["L062"],23),
        ("F059","Lucene90"+nm["L055"],16),
        ("F060","Lucene90"+nm["L056"],18),
        ("F062",nm["L093"],17),
    ]
    out={}
    for i,(key,text,length) in enumerate(labels,1):
        seed=(text+"TrialOfSmallCustomType").encode("ascii")
        name=seed[:length]
        version=int.from_bytes(seed[length:length+4],"big")
        assert len(name)==length and 0<version<2**31
        out[key]=lucene.make(name,version,bytes([i])*6021)
    return out


def special(exe,legacy,oracle):
    values=variants()
    _,names=r.register()
    assert set(values)==set(FAMILIES) and len(set(map(digest,values.values())))==5
    with TemporaryDirectory() as tmp:
        p=Path(tmp)
        rows=[lucene.envelope(v) for v in values.values()]
        assert not {name for name,_ in rows}.intersection(names.values())
        (p/"list").write_text("".join(f"{version} {name}\n" for name,version in rows),encoding="ascii")
        lucene.java(oracle.parent,"variants",p/"list",p/"output")
        assert [(p/"output"/f"V{i}").read_bytes() for i in range(1,6)]==list(values.values())
    for aligned in (True,False):
        for n in (0,512,1024,2048,4096,65536):
            with TemporaryDirectory() as tmp:
                labels,raw,short=prior(legacy,Path(tmp),values,aligned,n)
                want={k:names[k] for k in values} if aligned and n!=65536 else {}
                assert labels==want and not raw and short==set(want),(aligned,n,labels,raw,short)
        with TemporaryDirectory() as tmp:
            for damage in (False,True):
                _,inner,extra=lucene.recover(exe,Path(tmp)/str(damage),values,{},aligned=aligned,damage=damage,window=239)
                assert not inner and not extra
    print("CP03d five legacy labels, 2 placements, 6 modes, 5 full footers and 5 rejected corruptions per placement",flush=True)
    return {key:("lucene",data) for key,data in values.items()}


def methods():
    exact=gzip.compress(b"one independent marker\n"*660,mtime=0)
    assert exact[0:3]==b"\x1f\x8b\x08" and b"\x1f\x8b" not in exact[3:]
    return {i:exact[:2]+bytes([i])+exact[3:] for i in range(256)}


def check_methods(exe,legacy):
    data=methods()
    for aligned in (True,False):
        image,offsets=lucene.image_for(data,aligned)
        for n in (0,512,1024,2048,4096,65536):
            with TemporaryDirectory() as d:
                labels,matched,short=prior(legacy,Path(d),data,aligned,n)
                expected={8:"gzip"} if aligned and n!=65536 else {}
                assert labels==expected and matched==set(expected) and not short,(n,aligned,labels,matched)
        _,rows,got=binary.trial(exe,image,["gzip"])
        assert len(rows)==len(got)==1 and rows[0]["grade"]=="verified"
        assert offsets[rows[0]["region"]["offset"]]==8 and got[0]["sha256"]==digest(data[8])
        at=rows[0]["region"]["offset"]
        assert not binary.trial(exe,image,["gzip"],"--gap",f"{at+2}:1")[2]
        assert not binary.trial(exe,image,["gzip"],"--directory","selected")[2]
    print("CP03c gzip method sweep 256 values, only method 8, 2 layouts",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    exe,old=map(Path,sys.argv[1:3])
    dictionary=Path(sys.argv[3])
    assert digest(old.read_bytes())==r.OLD[0]
    assert digest(dictionary.read_bytes())==r.OLD[2]
    canonical(exe.resolve(),old.resolve(),dictionary)
    special(exe.resolve(),old.resolve(),dictionary)
    check_methods(exe.resolve(),old.resolve())

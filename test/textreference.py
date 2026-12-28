"""Measure old raw block delivery and old labels as two separate outcomes."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
import ruleledger
from textsamples import layout

MODES={"auto":4096,"512":512,"1024":1024,"2048":2048,"4096":4096,"65536":65536}


def reference(program,width,raw,*,auto=False,score=0):
    with TemporaryDirectory() as d:
        root=Path(d)
        path=root/"input"
        out=root/"saved"
        path.write_bytes(raw)
        path.chmod(0o400)
        args=[] if auto else ["--blocksize",str(width),"--min-conf",str(score)]
        p=subprocess.run([program,path,"--recover",out,"--recover-text","--json",*args],
                         cwd=root,capture_output=True,timeout=120)
        assert p.returncode==0 and path.read_bytes()==raw and path.stat().st_mode&0o777==0o400
        rows={}
        for f in out.rglob("TEXT_*"):
            if not f.is_file():continue
            assert not f.is_symlink() and f.stat().st_size<=len(raw)
            name,n=f.stem[5:].rsplit("_",1)
            pos=int(n)*width
            assert pos not in rows
            rows[pos]=name,f.read_bytes()
        return rows


def measure(program):
    assert digest(program.read_bytes())==ruleledger.OLD[0]
    _,names=ruleledger.register()
    truth={k:n.replace("/","_") for k,n in names.items() if re.fullmatch(r"T[0-9]{3}",k)}
    assert len(truth)==33
    results={}
    for mode,width in MODES.items():
        for variant in ("first","second"):
            for shape,shift,short in (("dense",0,False),("shift",73,False),("short",0,True)):
                raw,positions=layout(width,variant,shift,short)
                actual=reference(program,width,raw,auto=mode=="auto")
                assert actual.keys()<=positions.keys(),(mode,variant,shape,len(actual))
                found={}
                for pos,(label,body) in actual.items():
                    code,b,n=positions[pos]
                    assert body==b,(code,mode,len(body),label)
                    found[code]=label
                results[f"{mode}-{variant}-{shape}"]=found
                good=sum(truth[k]==a for k,a in found.items())
                print("FC06a",mode,variant,shape,len(found),good,flush=True)
    assert len(results)==36
    for label,values in results.items():
        assert values==results["auto-"+label.split("-",1)[1]]
    return results


def controls(program):
    from textsamples import examples
    seeds=examples()
    width=4096
    def pad(k):
        p=seeds[k]
        return (p*(3910//len(p))).ljust(width,b"\0")
    data=pad("T002")*3+pad("T004")*2+bytes(width)+pad("T002")
    def spans(raw,**options):
        result=reference(program,width,raw,**options)
        return {str(at//width):[name,len(b),raw[at:at+len(b)]==b] for at,(name,b) in sorted(result.items())}
    trials={}
    for n in (0,70,100):
        trials[f"adjacent-{n}"]=spans(data,score=n)
    prose=b"Plain text describing data from an approved sample.\n"
    rows=[(prose*(4010//len(prose))).ljust(width,b"\0"), b"."*width, b"abc123"*660,
          ("本段文字只包含普通中文记录，不属于程序或配置。"*58).encode("utf8")[:3800]]
    trials["misc"]=spans(b"".join(p.ljust(width,b"\0")+bytes(width) for p in rows),auto=True)
    print("controls",trials)
    return trials


def frozen(fc):
    data=measure(fc)
    trials=controls(fc)
    assert digest(json.dumps([data,trials],sort_keys=True,separators=(",",":")).encode())==(
        "8f4628120fdff193adcb54f3f62ce0692a5c5d9ef73803f79a9f170234175c7c")
    print("FC06a checked 36 groups, 1188 blocks, 696 same length and digest, 564 matching labels")
    return data,trials


def report(exe,fc):
    import binary
    import textcarves
    data,_=frozen(fc)
    textcarves.corpus(exe)
    result={k:{} for k in textcarves.KINDS}
    assert tuple(MODES)==("auto","512","1024","2048","4096","65536")
    for name,shape,prefix in (("sector","dense",0),("shift","shift",73)):
        # A prior hit in either example obliges the new driver to deliver
        # both. The label and the number of correct bytes are separate.
        for k in result:
            result[k][name]=[m for m in MODES if any(k in data[f"{m}-{which}-{shape}"]
                                                       for which in ("first","second"))]
        for which in ("first","second"):
            raw,at=layout(4096,which,prefix)
            gaps=[v for pos in at for v in ("--gap",f"{pos+prefix}:1")]
            for flags in (gaps,["--directory","selected"],[]):
                opts=["--allow-partial",*flags] if flags else []
                _,c,r=binary.trial(exe,raw,["text"],*opts)
                assert not r
                if flags==gaps:assert not c
                else:assert len(c)==33 and all(x["disposition"]=="withheld" for x in c)
        print("FC06c",name,"DRE",len(result),"old union",sum(bool(obj[name]) for obj in result.values()),flush=True)
    return result


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    fc=Path(sys.argv[1]).resolve()
    data,trials=frozen(fc)
    if len(sys.argv)==3:
        with Path(sys.argv[2]).open("x") as out:json.dump([data,trials],out,sort_keys=True,indent=2)

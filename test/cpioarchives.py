"""Known cpio record boundaries, producers and an independent extraction oracle."""
import os
from pathlib import Path
from random import Random
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from formatcases import no_export, score
from recordcases import incomplete, restart

FORMATS=("bin-le","bin-be","odc","newc","crc")
ALIGN=dict(zip(FORMATS,(2,2,1,4,4)))
HEADER=dict(zip(FORMATS,(26,26,76,110,110)))
REG=0o100644


def rec(fmt,name,data=b"",mode=REG,ino=13,extra=0):
    name=name.encode()+bytes(1+extra)
    n=len(data)
    if fmt.startswith("bin-"):
        h=struct.pack(("<" if fmt=="bin-le" else ">")+"13H",0o70707,0,ino,mode,0,0,1,0,
                      0,1,len(name),n>>16,n&65535)
    elif fmt=="odc":
        h=("070707"+"".join(f"{i:06o}" for i in (0,ino,mode,0,0,1,0))+
           f"{1:011o}{len(name):06o}{n:011o}").encode()
    else:
        check=sum(data)&0xffffffff if fmt=="crc" else 0
        numbers=ino,mode,0,0,1,1,n,0,0,0,0,len(name),check
        h=(("070701" if fmt=="newc" else "070702")+"".join(f"{i:08x}" for i in numbers)).encode()
    assert len(h)==HEADER[fmt]
    return h+name+bytes(-len(h+name)%ALIGN[fmt])+data+bytes(-n%ALIGN[fmt])


def end(fmt):
    return rec(fmt,"TRAILER!!!",mode=0,ino=0)


def read(raw,pattern):
    return subprocess.run(["bsdtar","-xOf","-",pattern],input=raw,capture_output=True,check=True,
                          timeout=10).stdout


def external():
    # GNU cpio may round the physical stream up to a blocking factor.
    # The structural archive ends after the last required alignment.
    cases={}
    with TemporaryDirectory() as d:
        base=Path(d)
        data=Random(31).randbytes(131081)
        (base/"sample").write_bytes(data)
        (base/"folder").mkdir()
        (base/"soft").symlink_to("sample")
        (base/"copy").write_bytes(b"copy")
        (base/"alias").hardlink_to(base/"copy")
        for x in base.iterdir():
            os.utime(x,(1,1),follow_symlinks=False)
        for mode in ("bin","odc","newc","crc"):
            fmt=("bin-le" if sys.byteorder=="little" else "bin-be") if mode=="bin" else mode
            args=["cpio","--quiet","--reproducible","--owner=0:0","-o","-H",mode]
            raw=subprocess.run(args,input=b"sample\nfolder\nsoft\ncopy\nalias\n",cwd=d,
                               capture_output=True,check=True,timeout=10).stdout
            stop=raw.rindex(b"TRAILER!!!\0")+11
            stop+=-stop%ALIGN[fmt]
            assert not any(raw[stop:])
            cases["gnu-"+mode]=raw[:stop]
            assert read(raw[:stop],"sample")==data
    return cases


def originals():
    cases={}
    for fmt in FORMATS:
        for n in (0,1,2,3,65543):
            data=Random(n).randbytes(n)
            item=rec(fmt,"file",data)+end(fmt)
            cases[f"{fmt}-{n}"]=item
            if os.getenv("DRE_ARCHIVE")=="1":
                assert read(item,"file")==data
        # Trailer-like bytes in payload may not stop parsing.
        cases[fmt+"-tricky"]=(rec(fmt,"dir",mode=0o40755)+rec(fmt,"dir/item",end(fmt)+b"TRAILER!!!")+
            rec(fmt,"to-dir",b"dir",0o120777)+rec(fmt,"after",b"real end")+end(fmt))
    cases["newc-nuls"]=rec("newc","abc",b"trailing NUL",extra=9)+end("newc")
    cases["newc-long"]=rec("newc","long"*1023+"abc",b"long")+end("newc")
    cases["crc-many"]=b"".join(rec("crc","f"+str(i),bytes([i])*i,ino=i) for i in range(96))+end("crc")
    if os.getenv("DRE_ARCHIVE")=="1":
        cases.update(external())
    return cases


def damage(exe,items):
    for fmt in FORMATS:
        raw=items[fmt+"-3"]
        name=HEADER[fmt]
        pos=name+5
        pos+=-pos%ALIGN[fmt]
        trailer=len(raw)-len(end(fmt))
        assert raw[pos:pos+3]==Random(3).randbytes(3)
        for i in (name+1, name+4):
            p=bytearray(raw)
            p[i]=0 if i==name+1 else 65
            no_export(exe,"cpio",p)
        for flags in (["--read",f"1:{len(raw)-1}"],["--max-record",trailer-1],
                       ["--gap",f"{name}:1"],["--directory","deny"]):
            no_export(exe,"cpio",raw,*flags)
        incomplete(exe,"cpio",raw[:-1],raw[:trailer])
        incomplete(exe,"cpio",raw,raw[:trailer],"--gap",f"{trailer+name}:1")
        _,c,r=trial(exe,raw,["cpio"],"--gap",f"{pos+1}:1","--allow-partial")
        assert len(c)==1 and c[0]["grade"]=="partial"
        assert [x["sha256"] for x in r]==[digest(raw[:pos+1]),digest(raw[pos+2:])]
        p=bytearray(raw)
        p[pos+1]^=1
        if fmt=="crc":
            no_export(exe,"cpio",p,grade="invalid")
        else:
            _,c,r=trial(exe,p,["cpio"])
            assert c[0]["grade"]=="structured" and r[0]["sha256"]==digest(p)
        no_export(exe,"cpio",p,"--match-sha256",digest(raw))
        if ALIGN[fmt]>1:
            for i in (pos-1,pos+3):
                p=bytearray(raw)
                p[i]=1
                no_export(exe,"cpio",p)
        for x in (end(fmt),raw[:pos+1]):
            no_export(exe,"cpio",x)
        off=(4<<20)-1
        _,c,r=trial(exe,b"-"*off+raw+b"!",["cpio"],"--gap",f"{off+len(raw)}:1","--window",127)
        assert len(c)==len(r)==1 and c[0]["region"]["offset"]==off and r[0]["sha256"]==digest(raw)
    print("FC04e cpio all five variants, bad fields, padding, checksum, truncations, grants, seams and body gaps",flush=True)


def nested(exe,items):
    inner=items["bin-be-3"]
    outer=rec("newc","nested",inner)+rec("newc","another",b"abc")+end("newc")
    _,c,r=trial(exe,outer,["cpio"])
    assert len(c)==2 and [v["sha256"] for v in r]==[digest(outer),digest(inner)]
    _,_,r=trial(exe,outer,["cpio"],"--outer-only")
    assert len(r)==1 and r[0]["sha256"]==digest(outer)
    # The simple byte sum tolerates permutations. Report only structure.
    good=rec("crc","a",b"ZXY")+end("crc")
    swapped=good.replace(b"ZXY",b"XYZ")
    _,c,r=trial(exe,swapped,["cpio"])
    assert c[0]["grade"]=="structured" and "1 additive" in c[0]["evidence"][1]["reason"]
    assert r[0]["sha256"]==digest(swapped)
    no_export(exe,"cpio",swapped,"--match-sha256",digest(good))
    # Corruption splits the chain, but an independently readable suffix survives.
    p=rec("crc","first",b"data")
    broken=p+good[:-len(end("crc"))].replace(b"ZXY",b"!XY")+good
    _,c,r=trial(exe,broken,["cpio"],"--allow-partial")
    assert [x["grade"] for x in c]==["partial","invalid","structured"]
    assert [v["sha256"] for v in r]==[digest(p),digest(good)]
    print("FC04e cpio nested archive, equal-checksum permutation, damaged middle and readable suffix",flush=True)


def run(exe,legacy):
    cases=originals()
    score(exe,"cpio",cases,{k:"structured" for k in cases},legacy)
    damage(exe,cases)
    nested(exe,cases)
    noise=Random(319).randbytes(8388631)
    _,c,r=trial(exe,noise,["cpio"])
    assert not c and not r
    print("FC04e cpio noise",len(noise),"bytes",len(c),"clues, zero deliveries",flush=True)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        restart(exe,Path(worker),"cpio",[cases["crc-many"],cases["odc-3"],cases["bin-be-65543"]])


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Use the designated lab")
    run(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)

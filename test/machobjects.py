"""Independent Mach-O objects, fat layouts and separate slice decisions."""
import os
from pathlib import Path
from random import Random
from struct import pack,unpack_from
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial,baseline
from programs import build_go,bounds

RULES=["macho"]


def object_file(wide,big,seed=401):
    order=">" if big else "<"
    def emit(fmt,*fields):
        return pack(order+fmt,*fields)
    cpu=(18 if big else 7)+(0x01000000 if wide else 0)
    arch=0 if big else 3
    width="Q" if wide else "I"
    size=152 if wide else 124
    begin=(32 if wide else 28)+size+24
    payload=Random(seed).randbytes(512)
    h=emit("IIIIIII",0xfeedfacf if wide else 0xfeedface,cpu,arch,1,2,size+24,0)
    h+=bytes(4 if wide else 0)
    seg=emit("II16s"+width*4+"4I",25 if wide else 1,size,b"",0,512,begin,512,7,3,1,0)
    seg+=emit("16s16s"+width*2+"7I",b"__data",b"__DATA",0,512,begin,2,0,0,0,0,0)
    seg+=bytes(4 if wide else 0)
    record=emit("IBBH"+width,1,0xf,1,0,0)
    names=b"\0_symbol\0"
    table=emit("6I",2,24,begin+512,1,begin+512+len(record),len(names))
    assert len(h+seg+table)==begin
    return h+seg+table+payload+record+names


def multi(blobs,wide=False,reverse=False):
    result=bytearray(pack(">II",0xcafebabf if wide else 0xcafebabe,len(blobs)))
    w=32 if wide else 20
    result+=bytes(len(blobs)*w)
    for i,b in enumerate(blobs):
        endian="<" if b[0] in (0xce,0xcf) else ">"
        cpu,sub=unpack_from(endian+"II",b,4)
        result+=bytes(-len(result)%4096)
        rec=pack(">IIQQII",cpu,sub,len(result),len(b),12,0) if wide else pack(">IIIII",cpu,sub,len(result),len(b),12)
        start=8+w*(len(blobs)-1-i if reverse else i)
        result[start:start+w]=rec
        result+=b
    return bytes(result)


def external(src):
    with TemporaryDirectory() as temp:
        d=Path(temp)
        def run(*argv):
            v=subprocess.run(argv,capture_output=True,timeout=20)
            assert v.returncode==0 and not v.stderr,(argv,v.stderr[:220])
            return v.stdout
        for label,b in src.items():
            path=d/label
            path.write_bytes(b)
            path.chmod(0o400)
            assert b"Mach-O" in run("llvm-readobj","--file-headers","--sections",path)
            assert path.read_bytes()==b
        path=d/"universal"
        run("llvm-lipo","-create",d/"go-amd64",d/"go-arm64","-output",path)
        assert set(run("llvm-lipo","-archs",path).split())=={b"x86_64",b"arm64"}
        for arch,name in [("x86_64","go-amd64"),("arm64","go-arm64")]:
            p=d/(arch+".thin")
            run("llvm-lipo",path,"-thin",arch,"-output",p)
            assert p.read_bytes()==src[name]
        return path.read_bytes()


def check_multi(exe,fat,children):
    for opts,want in [([],[fat,*children]),(["--outer-only"],[fat]),
                      (["--outer-only","--match-sha256",digest(children[-1])],[children[-1]])]:
        s,c,r=trial(exe,b"++"+fat+b"000",RULES,*opts)
        assert len(c)==len(children)+1 and c[0]["region"]["offset"]==2,(s,c)
        assert all(x["grade"]=="structured" for x in c)
        assert sorted(x["sha256"] for x in r)==sorted(map(digest,want))
    print("MO01",len(fat),"bytes",len(children),"slices, nested, outer only, original hash")


def damage(exe,src,combined,a,b):
    first=src["64-le"]
    for at,raw in [
        (0,b"bad!"),(4,bytes(4)),(12,bytes(4)),(16,bytes(4)),(20,b"\xff"*4),
        (32,bytes(4)),(36,b"\x09"),(32+40,b"\xff"*8),(32+48,b"\xff"*8),
        (32+64,b"\x02"),(32+72+48,b"\x01"),(32+72+52,b"\xff"),
        (32+72+60,b"\x04"),(32+152+12,b"\xff"*4),(32+152+20,b"\xff"*4)]:
        _,c,r=trial(exe,first[:at]+raw+first[at+len(raw):],RULES)
        assert not r,(at,c)
    for b0 in src.values():
        assert not trial(exe,b0[:-1],RULES)[2]
    for pos,raw in [(8,bytes(4)),(12,b"\x01"),(16,pack(">I",17)),(20,b"\xff"*4),
                    (24,pack(">I",18)),(36,pack(">I",4096)),(40,pack(">I",40))]:
        wrong=combined[:pos]+raw+combined[pos+len(raw):]
        s,c,r=trial(exe,wrong,RULES,"--outer-only")
        assert sorted(x["sha256"] for x in r)==sorted([digest(a),digest(b)]),(pos,c)
    # A missing first member header cannot hide the surviving member.
    assert [x["sha256"] for x in trial(exe,combined,RULES,"--outer-only","--gap","4096:1")[2]]==[digest(b)]
    for opts in [[],["--allow-partial"]]:
        _,c,r=trial(exe,first,RULES,"--gap","278:17",*opts)
        assert c[0]["grade"]=="partial" and len(r)==(2 if opts else 0)
        if opts:
            assert [x["sha256"] for x in r]==[digest(first[:278]),digest(first[295:])]
    java=bytes.fromhex("cafebabe000000410101")+bytes(1024)
    assert not trial(exe,java,RULES)[1]
    print("MO01 15 thin and 7 fat mutations, truncated tails, gaps, Java class prefilter")


if __name__=="__main__":
    assert os.getenv("DRE_REMOTE_LAB")=="1" and len(sys.argv) in (2,4)
    exe=sys.argv[1]
    src={str(64 if w else 32)+("-be" if b else "-le"):object_file(w,b) for w in (False,True) for b in (False,True)}
    if os.environ.get("DRE_EXE")=="1":
        src.update(build_go("darwin",["amd64","arm64"]))
    group={}
    if os.environ.get("DRE_LLVM")=="1":
        assert "go-amd64" in src
        llvm=external(src)
        check_multi(exe,llvm,[src["go-amd64"],src["go-arm64"]])
        group["llvm"]=llvm
    bounds(exe,src,"macho","64-le")
    a,b=object_file(True,True,901),object_file(True,False,902)
    group["fat"]=multi([a,b])
    group["fat64"]=multi([a,b,object_file(False,False,903)],wide=True,reverse=True)
    check_multi(exe,group["fat"],[a,b])
    check_multi(exe,group["fat64"],[a,b,object_file(False,False,903)])
    damage(exe,src,group["fat"],a,b)
    if len(sys.argv)==4:
        # Keep universal files separate from previously tested thin
        # objects, so a nested copy cannot mask a missed stand-alone one.
        baseline(exe,src,*sys.argv[2:],RULES,"MO01-thin")
        baseline(exe,group,sys.argv[2],sys.argv[3]+"-universal",RULES,"MO01-fat")

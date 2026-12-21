"""Independent ELF sizes from both toolchains and exact declared sections."""
import os
from pathlib import Path
from random import Random
from struct import pack
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial,baseline
from programs import build_go,bounds

RULES=["elf"]


def obj(wide,big,many=0):
    endian=">" if big else "<"
    w,eh,sh=(8,64,64) if wide else (4,52,40)
    fmt="Q" if wide else "I"
    def section(name,t,offset=0,size=0,link=0):
        return pack(endian+"II"+fmt*4+"II"+fmt*2,name,t,0,0,offset,size,link,0,int(t!=0),0)
    names=b"\0.test\0.bss\0.shstrtab\0"
    b=Random(17).randbytes(939)+names
    start=(eh+len(b)+w-1)//w*w
    count=4+many
    ext=count>=0xff00
    header=b"\x7fELF"+bytes([1+wide,1+big,1])+bytes(9)
    machine=(21 if wide else 8) if big else (62 if wide else 3)
    header+=pack(endian+"HHI"+fmt*3+"IHHHHHH",1,machine,1,0,0,start,0,eh,0,0,sh,
                 0 if ext else count,65535 if ext else count-1)
    table=section(0,0,0,count if ext else 0,count-1 if ext else 0)
    table+=section(1,1,eh,939)+section(7,8,eh+939,1<<30)
    table+=section(0,1)*many
    table+=section(12,3,eh+939,len(names))
    assert len(header)==eh and len(table)==sh*count
    return header+b+bytes(start-eh-len(b))+table


def native():
    result={}
    with TemporaryDirectory() as temp:
        root=Path(temp)
        (root/"object.c").write_text("int blanks[1024*1024]; int sample(int i){return blanks[i&1];}\n")
        (root/"main.c").write_text("extern int sample(int); int main(void){return sample(0);}\n")
        def build(*args):
            subprocess.run(args,cwd=root,check=True,timeout=45)
            return (root/args[-1]).read_bytes()
        for width in [32,64]:
            tag=str(width)
            result["object-"+tag]=build("gcc","-m"+tag,"-fPIC","-ffreestanding","-c","object.c","-o","a"+tag+".o")
            result["shared-"+tag]=build("ld","-m","elf_x86_64" if width==64 else "elf_i386","-shared","a"+tag+".o","-o","b"+tag+".so")
        for option in ["-pie","-no-pie"]:
            result["gcc"+option]=build("gcc",option,"-g","main.c","a64.o","-o","test"+option)
        result["no-sections"]=build("strip","--strip-section-headers","test-pie","-o","stripped")
        assert result["no-sections"][40:48]==bytes(8)
    result.update(build_go("linux",["386","amd64","mips","ppc64"]))
    return result


def oracle(src):
    with TemporaryDirectory() as temp:
        for label,body in src.items():
            p=Path(temp)/label
            p.write_bytes(body)
            p.chmod(0o400)
            v=subprocess.run(["readelf","-hW","-lW","-SW",p],capture_output=True,timeout=15)
            assert v.returncode==0 and b"Error" not in v.stderr and b"Warning" not in v.stderr,(label,v.stderr[:300])
            assert p.read_bytes()==body


def damage(exe,src):
    b=src["64-le"]
    sh=int.from_bytes(b[40:48],"little")
    changed=[
        (4,b"\3"),(5,b"\0"),(6,b"\0"),(16,b"\0\0"),(18,b"\0\0"),(20,b"\0"),
        (40,b"\xff"*8),(52,b"\1"),(58,b"\1"),(60,b"\xff"*2),(62,b"\4"),
        (sh+4,b"\x09"),(sh+64+24,b"\0"*8),(sh+64+32,b"\xff"*8),
        (sh+64+48,b"\x07"),(sh+64+56,b"\x02"),(sh+192+4,b"\x01"),(64+939,b"X"),
        (sh+192+24,pack("<Q",64)),
    ]
    for offset,value in changed:
        s,c,r=trial(exe,b[:offset]+value+b[offset+len(value):],RULES,"--allow-partial")
        assert not r,(offset,c)
    for label,body in src.items():
        s,c,r=trial(exe,body[:-1],RULES)
        assert not r,(label,c)
    for opts in ([],["--allow-partial"]):
        s,c,r=trial(exe,b,RULES,"--gap","77:13",*opts)
        assert c[0]["grade"]=="partial" and len(r)==(2 if opts else 0)
        if opts:
            assert [x["sha256"] for x in r]==[digest(b[:77]),digest(b[90:])]
    assert not trial(exe,b,RULES,"--gap",f"{sh}:1","--allow-partial")[2]
    print("ELF01",len(changed),"header/section mutations, all short tails, 1 GiB NOBITS and partial segments")


if __name__=="__main__":
    assert os.getenv("DRE_REMOTE_LAB")=="1" and len(sys.argv) in (2,4)
    exe=sys.argv[1]
    src={str(64 if w else 32)+("-be" if b else "-le"):obj(w,b) for w in (False,True) for b in (False,True)}
    if os.environ.get("DRE_EXE")=="1":
        src.update(native())
        extra=obj(True,False,0xff00)
        oracle(dict(src,extended=extra))
        _,c,r=trial(exe,b"++"+extra,RULES,"--max-candidates",1)
        assert len(c)==len(r)==1 and r[0]["sha256"]==digest(extra)
        print("ELF01 extended numbering",0xff00+4,"sections",len(extra),"bytes")
    bounds(exe,src,"elf","64-le")
    damage(exe,src)
    if len(sys.argv)==4:
        baseline(exe,src,*sys.argv[2:],RULES,"ELF01")

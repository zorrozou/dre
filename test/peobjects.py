"""PE32 and PE32+ boundaries. Builds and parses fixtures, never starts them."""
import os
from pathlib import Path
from random import Random
from struct import pack,pack_into
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial,baseline
from programs import build_go,bounds

RULES=["pe"]


def sample(wide=False,tail=None):
    # Synthetic data, no executable code or usable signatures.
    raw=bytearray(1024)
    raw[:2]=b"MZ"
    pack_into("<H",raw,8,4)
    pack_into("<I",raw,60,128)
    opt=240 if wide else 224
    pack_into("<4sHHIIIHH",raw,128,b"PE\0\0",0x8664 if wide else 0x14c,1,0,0,0,opt,0x2022 if wide else 0x2102)
    pack_into("<H",raw,152,0x20b if wide else 0x10b)
    pack_into("<II",raw,152+32,4096,512)
    pack_into("<II",raw,152+56,8192,512)
    pack_into("<H",raw,152+68,3)
    dirs=152+(112 if wide else 96)
    pack_into("<I",raw,dirs-4,16)
    pack_into("<8sIIIIIIHHI",raw,152+opt,b".data",86,4096,512,512,0,0,0,0,0x40000040)
    raw[512:]=Random(97).randbytes(512)
    if tail=="symbols":
        pack_into("<II",raw,128+12,1024,1)
        raw+=pack("<8sIhHBB",b"Test",0,1,0,2,0)+pack("<I",17)+b"data_section\0"
    elif tail=="debug":
        pack_into("<II",raw,dirs+6*8,4096,28)
        pack_into("<IIHHIIII",raw,512,0,0,0,0,0,91,0,1024)
        raw+=bytes(range(91))
    elif tail=="inside":
        pack_into("<II",raw,dirs+6*8,4096,28)
        pack_into("<IIHHIIII",raw,512,0,0,0,0,0,22,4096+39,512+39)
    elif tail=="attributes":
        pack_into("<II",raw,dirs+4*8,1024,40)
        raw+=pack("<IHH",13,0x200,2)+bytes(8)+pack("<IHH",21,0x200,2)+bytes(16)
    return bytes(raw)


def compiler():
    result=build_go("windows",["386","amd64","arm64"])
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        (root/"piece.c").write_text("int sample(void){return 17;}\n")
        def run(*cmd):
            out=subprocess.run(cmd,cwd=root,capture_output=True,check=True,timeout=40)
            assert not out.stderr,out.stderr[:160]
        for bits,arch,em in [("32","pe-i386","i386pe"),("64","pe-x86-64","i386pep")]:
            run("gcc","-m"+bits,"-fno-pie","-ffreestanding","-c","piece.c","-o","piece.o")
            prefix=["--prefix-symbols=_"] if bits=="32" else []
            entry="_sample" if bits=="32" else "sample"
            run("objcopy","-j",".text","-O",arch,*prefix,"piece.o","coff.o")
            for dll in [False,True]:
                extra=["-shared"] if dll else []
                run("ld","-m",em,"--no-insert-timestamp",*extra,"-e",entry,"-o","test.exe","coff.o")
                result["gnu-"+bits+("-dll" if dll else "")]=(root/"test.exe").read_bytes()
        for name,body in result.items():
            path=root/name
            path.write_bytes(body)
            path.chmod(0o400)
            if name=="go-arm64":
                info=subprocess.check_output(["file","-b",path],timeout=15)
                assert b"PE32+" in info and b"ARM64" in info,info
            else:
                run("objdump","-p","-h",path)
            assert path.read_bytes()==body
    return result


def damage(exe,src):
    b=src["64"]
    sec=152+240
    changes=[
        (0,bytes(2)),(60,pack("<I",2)),(128,bytes(4)),(132,bytes(2)),(134,pack("<H",97)),
        (148,pack("<H",95)),(150,bytes(2)),(152,pack("<H",0x10b)),
        (184,bytes(4)),(188,pack("<I",333)),(208,pack("<I",4096)),(212,pack("<I",256)),
        (260,pack("<I",17)),(sec+12,pack("<I",40)),(sec+20,pack("<I",0)),(sec+16,pack("<I",4096)),
    ]
    for p,value in changes:
        assert not trial(exe,b[:p]+value+b[p+len(value):],RULES,"--allow-partial")[2],p
    for name,a in src.items():
        assert not trial(exe,a[:-1],RULES)[2],name
    for name,p in [("64-debug",512+24),("64-inside",512+20),("32-symbols",1024+18),
                   ("64-attributes",1024),("32-attributes",1040)]:
        a=src[name]
        assert not trial(exe,a[:p]+b"\xff"*4+a[p+4:],RULES)[2],name
    for opts in ([],["--allow-partial"]):
        _,c,r=trial(exe,b,RULES,"--gap","850:17",*opts)
        assert c[0]["grade"]=="partial" and len(r)==(2 if opts else 0)
        if opts:
            assert [x["sha256"] for x in r]==[digest(b[:850]),digest(b[867:])]
    print("PE01",len(changes)+5,"mutations, all short tails, debug pointers, records and partial ranges")


if __name__=="__main__":
    assert os.getenv("DRE_REMOTE_LAB")=="1" and len(sys.argv) in (2,4)
    exe=sys.argv[1]
    src={("64" if w else "32")+("-"+tail if tail else ""):sample(w,tail)
         for w in (False,True) for tail in [None,"symbols","debug","inside","attributes"]}
    if os.environ.get("DRE_EXE")=="1":
        src.update(compiler())
    bounds(exe,src,"pe","64")
    damage(exe,src)
    if len(sys.argv)==4:
        baseline(exe,src,*sys.argv[2:],RULES,"PE01")

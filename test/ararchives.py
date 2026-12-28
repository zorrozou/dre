"""GNU, BSD and Debian ar archives. No recovered program is executed."""
import os
from pathlib import Path
from random import Random
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from formatcases import no_export, score
from recordcases import incomplete, restart

MAGIC=b"!<arch>\n"


def record(name,payload,size=None):
    if size is None:
        size=len(payload)
    assert 0<len(name)<=16
    raw=f"{name:<16}{123:<12}{1:<6}{2:<6}{'100644':<8}{size:<10}".encode()+b"\x60\n"
    assert len(raw)==60
    return raw+payload+(b"\n" if len(payload)%2 else b"")


def bsd(name,data,pad=0):
    encoded=name.encode()+bytes(pad)
    return record("#1/"+str(len(encoded)),encoded+data)


def indexed(width):
    tag="/" if width==4 else "/SYM64/"
    symbol=b"public\x00"
    symbol+=bytes(len(symbol)%2)
    target=8+60+2*width+len(symbol)
    directory=(1).to_bytes(width,"big")+target.to_bytes(width,"big")+symbol
    return MAGIC+record(tag,directory)+record("obj.o/",b"abc")


def external():
    cases={}
    with TemporaryDirectory() as d:
        root=Path(d)
        def command(*args,source=None):
            p=subprocess.run(args,cwd=d,input=source,capture_output=True,timeout=25)
            assert p.returncode==0,(args,p.stderr[-300:])
            return p.stdout
        long="long name slightly larger than sixteen bytes"
        longer="longer name with two dots..txt"
        for name in ("small",long,longer):
            (root/name).write_bytes(name.encode()*11)
            os.utime(root/name,(1,1))
        command("ar","rcD","gnu.a","small",long,longer)
        command("bsdtar","--format=arbsd","-cf","bsd.a","small",long,longer)
        for file in ("gnu.a","bsd.a"):
            assert command("ar","p",file,long)==(root/long).read_bytes()
            cases[file]=(root/file).read_bytes()
        for i in range(3):
            command("gcc","-c","-o",f"f{i}.o","-x","c","-",
                    source=f"int dre_sample_{i}(int n) {{return n+{i};}}".encode())
        command("ar","rcsD","libsimple.a","f0.o","f1.o","f2.o",long)
        assert command("ar","p","libsimple.a","f1.o")== (root/"f1.o").read_bytes()
        cases["objects"]=(root/"libsimple.a").read_bytes()
        assert cases["objects"][8:10]==b"/ "
        # This package is never installed. Its only data is a fixed message.
        pkg=root/"source"
        (pkg/"DEBIAN").mkdir(parents=True)
        (pkg/"DEBIAN").chmod(0o755)
        (pkg/"DEBIAN/control").write_text("Package: dre-example\nVersion: 1\nArchitecture: all\n"
            "Maintainer: Example <dev@example.com>\nDescription: Sample archive\n")
        (pkg/"sample").write_text("only bytes\n")
        for path in (pkg,pkg/"DEBIAN",pkg/"DEBIAN/control",pkg/"sample"):
            os.utime(path,(1,1))
        command("env","SOURCE_DATE_EPOCH=1","dpkg-deb","--root-owner-group","-Zgzip","--build","source","p.deb")
        assert command("ar","p","p.deb","debian-binary")==b"2.0\n"
        cases["deb"]=(root/"p.deb").read_bytes()
    return cases


def samples():
    items={}
    for n in (0,1,2,3,511,512,65537):
        items["size-"+str(n)]=MAGIC+record("short.a/",Random(n).randbytes(n))
    items["bsd"]=MAGIC+bsd("a long name with spaces",b"v")+bsd("symbol",b"test",3)
    items["index32"]=indexed(4)
    items["index64"]=indexed(8)
    names=b"long-file-name-one.a/\nvery long name two.o/\n"
    off=names.index(b"very")
    items["sysv"]=MAGIC+record("//",names)+record("/0",b"a")+record("/"+str(off),b"b")
    items["many"]=MAGIC+b"".join(record("f"+str(i)+"/",bytes([i%255])*(i%41)) for i in range(1500))
    if os.getenv("DRE_ARCHIVE")=="1":
        items.update(external())
    return items


def failures(exe,cases):
    odd=cases["size-3"]
    for cut in (1,2,4,11,40,60):
        no_export(exe,"ar",odd[:-cut])
    for at in (8,24,38,44,57,62,66,67,len(odd)-1):
        p=bytearray(odd)
        p[at]=0 if at==8 else 88
        no_export(exe,"ar",p)
    for at in (8,45,67,len(odd)-1):
        no_export(exe,"ar",odd,"--gap",f"{at}:1")
    no_export(exe,"ar",odd,"--max-record",len(odd)-1)
    no_export(exe,"ar",odd,"--directory","x")
    no_export(exe,"ar",odd,"--read",f"1:{len(odd)-1}")
    no_export(exe,"ar",b"!<thin>\n"+odd[8:])
    no_export(exe,"ar",MAGIC)
    no_export(exe,"ar",MAGIC+record("#1/77",b"abcd"))
    no_export(exe,"ar",MAGIC+record("/19",b"abc"))
    no_export(exe,"ar",MAGIC+record("//",b"abc/\ndef/\n")+record("/1",b"x"))
    no_export(exe,"ar",MAGIC+record("//",b"abc")+record("/0",b"x"))
    no_export(exe,"ar",MAGIC+record("//",b"abc/\n")+record("/0",b"x"),"--gap","69:1")
    no_export(exe,"ar",MAGIC+record("file/",b"a",9999999999))
    no_export(exe,"ar",MAGIC+record("/",b"\xff"*8)+record("other/",b""))
    for width in (4,8):
        changed=bytearray(cases["index"+str(8*width)])
        changed[68+2*width-1]+=2
        assert not trial(exe,changed,["ar"])[2]
    _,c,r=trial(exe,odd,["ar"],"--gap","69:1","--allow-partial")
    assert c[0]["grade"]=="partial" and [x["sha256"] for x in r]==[digest(odd[:69]),digest(odd[70:])]
    both=odd+record("next",b"Z"*43)
    for cut in (1,10,45,70,95):
        incomplete(exe,"ar",both[:-cut],odd)
    incomplete(exe,"ar",both,odd,"--max-record",len(odd))
    incomplete(exe,"ar",both,odd,"--gap",f"{len(odd)+19}:1")
    incomplete(exe,"ar",odd+record("next",b"abc",1048576),odd)
    print("FC04f ar damaged numeric fields, indexes, missing data, names, partial second member, limits and thin archive passed",flush=True)


def edges(exe,cases):
    raw=cases["size-511"]
    offset=(4<<20)-5
    _,c,r=trial(exe,b"a"*offset+raw,["ar"],"--window",119)
    assert len(c)==len(r)==1 and c[0]["region"]["offset"]==offset and r[0]["sha256"]==digest(raw)
    outer=MAGIC+record("nested",raw)+record("last/",b"payload")
    _,c,r=trial(exe,outer,["ar"])
    assert [x["region"]["offset"] for x in c]==[0,68] and [x["sha256"] for x in r]==[digest(outer),digest(raw)]
    _,_,r=trial(exe,outer,["ar"],"--outer-only")
    assert len(r)==1 and r[0]["sha256"]==digest(outer)
    # A syntactically complete prefix can be an archive itself.
    _,c,r=trial(exe,outer,["ar"],"--read",f"0:{len(raw)+68}")
    assert all(x["grade"]=="structured" for x in c)
    assert "no explicit archive terminator" in c[0]["evidence"][1]["reason"]
    assert r[0]["sha256"]==digest(outer[:len(raw)+68])
    no_export(exe,"ar",outer,"--read",f"0:{len(raw)+68}","--match-sha256",digest(outer))
    print("FC04f ar seam, nested records, outer limit and lack of explicit end passed",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Use the designated lab")
    exe=Path(sys.argv[1]).resolve()
    items=samples()
    score(exe,"ar",items,{k:"structured" for k in items},Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)
    failures(exe,items)
    edges(exe,items)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        inner=[MAGIC+record("tiny/",bytes([i])*(2*i+1)) for i in range(74)]
        raw=MAGIC+b"".join(bsd("archive item #"+str(i),b"prefix"+x) for i,x in enumerate(inner))
        restart(exe,Path(worker),"ar",[raw,*inner],image=raw,at_checkpoint=64)

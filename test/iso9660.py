"""ECMA-119 primary, Joliet, Rock Ridge and known multi-section files."""
import os
from pathlib import Path
from random import Random
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, run_job
from selectfiles import Job

B=2048


def dual(n,width):
    return n.to_bytes(width,"little")+n.to_bytes(width,"big")


def directory(label,loc,n,flags=0):
    b=bytearray(33+len(label)+(len(label)%2==0))
    b[0]=len(b)
    b[2:10]=dual(loc,4)
    b[10:18]=dual(n,4)
    b[18:25]=bytes([125,8,5,16,20,9,0])
    b[25]=flags
    b[28:32]=dual(1,2)
    b[32]=len(label)
    b[33:33+len(label)]=label
    return b


def mini():
    """A complete, independent image with a nonmonotonic 3-record chain."""
    data=bytearray(48*B)
    a=directory(b"\0",20,B,2)
    p=bytearray(B)
    p[:7]=b"\x01CD001\x01"
    p[8:72]=b"DRE".ljust(32)+b"MULTI".ljust(32)
    p[80:88]=dual(48,4)
    p[120:132]=dual(1,2)+dual(1,2)+dual(B,2)
    for at,order in [(18,"little"),(19,"big")]:
        def item(loc,ident):
            return (bytes((len(ident),0))+loc.to_bytes(4,order)+(1).to_bytes(2,order)
                    +ident+bytes(len(ident)%2))
        paths=item(20,b"\0")+item(21,b"FILES")
        data[at*B:at*B+len(paths)]=paths
    p[132:140]=dual(len(paths),4)
    p[140:144]=struct.pack("<I",18)
    p[148:152]=struct.pack(">I",19)
    p[156:190]=a
    p[190:813]=b" "*623
    p[813:881]=(b"2025080516200900\x00"*2+b"0"*16+b"\x00"+b"2025080516200900\x00")
    p[881]=1
    data[16*B:17*B]=p
    data[17*B:17*B+7]=b"\xffCD001\x01"
    root=a+directory(b"\1",20,B,2)+directory(b"FILES",21,B,2)
    data[20*B:20*B+len(root)]=root
    records=directory(b"\0",21,B,2)+directory(b"\1",20,B,2)
    expected={}
    for loc,n,more in [(38,B,128),(25,B,128),(45,101,0)]:
        content=Random(loc).randbytes(n)
        data[loc*B:loc*B+n]=content
        records+=directory(b"MULTI.BIN;1",loc,n,more)
        key="FILES/MULTI.BIN;1"
        expected[key]=expected.get(key,b"")+content
    for i in range(12):
        label=f"ITEM{i:02d}.DAT;1"
        payload=Random(49+i).randbytes(i*11)
        records+=directory(label.encode(),26+i,len(payload))
        data[(26+i)*B:(26+i)*B+len(payload)]=payload
        expected["FILES/"+label]=payload
    data[21*B:21*B+len(records)]=records
    assert len(data)==48*B
    return bytes(data),expected


def trial(exe,img,*args):
    with TemporaryDirectory() as temp:
        return Job(exe,Path(temp),"iso9660",bytes(img)).run(*args)


def files(r,bodies,mode):
    byid={i["id"]:i for i in r["candidates"] or ()}
    assert len(byid)==r["summary"]["candidates"]
    out={}
    for receipt,body in zip(r["receipts"] or (),bodies,strict=True):
        assert receipt["verified"] and digest(body)==receipt["sha256"]
        obj=byid[receipt["candidate_id"]]
        assert obj["grade"]=="mapped"
        item=obj["file"]
        if item["key"]["tree"]!=mode:
            continue
        link,=item["links"]
        assert link["proven"] and link["visibility"]=="visible" and link["layer"]==mode
        assert link["path"] not in out
        out[link["path"]]=body
    return out


def sections(exe):
    img,expected=mini()
    key="FILES/MULTI.BIN;1"
    original=expected[key]
    if os.getenv("DRE_MEDIA")=="1":
        with TemporaryDirectory() as temp:
            p=Path(temp)/"fixture.iso"
            p.write_bytes(img)
            for name,content in expected.items():
                assert subprocess.check_output(["isoinfo","-i",p,"-x","/"+name])==content
    for opts in [[],["--method","primary","--directory","FILES"],["--window","17"]]:
        r,b=trial(exe,img,"--include-live",*opts)
        assert files(r,b,"primary")==expected
        assert r["summary"]["status"]=="completed"
        obj=r["candidates"][0]["file"]
        assert [x["physical"]//B for x in obj["runs"]]==[38,25,45]
    assert not trial(exe,img)[1]
    assert not trial(exe,img,"--include-live","--directory","files")[1]
    for mode in ["joliet","rock-ridge"]:
        r,b=trial(exe,img,"--include-live","--method",mode)
        assert not b and r["filesystems"][0]["issues"]
    with TemporaryDirectory() as tmp:
        j=Job(exe,Path(tmp),"iso9660",img)
        r,b=j.run("--include-live","--list-only","--save-index")
        assert not b and len(r["candidates"])==13
        k=r["summary"]["index_id"]
        multi=r["candidates"][0]
        for flag,value in [("--object",multi["file"]["key"]["object"]),("--candidate",multi["id"])]:
            r,b=j.run("--include-live",flag,value,"--from-index",k)
            assert b==[original]
    print("ISO primary 13 files 4923 bytes, empty and 3 sections 4197 bytes, fresh and indexed selection")
    where=25*B+47
    r,b=trial(exe,img,"--include-live","--gap",f"{where}:73","--allow-partial")
    x=r["candidates"][0]
    assert x["grade"]=="partial" and x["readable"]==len(original)-73
    spans=[]
    for receipt,piece in zip(r["receipts"],b,strict=True):
        if receipt["candidate_id"]!=x["id"]:
            continue
        start=receipt["logical"]["offset"]
        assert original[start:start+len(piece)]==piece
        assert start+len(piece)<=B+47 or start>=B+120
        spans.append((start,len(piece)))
    assert sum(n for _,n in spans)==len(original)-73
    print("ISO missing 73 physical bytes preserves",spans)
    r,b=trial(exe,b"!"*99+img+b"?"*4096,"--find-volumes","--window","511")
    assert not b and [x["span"] for x in r["volumes"]]==[dict(offset=99,length=len(img))]
    r,b=trial(exe,b"!"*99+img+b"?"*4096,"--read",f"99:{len(img)}","--include-live")
    assert files(r,b,"primary")==expected
    r,b=trial(exe,b"!"*99+img,"--find-volumes","--gap",f"{99+16*B+1}:1")
    assert not b and not r.get("volumes")
    with TemporaryDirectory() as tmp:
        summary,c,r=run_job(exe,Path(tmp),img,["--driver","iso","--driver","iso9660","--include-live"])
        assert summary["candidates"]==len(r)==14
        assert [x["grade"] for x in c].count("structured")==1 and r[0]["sha256"]==digest(img)
    print("ISO locate at 99, grant, signature gap, one whole image plus 13 files")
    rec=21*B+68
    second=rec+img[rec]
    third=second+img[second]
    for label,at,value in [
            ("descriptors",16*B+87,1),("terminator",17*B,1),
            ("path",19*B+18,7),("first dir",20*B+33,1),
            ("parent",21*B+34+2,99),("dir size",20*B+68+10,2),
            ("section",second+33,5),("part flags",third+25,128),
            ("endian",rec+9,1),("section size",rec+14,1),
            ("padding",21*B+B-2,43),("reserved",second+25,32),
            ("file unit",rec+26,1),("sequence",rec+29,1)]:
        broken=bytearray(img)
        broken[at]^=value
        r,b=trial(exe,broken,"--include-live","--allow-partial")
        assert not b,(label,r["summary"])
    for where in (18*B+10,19*B,20*B+10,second+1,third+3):
        assert not trial(exe,img,"--include-live","--gap",f"{where}:1","--allow-partial")[1]
    for target in (0,16,17,18,19,20,21,25,27):
        broken=bytearray(img)
        broken[rec+2:rec+10]=dual(target,4)
        r,b=trial(exe,broken,"--include-live")
        remaining=dict(expected)
        del remaining[key]
        if target==27:
            del remaining["FILES/ITEM01.DAT;1"]
        assert files(r,b,"primary")==remaining and r["filesystems"][0]["issues"],target
    print("ISO 14 metadata faults, 5 lost metadata bytes and 9 allocation conflicts blocked affected files")


def archive(exe):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        d=root/"input"
        d.mkdir()
        names=["Doc/Sample.txt","Doc/Case","Doc/case","Doc/empty","Doc/主题/资料.bin",
               "Doc/"+("s"*180)+".txt","Else/keep.txt","root.bin"]
        names+=[f"Doc/rows/unit{i:03d}.dat" for i in range(78)]
        originals={name:Random(i).randbytes(0 if name.endswith("empty") else i*19+100)
                   for i,name in enumerate(names)}
        for name,value in originals.items():
            p=d/name
            p.parent.mkdir(parents=True,exist_ok=True)
            p.write_bytes(value)
        out=root/"fixture.iso"
        subprocess.run(["genisoimage","-quiet","-J","-R","-input-charset","utf-8","-o",out,d],check=True)
        image=out.read_bytes()
        for name in ["Doc/Sample.txt","Else/keep.txt","Doc/rows/unit070.dat"]:
            for flag in ["-J","-R"]:
                assert subprocess.check_output(["isoinfo",flag,"-i",out,"-x","/"+name])==originals[name]
        for name in ["Doc/主题/资料.bin","Doc/"+"s"*180+".txt"]:
            assert subprocess.check_output(["bsdtar","-xOf",out,name])==originals[name]
    choices=["--method","primary","--method","rock-ridge","--method","joliet"]
    r,b=trial(exe,image,"--include-live",*choices)
    assert len(b)==3*len(originals),(r["filesystems"],len(b))
    assert r["summary"]["status"]=="completed"
    views={k:files(r,b,k) for k in ("primary","rock-ridge","joliet")}
    assert views["rock-ridge"]==originals
    expected_j={"/".join(part[:64] for part in name.split("/")):data for name,data in originals.items()}
    assert views["joliet"]==expected_j,(views["joliet"].keys()-expected_j.keys(),expected_j.keys()-views["joliet"].keys())
    assert sorted(views["primary"].values())==sorted(originals.values())
    assert views["primary"]["DOC/SAMPLE.TXT;1"]==originals["Doc/Sample.txt"]
    print("ISO primary, Rock Ridge and Joliet",len(originals),"files",sum(map(len,originals.values())),"bytes each")
    for mode,yes,no in [("primary","DOC","Doc"),("rock-ridge","Doc","DOC"),("joliet","Doc","DOC")]:
        opts=["--include-live","--method",mode,"--directory"]
        a,data=trial(exe,image,*opts,yes)
        assert files(a,data,mode)=={k:v for k,v in views[mode].items() if k.startswith(yes+"/")}
        assert not trial(exe,image,*opts,no)[1]
    def obj(name,mode):
        return next(c for c in r["candidates"] if c["file"]["key"]["tree"]==mode and
                    c["file"]["links"][0]["path"]==name)
    primary=obj("DOC/SAMPLE.TXT;1","primary")
    rock=obj("Doc/Sample.txt","rock-ridge")
    joliet=obj("Doc/Sample.txt","joliet")
    assert len({a["id"] for a in (primary,rock,joliet)})==3
    assert primary["file"]["key"]["object"]==rock["file"]["key"]["object"]
    assert primary["file"]["runs"]==joliet["file"]["runs"]==rock["file"]["runs"]
    for c in [primary,rock,joliet]:
        sub,one=trial(exe,image,"--include-live",*choices,"--candidate",c["id"])
        assert one==[originals["Doc/Sample.txt"]]
    sub,one=trial(exe,image,"--include-live",*choices,"--object",rock["file"]["key"]["object"])
    assert not one
    print("ISO exact tree-specific directory, distinct IDs, same record selection remains ambiguous")
    return image,views


def changed(data,at,payload):
    b=bytearray(data)
    b[at:at+len(payload)]=payload
    return bytes(b)


def faults(exe,image,views):
    def number(at):
        return int.from_bytes(image[at:at+4],"little")
    def root(which):
        return number(B*which+158)*B
    def single(mode,data,*args):
        r,b=trial(exe,data,"--include-live","--method",mode,*args)
        return r,files(r,b,mode)
    mode="rock-ridge"
    # The second tree has its own parent validation and never receives
    # evidence from another tree's shared payload or defective names.
    alt=17*B
    assert image[alt:alt+7]==b"\x02CD001\x01"
    second=number(alt+140)*B
    different=changed(image,second+18,b"Q")
    assert not single("joliet",different)[1]
    assert single("primary",different)[1]==views["primary"]
    assert single(mode,different)[1]==views[mode]
    # A directory missing a byte loses only that directory and its
    # dependents. Its peers survive even with a shared image.
    r,rr=single(mode,image)
    def location(path):
        return int(next(x["file"]["key"]["object"] for x in r["candidates"]
                        if x["file"]["links"][0]["path"]==path))
    fallback={k:v for k,v in rr.items() if not k.startswith("Doc/rows/")}
    loc=location("Doc/rows/unit072.dat")
    a,b=single(mode,image,"--gap",f"{loc+19}:1")
    assert b==fallback and a["filesystems"][0]["issues"] and len(b)==8
    assert single("joliet",image,"--gap",f"{loc+19}:1")[1]==views["joliet"]
    # A completely different namespace must not inherit this damage.
    entry=location("Doc/Sample.txt")
    nm=image.index(b"NM",entry,entry+image[entry])
    bad=changed(image,nm+5,b"/")
    kept={k:v for k,v in rr.items() if not k.startswith("Doc/")}
    assert single(mode,bad)[1]==kept
    assert single("primary",bad)[1]==views["primary"]
    assert single("joliet",bad)[1]==views["joliet"]
    dup=location("Doc/Case")
    nm=image.index(b"NM",dup,dup+image[dup])
    assert single(mode,changed(image,nm+5,b"case"))[1]==kept
    longname=location("Doc/"+"s"*180+".txt")
    ce=image.index(b"CE\x1c\x01",longname,longname+image[longname])
    dest=number(ce+4)*B+number(ce+12)
    assert single(mode,image,"--gap",f"{dest}:1")[1]==kept
    cycle=changed(image,dest,image[ce:ce+28])
    assert single(mode,cycle)[1]==kept
    rootCE=image.index(b"CE\x1c\x01",root(16),root(16)+image[root(16)])
    er=number(rootCE+4)*B+number(rootCE+12)
    assert not single(mode,changed(image,er+8,b"X"))[1]
    for target in (root(16),root(17),er//B*B,dest//B*B):
        broken=changed(image,entry+2,dual(target//B,4))
        partial=single(mode,broken)[1]
        assert partial=={k:v for k,v in rr.items() if k!="Doc/Sample.txt"}
    print("ISO bad supplementary table, missing directory byte, duplicate name, separator, CE gap, loop and ER mismatch, four reserved targets")
    print("ISO local loss quarantined one subtree, 8 peer files intact, all 86 in other tree")


def links(exe):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        d=root/"src"
        d.mkdir()
        (d/"ok.txt").write_bytes(b"data")
        (d/"empty").write_bytes(b"")
        (d/"ptr").symlink_to("ok.txt")
        (d/"missing").symlink_to("../not-in-image")
        path=root/"di.iso"
        subprocess.run(["genisoimage","-quiet","-R","-J","-o",path,d],check=True)
        content=path.read_bytes()
    r,b=trial(exe,content,"--include-live","--method","rock-ridge")
    assert files(r,b,"rock-ridge")=={"ok.txt":b"data","empty":b""}
    assert len(r["filesystems"][0]["issues"])==2
    for mode in ("primary","joliet"):
        r,b=trial(exe,content,"--include-live","--method",mode)
        assert sorted(b)==[b"",b"",b"",b"data"]
        for c in r["candidates"]:
            if c["region"]["length"]==0:
                assert any(v["check"]=="ISO 9660 object type" and v["result"]=="unknown"
                           for v in c["file"]["evidence"])
    print("ISO RRIP excludes two symlinks, other views label zero-length record type unknown")


def stripes(exe):
    from storage import striped,storage_job
    img,expected=mini()
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        spec=striped(root,img,512,3)
        r,b=storage_job(exe,root,spec,["--driver","iso9660","--include-live"])
        assert files(r,b,"primary")==expected
        hits=r["candidates"][0]
        assert len({c["source_id"] for c in hits["content"]})==3
    print("ISO 512-byte stripes with three sliced sources, 13 files match")


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use a designated lab with assertions enabled")
    binary=Path(sys.argv[1]).resolve()
    sections(binary)
    stripes(binary)
    if os.getenv("DRE_MEDIA")=="1":
        img,expected=archive(binary)
        faults(binary,img,expected)
        links(binary)

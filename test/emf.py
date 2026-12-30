"""FC03m. EMF byte bounds, distinct trailer evidence and independent writers."""
from collections import Counter
import os
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
from xml.etree import ElementTree as ET

from acceptance import digest
from binary import trial
from indexed import deny
from restart import Job as Interrupted,compare,snapshot
from selectfiles import Job
from storage import striped

LE = "<I"
FIXTURES = Path(__file__).resolve().parent/"metafiles"


def item(kind,payload):
    return struct.pack("<2I",kind,8+len(payload))+payload


def words(*nums):
    return struct.pack("<%dI"%len(nums),*nums)


def shape():
    return item(43,words(1,2,50,35))


def doc(records,base=88,text="",palette=b"",variant="emf"):
    desc = ((text+"\0\0").encode("utf-16le") if text else b"")
    header = bytearray(base)+desc
    header += bytes(-len(header)%4)
    frame = b"".join(records)
    size = len(header)+len(frame)+20+len(palette)
    colors = len(palette)//4
    handles = 0 if variant=="emf-eof-zero" else 1
    struct.pack_into("<2I8i4IHH3I4i",header,0,1,len(header),0,0,640,480,0,0,16000,12000,
                     0x464d4520,65536,size,2+len(records),handles,0,len(desc)//2,base if desc else 0,
                     colors,1280,960,320,240)
    if base==108:
        struct.pack_into("<II",header,100,320000,240000)
    last={"emf":len(palette)+20,"emf-eof-total":size,"emf-eof-zero":0}[variant]
    end=item(14,words(colors,16 if variant=="emf" else 0)+palette+words(last))
    return bytes(header)+frame+end


def change(b,at,n):
    raw=bytearray(b)
    struct.pack_into(LE,raw,at,n)
    return bytes(raw)


def integer(b,p):
    return struct.unpack_from(LE,b,p)[0]


def record_cases():
    xy=words(0,0,640,480)
    simple=doc([shape()])
    old=doc([item(27,words(0,0)),item(54,words(1,1))],100,"DRE\0条目")
    colors=doc([item(49,words(1,0x20300,7,9)),shape()],108,"DRE\0绘图\U0001f4ca",words(7,9))
    line=item(4,xy+words(3,0,0,1,1,2,2))
    groups=item(90,xy+words(2,4,2,2,0,1,2,3))
    region=item(71,xy+words(48,1,32,1,1,16)+xy+xy)
    gradient=item(118,xy+words(2,1,1)+bytes(32)+words(0,1))
    text=item(84,xy+words(1,0,0,24,50,2,76,0)+xy+words(80)+b"a\0b\0"+words(4,4))
    bmi=words(40,8,4,0x180001,0,96,0,0,0,0)
    picture=item(81,xy+words(1,2,0,0,8,4,80,40,120,96,0,0xcc0020,8,4)+bmi+bytes(range(96)))
    comment=item(70,words(5)+b"hello"+bytes(3))
    items=[line,groups,region,gradient,text,picture,comment]
    detailed=doc(items,108)
    return [simple,old,colors,detailed],items


def broken(exe,cases,items):
    simple,old,colors,detailed=cases
    altered=[change(simple,k,n) for k,n in (
        (0,2),(4,100),(40,1),(44,2),(48,400),(52,2),(52,4),(52,0xffffffff),(56,0x10001),
        (60,0xfffffff0),(64,100),(68,1),(72,0),(76,0),(80,0xffffffff),(84,0),
        (88,1),(88,14),(88,69),(88,159),(92,3),(92,65540),
        (-20,1),(-16,19),(-12,7),(-8,8),(-4,0),(-4,len(simple)))]
    altered.extend([change(old,100,0xdc00),change(old,64,108),change(old,60,3),
                    change(colors,88,1),change(colors,96,1),change(colors,-20,1),change(colors,-24,20),
                    change(colors,-16,20),change(colors,-4,len(colors))])
    # All outer lengths and final fields remain valid in these cases.
    for row,at,n in [(0,24,2),(0,24,0xffffffff),(1,24,1),(1,28,5),(1,32,3),
                     (2,24,16),(2,32,64),(2,40,2),(3,24,8),(3,32,3),
                     (4,44,3),(4,48,80),(4,72,84),(4,52,0x2000),
                     (5,48,100),(5,52,48),(5,56,80),(5,60,80),(5,84,0xffffffff),
                     (5,88,0x80000000),(5,96,1),(5,100,4),(6,8,10)]:
        values=items[:]
        values[row]=change(items[row],at,n)
        altered.append(doc(values,108))
    for variant in ("emf-eof-zero","emf-eof-total"):
        for middle in ([shape()],[shape(),items[4]],[shape(),items[5]]):
            altered.append(doc(middle,108,variant=variant))
        altered.append(doc([shape(),shape()],88,variant=variant))
        test=doc([shape(),shape()],108,variant=variant)
        altered.extend([change(test,-8,16),change(test,-4,87),change(test,56,1 if variant=="emf-eof-zero" else 0)])
    for i,b in enumerate(altered):
        _,cs,rs=trial(exe,b+bytes(197),["emf"],"--allow-partial")
        assert not rs and all(x["grade"]!="structured" for x in cs),(i,cs)
    for flags in (("--max-record",len(detailed)-1),("--read",f"1:{len(detailed)-1}"),
                  ("--match-sha256",digest(detailed+b"!")),("--gap",f"{len(detailed)-4}:1"),
                  ("--gap","108:1"),("--gap","40:3")):
        assert not trial(exe,detailed,["emf"],*flags,"--allow-partial")[2]
    assert not trial(exe,detailed[:-1],["emf"])[2]
    # The palette itself has no checksum. Changing a color doesn't
    # alter the record chain but must fail an original digest filter.
    painted=change(colors,-12,1)
    _,cs,rs=trial(exe,painted,["emf"])
    assert cs[0]["grade"]=="structured" and rs[0]["sha256"]==digest(painted)!=digest(colors)
    assert not trial(exe,painted,["emf"],"--match-sha256",digest(colors))[2]
    start=detailed.index(bytes(range(96)))+20
    for allow in ([],["--allow-partial"]):
        _,cs,rs=trial(exe,detailed,["emf"],"--gap",f"{start}:7",*allow)
        assert len(cs)==1 and cs[0]["grade"]=="partial"
        assert [r["sha256"] for r in rs]==([digest(detailed[:start]),digest(detailed[start+7:])] if allow else [])
    print("FC03m damage",len(altered),7,2,flush=True)


def together(exe,old,objects):
    prefix=bytes(181)+b" EMF"+bytes(17)
    data=prefix+b"".join(v for v,_ in objects)+bytes(512)
    want={}
    pos=len(prefix)
    for b,kind in objects:
        want[pos]=(kind,len(b),digest(b))
        pos+=len(b)
    with TemporaryDirectory() as root:
        j=Job(exe,Path(root),"emf",data)
        if old:
            j.exe=old
            j.plan(fail=True)
            j.exe=exe
        result,got=j.run("--window",17,"--save-index")
        cs=result["candidates"]
        assert sorted(got)==sorted(b for b,_ in objects)
        assert len(cs)==len(want)==len(result["receipts"])
        receipts={r["candidate_id"]:r["sha256"] for r in result["receipts"]}
        for row in cs:
            assert row["grade"]=="structured" and row["driver"]=="emf"
            off=row["region"]["offset"]
            assert want.pop(off)==(row["codec"],row["region"]["length"],receipts[row["id"]])
            assert ("nonstandard" in row["evidence"][1]["reason"])==(row["codec"]!="emf")
        assert not want and (j.root/"source").read_bytes()==data
        key=result["summary"]["index_id"]
        flags=("--window",17,"--match-sha256",digest(objects[2][0]))
        original,b=j.run(*flags)
        reused,c=j.run(*flags,"--from-index",key)
        assert b==c==[objects[2][0]]
        compare(reused,original)
        deny(j,"--window",17,"--gap","240:2","--from-index",key)
        print("FC03m adjacent",len(cs),sum(map(len,got)),len(prefix),17,flush=True)


def restart(exe,worker,raw):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        b=bytes(513)+raw+bytes(59)
        spec=striped(root,b+bytes(-len(b)%2048),512,4)
        members=[Path(m["path"]) for m in spec["members"]]
        originals=[p.read_bytes() for p in members]
        ref=None
        for stage in ("run","created","writing","published","done"):
            j=Interrupted(exe,worker,root/stage,spec,("--driver","emf","--read",f"513:{len(raw)}"))
            p=j.plan("--save-index")
            if stage=="run":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r=j.report(p)
            assert j.files(p,r)==[raw] and r["candidates"][0]["region"]==dict(offset=513,length=len(raw))
            if ref is None:
                ref=r
            compare(r,ref)
            before=snapshot(j.out)
            j.call("resume",p)
            compare(j.report(p),ref)
            assert before==snapshot(j.out)
        assert originals==[p.read_bytes() for p in members]
        print("FC03m restart",4,513,len(raw),flush=True)


def independent(exe,tools):
    def run(*args):
        subprocess.run(list(map(str,args)),cwd=base,capture_output=True,check=True,timeout=90)
    with TemporaryDirectory() as tmp:
        base=Path(tmp)
        run("gcc","-std=c11","-O2","-I"+str(tools/"include"),"-L"+str(tools/"lib/x86_64-linux-gnu"),
            FIXTURES/"chart.c","-o",base/"chart","-luemf","-lm")
        for n in (1,15,1400):
            run(base/"chart",f"chart-{n}.emf",n)
        run(sys.executable,FIXTURES/"drawing.py")
        for n in (1,16,1800):
            run("java","-Djava.awt.headless=true","-cp",str(tools/"share/java/*"),
                FIXTURES/"Chart.java",f"hep-{n}.emf",n)
        for name,codec in (("chart","emf-eof-total"),("drawing","emf-eof-zero"),("hep","emf")):
            paths=sorted(base.glob(name+"-*.emf"))
            assert len(paths)==3
            records,shapes,total=0,0,0
            for path in paths:
                raw=path.read_bytes()
                # Render only byte-identical, locally generated originals
                # in this temporary lab. Runtime recovery never renders.
                with TemporaryDirectory() as place:
                    j=Job(exe,Path(place),"emf",bytes(31)+raw+bytes(256))
                    r,got=j.run("--window",8191)
                    assert got==[raw] and r["receipts"][0]["sha256"]==digest(raw)
                    row,=r["candidates"]
                    assert row["grade"]=="structured" and row["codec"]==codec
                    copy=j.out/("job-"+r["summary"]["job_id"])/r["receipts"][0]["file"]
                    svg=path.with_suffix(".svg")
                    run("emf2svg-conv","-i",copy,"-o",svg)
                    elements=Counter(v.tag.rsplit("}",1)[-1] for v in ET.parse(svg).iter())
                n=int(path.stem.split("-")[1])
                assert elements["rect"]==elements["ellipse"]==n
                assert elements["path"]==n*(1 if name=="drawing" else 2)
                assert elements["image"]==elements["text"]==int(name=="hep" and n>1)
                units=integer(raw,52)
                assert f", {units} records," in row["evidence"][1]["reason"]
                records+=units
                shapes+=sum(elements[k] for k in ("rect","ellipse","path","image","text"))
                total+=len(raw)
            print("FC03m writer",name,len(paths),total,records,shapes,flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    cases,items=record_cases()
    variants=["emf-eof-zero","emf-eof-total"]
    objects=[(b,"emf") for b in cases]+[(doc([shape(),shape()],108,variant=v),v) for v in variants]
    together(exe,old,objects)
    broken(exe,cases,items)
    if os.getenv("DRE_RESTART_TEST"):
        restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),cases[-1])
    if os.getenv("DRE_EMF_ROOT"):
        independent(exe,Path(os.environ["DRE_EMF_ROOT"]).resolve(strict=True))

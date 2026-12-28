"""FC06d. Count all whole translog operations, never claim a durable cutoff."""
import json
import os
from pathlib import Path
from struct import pack
import sys
from tempfile import TemporaryDirectory
from zlib import crc32

from acceptance import digest
from binary import packed, trial
from formatcases import no_export
from recordcases import incomplete

MAGIC=b"\x3f\xd7\x6c\x17\x08translog"
ORIGINALS=[
    "fdc622f0252c96d039feaa4746417b94d8c1a470ec80425a49279d34ab0d7f8d",
    "5c218e1e2f4e33590754f3fe2721f496dd87c0d10388e05b845fa426e3331c4c",
    "52b0e6e2f613de0056cebf461417006ef8a7b151139ece13d236db6e5b443298",
    "a48829fab1a6aaf90ede48832a81948204a8f6d68dc8d8ec05ea535b38caead9",
    "1a46a904e6a514f77456840341112bd72f391b02f7f2c599e00e499524fed4e2",
    "34381c82508987e766deeceebf74db62b5e3bff40de46e4c7455048a5efed619",
    "84d31388f444d19ca3d9954d1206c73c84210a5988c5f75eba8939b8bc1c60c7",
]


def checked(b):
    return b+pack(">I",crc32(b))


def header(uuid=b"sample-session-A",term=7,version=3):
    return checked(MAGIC+pack(">ii",version,len(uuid))+uuid+pack(">q",term))


def vint(n):
    assert n>=0
    v=bytearray()
    while n>=128:
        v.append((n&127)|128)
        n>>=7
    return bytes(v)+bytes([n])


def blob(b):
    return vint(len(b))+b


def event(body):
    return pack(">I",len(body)+4)+checked(body)


def noop(seq=0,term=6,reason=b"synthetic note"):
    return event(b"\x04"+pack(">qq",seq,term)+blob(reason))


def index(fmt,seq,*,kind=2,size=900,route=True):
    b=bytes([kind,fmt])+blob(b"item")
    if fmt<11:b+=blob(b"_doc")
    b+=blob(b'{"value":"' + b"c"*size + b'"}')
    b+=b"\x01"+blob(b"demo") if route else b"\0"
    b+=pack(">q",3)
    if fmt==9:b+=b"\0"
    return event(b+pack(">qqq",-1,seq,7))


def delete(fmt,seq):
    b=bytes([3,fmt])
    if fmt<7:b+=blob(b"_doc")
    b+=blob(b"item")
    if fmt<7:b+=blob(b"_id")+blob(b"item")
    b+=pack(">q",3)
    if fmt==5:b+=b"\0"
    return event(b+pack(">qq",seq,7))


def samples():
    src={"noop":(header()+noop(),1),"empty-reason":(header()+noop(reason=b""),1)}
    for version in (9,10,11):
        for kind in (1,2):
            for size in (1,8193,100073):
                log=header()+index(version,3,kind=kind,size=size,route=kind==2)+delete(version-4,4)+noop(5)
                src[f"v{version}-{kind}-{size}"]=(log,3)
    src["long"]=(header()+b"".join(noop(i) for i in range(1051)),1051)
    return src


def verify(c,r,expected):
    assert len(c)==len(r)==len(expected),(len(c),len(r),len(expected))
    assert len({v["candidate_id"] for v in r})==len(c)
    entries={v["candidate_id"]:v for v in r}
    for item in c:
        pos=item["region"]["offset"]
        b,n=expected[pos]
        assert item["driver"]=="translog" and item["codec"]=="es-translog-v3"
        assert item["region"]["length"]==item["readable"]==len(b),(pos,n,item["evidence"][:2])
        assert item["grade"]=="partial" and item["disposition"]=="fragments"
        assert item["version"]=="unknown" and item["provenance"]=="unknown"
        finding=item["evidence"][1]
        assert finding["result"]=="prefix" and f"CRC32: {n}," in finding["reason"]
        assert "commit state unknown" in finding["reason"]
        rec=entries[item["id"]]
        assert rec["sha256"]==digest(b) and rec["verified"] and rec["file"].endswith(".part")
    report=json.dumps([c,r])
    assert "synthetic note" not in report and "sample-session" not in report


def exact(exe,items):
    src={k:b for k,(b,n) in items.items()}
    assert len(set(map(digest,src.values())))==len(src)
    for layout in ("aligned","shifted","joined"):
        if layout=="joined":
            raw=bytearray()
            at={}
            for k,b in src.items():
                at[len(raw)]=k
                raw+=b
        else:raw,at=packed(src,layout=="aligned")
        args=["--window","89"] if layout=="joined" else []
        _,c,r=trial(exe,raw,["translog"],"--allow-partial",*args)
        verify(c,r,{pos:items[k] for pos,k in at.items()})
    print("FC06d",len(items),"logs",sum(n for _,n in items.values()),"operations",
          sum(map(len,src.values())),"bytes, aligned, shifted, joined",flush=True)


def flip(b,i):
    a=bytearray(b)
    a[i]^=1
    return bytes(a)


def controls(exe):
    h=header()
    first=h+noop()
    stop=len(first)
    raw=first+index(11,1,size=99002)+delete(7,2)
    cut=len(raw)-len(delete(7,2))
    bad=[first[:i] for i in (1,13,21,len(h)-1,len(h),len(h)+5,stop-1)]
    bad+=[flip(first,i) for i in (0,4,9,13,18,24,len(h)-2,len(h)+4,stop-1)]
    bad+=[head+noop() for head in (header(version=2),header(term=-1),header(b""),header(b"time\nline"),
                                   header(b"u"*1025),header(term=3))]
    bad+=[h+op for op in (noop(-1),noop(term=-1),index(12,0),index(8,0),index(11,0,kind=8),delete(4,0),
                          delete(8,0),pack(">I",0x80000000)+bytes(40),bytes(30))]
    # Invalid structures even when the operation CRC32 itself is correct.
    for value in (b"\x01\xc0\x81",b"\x01\xe0\x80\xaf",b"\x80\x00",b"\x01\xfe",b"\x01\x80",b"\x01xy",
                  b"\xff\xff\xff\xff\x10",b"\x08short",b"\x01\xf0\x90\x80\x80"):
        bad.append(h+event(b"\x04"+pack(">qq",1,7)+value))
    op=index(11,1)[4:-4]
    located=op.index(blob(b"demo"))
    bad.extend([h+event(op[:located-1]+b"\x03"+op[located:]),
                h+event(op[:7]+vint(0x7fffffff)+op[9:]),h+event(op[:-1]),h+event(op+b"x")])
    for item in bad:no_export(exe,"translog",item)
    for i in (0,13,len(h)-1,len(h),len(h)+18,stop-1):
        no_export(exe,"translog",raw,"--gap",f"{i}:1")
    for opts in (["--read",f"1:{len(raw)-1}"],["--directory","unknown"],["--max-record",str(stop-1)]):
        no_export(exe,"translog",raw,*opts)
    for i in (stop,stop+1,stop+7,stop+9500,cut-1,cut,cut+9,len(raw)-1):
        expected=first if i<cut else raw[:cut]
        for b,args in ((raw[:i],[]),(flip(raw,i),[]),(raw,["--gap",f"{i}:1"]),
                       (raw,["--max-record",str(i)])):
            _,c,r=trial(exe,b,["translog"],"--allow-partial",*args)
            verify(c,r,{0:(expected,1 if i<cut else 2)})
    incomplete(exe,"translog",raw,raw)
    incomplete(exe,"translog",raw,first,"--gap",f"{stop+25}:2")
    pos=(4<<20)-5
    _,c,r=trial(exe,b"."*pos+raw,["lucene","translog"],"--allow-partial","--window","510")
    verify([item for item in c if item["driver"]=="translog"],r,{pos:(raw,3)})
    assert not any(x["disposition"]!="withheld" for x in c if x["driver"]=="lucene")
    print("FC06d",len(bad),"bad records, 6 header or first-record losses, 32 cutoffs, grant, seam, mixed drivers",flush=True)


def logic(exe):
    import squashfs
    from streams import exercise,one
    raw=header()+noop()+index(11,1)+delete(7,2)
    image=squashfs.make({"records":raw},alias=False)
    _,c,r=exercise(exe,image,"squashfs",formats=("translog","lucene"))
    assert one(r)["sha256"]==digest(raw)
    obs=one(x for x in one(c)["stream_check"]["records"] if x["driver"]=="translog")
    assert obs["grade"]=="partial" and obs["readable"]==len(raw)
    assert obs["region"]==dict(offset=0,length=len(raw))
    print("FC06d one mapped file, logical records independent of delivery",flush=True)


def resume(exe,worker):
    from restart import Job,compare
    items=[header()+noop(i) for i in range(79)]
    with TemporaryDirectory() as d:
        root=Path(d)
        image=root/"in"
        image.write_bytes(b"".join(items))
        image.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(image))],target="m")
        ref=None
        for phase in ("direct","validation-batch","published"):
            j=Job(exe,worker,root/phase,spec,["--driver","translog","--allow-partial"])
            p=j.plan()
            if phase=="direct":j.call("run",p)
            else:
                before=j.stop(p,phase,second=phase=="validation-batch")
                if phase=="validation-batch":assert len(before["candidates"])==64
                j.call("resume",p)
            r=j.report(p)
            assert j.files(p,r)==items
            if ref is None:ref=r
            compare(r,ref)
            j.call("resume",p)
            compare(j.report(p),ref)
    print("FC06d 79 adjacent files, validation and publication restarts",flush=True)


def upstream(exe,root,old=None):
    inputs={}
    for i,count in enumerate((1,1,1,71,820,4,20)):
        raw=(root/f"translog-{i}.tlog").read_bytes()
        assert digest(raw)==ORIGINALS[i],i
        inputs[f"case{i}"]=raw,count
    exact(exe,inputs)
    if old is None:return
    import lucene
    import ruleledger
    assert digest(old.read_bytes())==ruleledger.OLD[0]
    src={k:v[0] for k,v in inputs.items()}
    for aligned in (True,False):
        raw,at=lucene.image_for(src,aligned)
        with TemporaryDirectory() as d:
            before=ruleledger.reference(Path(d),raw,src,old,None)
        assert len(before)==6 and not any(before.values())
        _,c,r=trial(exe,raw,["translog","lucene"],"--allow-partial")
        verify([x for x in c if x["driver"]=="translog"],r,{pos:inputs[k] for pos,k in at.items()})
    print("FC06d official files in both layouts, six prior modes, old exact 0, DRE 7",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    exe=Path(sys.argv[1]).resolve()
    if len(sys.argv) in (3,4):
        upstream(exe,Path(sys.argv[2]),Path(sys.argv[3]).resolve() if len(sys.argv)==4 else None)
    else:
        assert len(sys.argv)==2
        exact(exe,samples())
        controls(exe)
        if worker:=os.getenv("DRE_RESTART_TEST"):
            logic(exe)
            resume(exe,Path(worker).resolve())

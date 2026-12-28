"""Compare physical tar bytes, record boundaries and interrupted prefixes."""
import io
import os
from pathlib import Path
from random import Random
import subprocess
import sys
import tarfile as tar
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from formatcases import no_export, score
from restart import Job, compare
from storage import striped


def archive(entries, fmt=tar.USTAR_FORMAT, padded=False):
    output=io.BytesIO()
    with tar.open(fileobj=output,mode="w:",format=fmt) as tf:
        for name, data in entries:
            h=tar.TarInfo(name)
            if isinstance(data, bytes):
                h.size=len(data)
                tf.addfile(h,io.BytesIO(data))
            else:
                h.type, h.linkname=data
                tf.addfile(h)
        stop=tf.offset+1024
    item=output.getvalue()
    assert stop<=len(item) and not any(item[stop-1024:])
    with tar.open(fileobj=io.BytesIO(item),mode="r:") as tf:
        assert len(tf.getmembers())==len(entries)
        for h, (name,data) in zip(tf.getmembers(),entries):
            assert h.name==name
            if isinstance(data,bytes):
                assert h.isfile() and tf.extractfile(h).read()==data
    return item if padded else item[:stop]


def files():
    cases={}
    for length in (0,1,511,512,513,8192,8193):
        data=Random(length).randbytes(length)
        cases["size-"+str(length)]=archive([("test",data)])
    entries=[("root",(tar.DIRTYPE,"")),("root/f",b"x"*871),("hard",(tar.LNKTYPE,"root/f")),
             ("sym",(tar.SYMTYPE,"root/f")),("fifo",(tar.FIFOTYPE,""))]
    cases["links"]=archive(entries)
    long="a"*206
    for fmt,kind in [(tar.PAX_FORMAT,"pax"),(tar.GNU_FORMAT,"gnu")]:
        cases[kind]=archive([(long,b"hello"),("s"*104,(tar.SYMTYPE,long)),("end",b"")],fmt)
    cases["unicode"]=archive([("多层目录/一份报告.txt",b"sample")],tar.PAX_FORMAT)
    cases["zeros"]=archive([("allzero",bytes(28672)),("end",b"B")])
    cases["many"]=archive([("dir/a"+str(i),bytes([i%256])*(i%513)) for i in range(223)])
    if os.getenv("DRE_ARCHIVE")=="1":
        with TemporaryDirectory() as d:
            root=Path(d)
            (root/"source").write_bytes(b"gnu"+b"a"*1337)
            (root/"source2").hardlink_to(root/"source")
            for fmt in ("gnu","posix","ustar"):
                options=["--pax-option=delete=atime,delete=ctime,exthdr.name=%d/PaxHeaders/%f",
                         "--mtime=@1.1"] if fmt=="posix" else ["--mtime=@1"]
                data=subprocess.check_output(["tar","--format="+fmt,*options,"--owner=1",
                    "--group=1","-c","-b","1","-f","-","source","source2"],cwd=root)
                with tar.open(fileobj=io.BytesIO(data),mode="r:") as tf:
                    contents=tf.getmembers()
                    assert contents[1].islnk() and contents[1].offset_data+1024==len(data)
                cases["unix-"+fmt]=data
    return cases


def incomplete(exe, item, expected, *flags):
    for options in ([],["--allow-partial"],["--allow-partial","--match-sha256",digest(expected)]):
        s,c,r=trial(exe,item,["tar"],*flags,*options)
        x,=[x for x in c if x["region"]["offset"]==0]
        assert s["status"]=="partial" and x["grade"]=="partial" and x["region"]["length"]==len(expected), (s,x)
        if options==["--allow-partial"]:
            assert len(r)==1 and r[0]["sha256"]==digest(expected) and x["disposition"]=="fragments"
        else:
            assert not r


def controls(exe,items):
    one=items["size-513"]
    assert len(one)==2560
    for n in (1,511,512,513,1024):
        incomplete(exe,one[:-n],one[:-1024])
    incomplete(exe,one,one[:-1024],"--gap",f"{len(one)-2}:1")
    incomplete(exe,one,one[:-1024],"--max-record",len(one)-1)
    incomplete(exe,one[:-1]+b"!",one[:-1024])
    no_export(exe,"tar",one[:-1025])
    no_export(exe,"tar",one,"--max-record",1535)
    no_export(exe,"tar",one,"--read","1:2559")
    no_export(exe,"tar",one,"--directory","folder")
    no_export(exe,"tar",one,"--gap","32:1")
    bad=bytearray(one)
    bad[3]^=1
    no_export(exe,"tar",bad,grade="invalid")
    # Tar headers have a checksum, but the file data does not.
    bad[3]^=1
    bad[632]^=1
    _,c,r=trial(exe,bad,["tar"])
    assert len(r)==len(c)==1 and c[0]["grade"]=="structured" and r[0]["sha256"]==digest(bad)
    no_export(exe,"tar",bad,"--match-sha256",digest(one))
    _,c,r=trial(exe,one,["tar"],"--gap","533:11","--allow-partial")
    assert len(c)==1 and c[0]["grade"]=="partial" and [v["sha256"] for v in r]==[digest(one[:533]),digest(one[544:])]
    # A plausible header cut off at the authorized end cannot extend the grant.
    off=(4<<20)-259
    _,c,r=trial(exe,b"z"*off+one+b".",["tar"],"--gap",f"{off+len(one)}:1","--window",97)
    assert len(c)==len(r)==1 and c[0]["region"]["offset"]==off and r[0]["sha256"]==digest(one)
    assert "257" in c[0]["evidence"][0]["reason"]
    print("FC04d tar bad checksum, altered data, grant, gaps, edge sizes, missing terminator and partial prefix passed",flush=True)


def nested(exe):
    inner=archive([("name",b"abc")])
    outer=archive([("demo",b"b"*512),("keep",inner),("third",b"after")])
    _,c,r=trial(exe,outer,["tar"])
    assert [x["region"]["offset"] for x in c]==[0,1536]
    assert [x["sha256"] for x in r]==[digest(outer),digest(inner)]
    s,_,r=trial(exe,outer,["tar"],"--outer-only")
    assert len(r)==1 and r[0]["sha256"]==digest(outer) and s["nested_report_only"]==1
    _,_,r=trial(exe,outer,["tar"],"--outer-only","--match-sha256",digest(inner))
    assert len(r)==1 and r[0]["sha256"]==digest(inner)
    # If an earlier header is gone we still have a useful, valid suffix.
    three=bytearray(archive([("first",b"x"),("second",b"y"),("third",b"z")]))
    three[1026]^=1
    _,c,r=trial(exe,three,["tar"],"--allow-partial")
    assert [x["grade"] for x in c]==["partial","invalid","structured"]
    assert [x["sha256"] for x in r]==[digest(three[:1024]),digest(three[2048:])]
    padded=archive([("name",b"abc")],padded=True)
    _,c,r=trial(exe,padded+inner,["tar"])
    assert [x["region"]["offset"] for x in c]==[0,len(padded)]
    assert all(x["region"]["length"]==len(inner) for x in c)
    assert len(r)==2 and all(x["sha256"]==digest(inner) for x in r)
    print("FC04d tar two nested origins, damaged middle, independent suffix and optional record padding passed",flush=True)


def restart(exe,worker,kind,items):
    image=b"".join(items)
    with TemporaryDirectory() as name:
        root=Path(name)
        spec=striped(root,image+bytes(-len(image)%2048),512,4)
        def check(label,stop):
            job=Job(exe,worker,root/label,spec,["--driver",kind,"--window",251])
            p=job.plan()
            if stop:
                partial=job.stop(p,"validation-batch",second=True)
                assert len(partial["candidates"])==1 and not partial.get("receipts")
                job.call("resume",p)
            else:
                job.call("run",p)
            r=job.report(p)
            assert len(r["candidates"])==len(items) and job.files(p,r)==items
            job.call("resume",p)
            compare(job.report(p),r)
            return r
        direct=check("direct",False)
        resumed=check("resumed",True)
        compare(resumed,direct)
        print("FC04 records",kind,"4 sources, interrupted after 64 markers, no false suffix or duplicate",len(items),
              "objects",len(image),"bytes, read",direct["summary"]["read_bytes"],resumed["summary"]["read_bytes"],flush=True)


def run(exe,legacy):
    items=files()
    score(exe,"tar",items,{k:"structured" for k in items},legacy)
    controls(exe,items)
    nested(exe)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        restart(exe,Path(worker),"tar",[items["many"],items["pax"],items["gnu"]])


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0:
        raise SystemExit("Use the designated lab")
    run(Path(sys.argv[1]).resolve(),Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None)

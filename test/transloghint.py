"""FC06e. Legacy opaque blocks are never proof of a translog."""
from pathlib import Path
from tempfile import TemporaryDirectory
import os
import sys

from acceptance import cli,digest
from binary import trial
from formatcases import no_export
import translogs

RULE="translog-hint"
TAG=b"\0TRC"


def block(n,v=b"x"):
    return TAG+v*(n-len(TAG))


def check(exe,raw,items,*opts,rules=(RULE,)):
    _,c,r=trial(exe,raw,list(rules),"--allow-partial",*opts)
    rows=[x for x in c if x["driver"]==RULE and x["disposition"]=="fragments"]
    assert len(rows)==len(items),(len(rows),len(items))
    saved={z["candidate_id"]:z for z in r}
    for x,(pos,b) in zip(rows,items,strict=True):
        assert x["grade"]=="partial" and x["codec"]=="legacy-block-hint" and x["version"]=="unknown"
        assert x["region"]==dict(offset=pos,length=len(b)) and x["readable"]==len(b)
        assert "type and end unknown" in x["evidence"][1]["reason"]
        item=saved[x["id"]]
        assert item["file"].endswith(".part") and item["verified"] and item["sha256"]==digest(b)
    return c,r


def controls(exe):
    for width in (512,1024,2048,4096,8192,16384,32768,65536):
        a=block(width)+b"c"+bytes(width-1)
        b=block(width,b"b")
        before=b"1234567"
        data=before+a+b+bytes(width)+b"other"*width
        opts=["--hint-block-size",str(width)]
        check(exe,data,[(7,a),(7+2*width,b)],*opts,"--window","111")
        check(exe,data,[(7,a[:width]),(7+2*width,b)],*opts,"--gap",f"{width+9}:1")
        no_export(exe,RULE,a,*opts,"--gap",f"{width-1}:1")
        no_export(exe,RULE,a[:width-1],*opts)
    a=block(4096)
    b=translogs.header()+translogs.noop()
    c,r=check(exe,a+b.ljust(8192,b"\0"),[(0,a)],rules=(RULE,"translog"))
    assert len(c)==len(r)==2 and {item["sha256"] for item in r}=={digest(a),digest(b)}
    check(exe,b,[],rules=(RULE,))
    assert not trial(exe,a,["translog"],"--allow-partial")[1]
    assert not trial(exe,a,[],"--allow-partial")[1]
    assert not trial(exe,a,[RULE])[2]
    no_export(exe,RULE,a,"--match-sha256",digest(a))
    no_export(exe,RULE,a,"--directory","only")
    check(exe,a+b"a"*4096,[(0,a)],"--max-record","8191")
    pos=(4<<20)-2
    check(exe,bytes(pos)+a,[(pos,a)],"--window","1023")
    with TemporaryDirectory() as directory:
        root=Path(directory)
        out,work=root/"out",root/"work"
        out.mkdir()
        work.mkdir()
        p=root/"source"
        p.write_bytes(a)
        p.chmod(0o400)
        def plan(rule,*args,fail=False):
            return cli(exe,"plan","--source",p,"--work",work,"--output",out,"--driver",rule,*args,fail=fail)
        assert plan(RULE)==plan(RULE,"--hint-block-size",4096)
        assert plan(RULE)!=plan(RULE,"--hint-block-size",512)
        for val in (-6,256,513,65537):
            plan(RULE,"--hint-block-size",val,fail=True)
        plan(RULE,"--max-record",512,fail=True)
        plan("translog","--hint-block-size",4096,fail=True)
        assert not list(out.iterdir()) and not list(work.iterdir())
    print("FC06e eight widths, mixed boundaries, seam, gaps, six rejected plans",flush=True)


def logical(exe):
    import squashfs
    from streams import exercise,one
    a=block(1024)
    b=translogs.header()+translogs.noop()
    data=a+b.ljust(4096,b"\0")
    image=squashfs.make({"only":data},alias=False)
    _,c,r=exercise(exe,image,"squashfs","--hint-block-size","1024",formats=(RULE,"translog"))
    assert one(r)["sha256"]==digest(data)
    rows=one(c)["stream_check"]["records"]
    assert all(x["grade"]=="partial" for x in rows)
    assert sorted((x["region"]["offset"],x["driver"],x["readable"]) for x in rows)==[
        (0,RULE,1024),(1024,"translog",len(b))]
    print("FC06e logical marker and v3 operations, one file only",flush=True)


def restarts(exe,worker):
    from restart import Job,compare
    a=block(512)
    b=translogs.header()+translogs.noop()
    data=bytes((4<<20)-2)+(a+b)*71
    with TemporaryDirectory() as d:
        root=Path(d)
        image=root/"disk"
        image.write_bytes(data)
        image.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(image))],target="m")
        original=None
        for phase in ("direct","batch","validation-batch","published"):
            j=Job(exe,worker,root/phase,spec,["--driver",RULE,"--driver","translog",
                       "--hint-block-size","512","--allow-partial","--max-candidates","142"])
            p=j.plan()
            if phase=="direct":j.call("run",p)
            else:
                before=j.stop(p,phase,second=phase=="validation-batch")
                if phase=="validation-batch":assert len(before["candidates"])==64
                j.call("resume",p)
            r=j.report(p)
            assert len(r["candidates"])==142
            assert j.files(p,r)==[b]*71+[a]*71
            if original is None:original=r
            compare(r,original)
            j.call("resume",p)
            compare(j.report(p),original)
    print("FC06e 142 adjacent mixed records, 4 MiB seam, three process exits",flush=True)


def report(exe,old):
    import ruleledger as m
    assert digest(old.read_bytes())==m.OLD[0]
    b=block(131072)
    sizes=[0,512,1024,2048,4096,65536]
    out={}
    for name,pos in (("sector",65536),("shift",79)):
        raw=bytes(pos)+b+bytes(4*65536-pos-len(b))
        with TemporaryDirectory() as t:
            ref=m.reference(Path(t),raw,{"F063":b},old,None)
        assert set(ref)=={str(n) for n in sizes}
        for width in sizes:
            extra=["--hint-block-size",str(width)] if width else []
            _,r=check(exe,raw,[(pos,b)],*extra)
            assert len(r)==1
            assert ref[str(width)]==({"F063"} if name=="sector" else set()),(name,width,ref)
        out[name]=[str(n) for n in sizes if ref[str(n)]]
        no_export(exe,RULE,raw,"--gap",f"{pos}:1")
        print("FC06e F063",name,"DRE six widths, old",len(out[name]),flush=True)
    return {"F063":out}


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    exe=Path(sys.argv[1]).resolve()
    controls(exe)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        logical(exe)
        restarts(exe,Path(worker).resolve())
    if len(sys.argv)==3:report(exe,Path(sys.argv[2]).resolve())

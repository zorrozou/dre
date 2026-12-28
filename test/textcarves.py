"""FC06b. Raw text delivery, logical observations and actual exits."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from binary import trial
from restart import Job, compare
from textsamples import examples, layout

LABELS=("cpp python java go rust javascript typescript shell ruby php perl "
        "makefile cmake dockerfile sql html css markdown json yaml xml toml "
        "ini dotenv csv lua kotlin swift scala haskell r tex graphql").split()
KINDS={f"T{i:03d}":v for i,v in enumerate(LABELS,1)}
WIDTH=4096


def verify(c,r,expected):
    assert len(c)==len(r)==len(expected),(len(c),len(r),len(expected))
    saved={i["candidate_id"]:i for i in r}
    assert set(saved)=={x["id"] for x in c}
    for x,(start,kind,b) in zip(c,expected,strict=True):
        assert x["driver"]=="text" and x["codec"]==kind,(start,x["codec"],kind)
        assert x["grade"]=="partial" and x["disposition"]=="fragments"
        assert x["region"]==dict(offset=start,length=len(b)) and x["readable"]==len(b)
        assert x["version"]==x["provenance"]=="unknown" and "checked_sha256" not in x
        first,second=x["evidence"][:2]
        assert first["check"]=="text-heuristic" and first["result"]=="passed"
        assert second["check"]=="boundary-check" and second["result"]=="prefix"
        assert "minimum score" in second["reason"] and "boundaries unknown" in second["reason"]
        assert "signature" not in json.dumps(x)
        item=saved[x["id"]]
        assert item["verified"] and item["sha256"]==digest(b) and item["file"].endswith(".part")
        assert item["logical"]==dict(offset=0,length=len(b))


def corpus(exe):
    assert len(KINDS)==33
    n=size=0
    for mode in (0,512,1024,2048,4096,65536):
        width=mode or WIDTH
        for which in ("first","second"):
            for shift,short in ((0,False),(73,False),(0,True)):
                data,at=layout(width,which,shift,short)
                opts=["--text-block-size",str(width)] if mode else []
                s,c,r=trial(exe,data,["text"],"--allow-partial",*opts)
                assert s["status"]=="partial"
                verify(c,r,[(pos,KINDS[k],b) for pos,(k,b,_) in at.items()])
                n+=len(at)
                size+=s["written"]
    assert n==1188
    print("FC06b 36 cases",n,"byte-identical blocks with correct labels,",size,"bytes",flush=True)


def intervals(exe):
    src=examples()
    short=src["T002"]
    a=short.ljust(WIDTH,b"\0")
    b=src["T004"].ljust(WIDTH,b"\0")
    blank=bytes(WIDTH)
    data=a*3+b*2+blank+a
    goal=[(0,"python",a*3),(3*WIDTH,"go",b*2),(6*WIDTH,"python",a)]
    for extra in ([],["--window","7"],["--window","513"],["--text-min-score","70"]):
        _,c,r=trial(exe,data,["text"],"--allow-partial",*extra)
        verify(c,r,goal)
    for opts in ([],["--allow-partial","--directory","x"],
                 ["--allow-partial","--match-sha256",digest(a*3)]):
        _,c,r=trial(exe,data,["text"],*opts)
        assert not r and len(c)==3 and all(x["disposition"]=="withheld" for x in c)
    for delta in (0,1,len(short),WIDTH-1):
        _,c,r=trial(exe,a*3,["text"],"--gap",f"{WIDTH+delta}:1","--allow-partial")
        verify(c,r,[(0,"python",a),(2*WIDTH,"python",a)])
    begin=117
    _,c,r=trial(exe,b"!"*begin+a+short+b[:31],["text"],"--read",f"{begin}:{WIDTH+len(short)}",
                "--allow-partial","--window","19")
    verify(c,r,[(begin,"python",a+short)])
    _,c,r=trial(exe,a*5,["text"],"--allow-partial","--max-record",str(2*WIDTH+43))
    verify(c,r,[(0,"python",a*2),(2*WIDTH,"python",a*2),(4*WIDTH,"python",a)])
    assert not trial(exe,data,["text"],"--text-min-score","100")[1]
    prose="这段普通的中文只出现在输入字节里，不应该出现在报告中。".encode()
    assert not trial(exe,prose,["text"])[1]
    _,c,r=trial(exe,prose,["text"],"--allow-partial","--text-min-score","40")
    verify(c,r,[(0,"plain",prose)])
    assert "只出现在输入" not in json.dumps([c,r],ensure_ascii=False)
    assert not trial(exe,a,[],"--allow-partial")[1]
    print("FC06b adjacent, cut, gap, grant, record cap, plain fallback and withholding",flush=True)


def arguments(exe):
    with TemporaryDirectory() as d:
        root=Path(d)
        image=root/"source"
        image.write_bytes(examples()["T002"].ljust(8192,b"\0"))
        image.chmod(0o400)
        out,work=root/"out",root/"jobs"
        out.mkdir()
        work.mkdir()
        def plan(driver,*opts,fail=False):
            return cli(exe,"plan","--driver",driver,"--source",image,"--output",out,"--work",work,*opts,fail=fail)
        p=plan("text")
        size,score="--text-block-size","--text-min-score"
        assert p==plan("text",size,4096,score,70)
        assert p["request"]["text_block_size"]==4096 and p["request"]["text_min_score"]==70
        assert len({p["id"],plan("text",size,512)["id"],plan("text",score,40)["id"]})==3
        for key,value in ((size,-1),(size,511),(size,513),(size,131072),(score,-1),(score,101),("--max-record",1024)):
            plan("text",key,value,fail=True)
        plan("gzip",size,512,fail=True)
        plan("gzip",score,70,fail=True)
        assert not list(out.iterdir()) and not list(work.iterdir())
    print("FC06b plan binding, nine rejected options",flush=True)


def logical(exe):
    import squashfs
    from streams import exercise, one
    src=examples("second")
    a=src["T019"].ljust(512,b"\0")
    b=src["T023"].ljust(512,b"\0")
    plain=b"Ordinary English in an unclassified block of prose."
    data=a*3+b+plain
    image=squashfs.make({"only":data},alias=False)
    assert data not in image
    _,c,r=exercise(exe,image,"squashfs","--text-block-size","512","--text-min-score","40",
                   formats=("text","gzip"))
    assert one(r)["sha256"]==digest(data)
    stream=one(c)["stream_check"]
    assert stream["markers"]==3
    assert [(x["codec"],x["region"]["offset"],x["readable"]) for x in stream["records"]]==[
        ("json",0,1536),("ini",1536,512),("plain",2048,len(plain))]
    assert all(x["driver"]=="text" and x["grade"]=="partial" for x in stream["records"])
    print("FC06b SquashFS 3 observations, one authorized file",flush=True)


def spaces(exe):
    import freecarves
    src=examples()["T002"].ljust(WIDTH,b"\0")
    data,mapped,at=freecarves.xfs_files({"same":src})
    data[at:at+WIDTH]=src
    _,h,_,r=freecarves.run(exe,"xfs",data,"--allow-partial",driver="text")
    assert h[mapped["same"]]["disposition"]=="withheld" and h[at]["carve_space"]["state"]=="free"
    verify([h[at]],r,[(at,"python",src)])
    print("FC06b XFS duplicate text: one free block, one withheld",flush=True)


def resume(exe,worker):
    from storage import striped
    src=examples()
    a=src["T002"].ljust(WIDTH,b"\0")
    b=src["T004"].ljust(WIDTH,b"\0")
    pieces=[a*3]+[b,a]*36
    at=(4<<20)-WIDTH
    data=bytes(at)+b"".join(pieces)
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=striped(root,data,512,4)
        ref=None
        for stage in ("direct","batch","validation-batch","published"):
            j=Job(exe,worker,root/stage,spec,["--driver","text","--driver","gzip",
                                            "--window","251","--allow-partial"])
            p=j.plan()
            if stage=="direct":
                j.call("run",p)
            else:
                partial=j.stop(p,stage,second=stage=="validation-batch")
                if stage=="validation-batch":assert len(partial["candidates"])==64
                j.call("resume",p)
            result=j.report(p)
            assert j.files(p,result)==pieces and len(result["candidates"])==73
            assert len(result["candidates"][0]["content"])==24
            assert all(x["grade"]=="partial" for x in result["candidates"])
            if ref is None:ref=result
            compare(result,ref)
            j.call("resume",p)
            compare(j.report(p),ref)
    print("FC06b four members, 4 MiB seam, 73 runs, scan/validation/publication restarts",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    exe=Path(sys.argv[1]).resolve()
    arguments(exe)
    intervals(exe)
    if os.getenv("DRE_TEXT_FULL")=="1":
        logical(exe)
        resume(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve())
        spaces(exe)
        corpus(exe)

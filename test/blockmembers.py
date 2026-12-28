"""OS01e. One gzip stream across independently bound members."""
from copy import deepcopy
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import cli,digest


def members(exe,d,sector,expected):
    with TemporaryDirectory(dir="/dev/shm") as tmp:
        check(exe,d,sector,expected,Path(tmp))


def check(exe,d,sector,expected,root):
    m=1<<20
    work,out,config,plan=[root/q for q in ("work","out","graph.json","p.json")]
    work.mkdir()
    out.mkdir()
    image=root/"rest"
    image.write_bytes(expected[17:]+bytes(512-(len(expected)-17)))
    opt=("--storage",config,"--driver","gzip")
    base=(*opt,"--work",work,"--output",out)
    def spec(a,b,kind="linear"):
        view=dict(id="assembled",kind=kind,inputs=["left","right"])
        if kind=="stripe":
            view["chunk"]=512
        return dict(members=[dict(id="left",**a),dict(id="right",**b)],
                    views=[view],target="assembled")
    def node(name,offset):
        return dict(path=str(d/name),device=True,read=dict(offset=offset,length=512))
    first=node("part",16385-495)
    whole=node("disk",m+16385-495)
    other=node("second",4096+17)
    sibling=node("sibling",17)
    regular=dict(path=str(image))
    control=dict(path=str(d/"whole"),read=dict(offset=20*m+17,length=512))
    cases=[
        spec(first,first),spec(whole,first),spec(first,whole),
        spec(whole,node("disk",20*m+17)),spec(first,control),
        spec(control,first),spec(dict(first,device=False),other),
        spec(dict(first,path=str(image)),other),
        spec(first,dict(missing_bytes=512,device=True)),
        spec(first,dict(other,read=dict(offset=m-1,length=512))),
        spec(first,dict(other,path=str(d/"link"))),
    ]
    for g in cases:
        config.write_text(json.dumps(g))
        cli(exe,"plan",*base,fail=True)
    config.write_text(json.dumps(spec(first,other)))
    for opts in [("--work",d/"shared","--output",out),("--work",work,"--output",d/"alias")]:
        cli(exe,"plan",*opt,*opts,fail=True)
    assert not any(work.iterdir()) and not any(out.iterdir())
    for a,b in [(whole,other),(first,other),(first,sibling),(first,regular)]:
        for kind in ("linear","stripe"):
            g=spec(a,b,kind)
            config.write_text(json.dumps(g))
            p=cli(exe,"plan",*base)
            assert "origin" not in p and len(p["origins"])==2 and len(p["placement"])==64
            assert ["block" in x for x in p["origins"]]==[True,"device" in b]
            assert "+linux-block/1" in p["algorithm"] and not p["request"].get("device")
            g["members"].reverse()
            config.write_text(json.dumps(g))
            assert p==cli(exe,"plan",*base)
            job=p["id"]
            auth=("--plan",plan,"--approve",job)
            ref=("--work",work,"--job",job)
            bad=deepcopy(p)
            bad["request"]["storage"]["members"][0].pop("device")
            plan.write_text(json.dumps(bad))
            cli(exe,"run",*auth,fail=True)
            plan.write_text(json.dumps(p))
            if b.get("device"):
                hold=os.open(b["path"],os.O_RDONLY|os.O_EXCL)
                try:
                    cli(exe,"run",*auth,fail=True)
                    left=os.open(a["path"],os.O_RDONLY|os.O_EXCL)
                    os.close(left)
                finally:
                    os.close(hold)
            assert not (work/("job-"+job)).exists() and not (out/("job-"+job)).exists()
            assert cli(exe,"run",*auth)["delivered"]==1
            r=cli(exe,"query",*ref)
            item,=r["candidates"]
            x,y=item["content"]
            assert (x["source_id"],x["physical"],x["length"])==("left",a["read"]["offset"]+495,17)
            assert (y["source_id"],y["physical"],y["length"])==("right",b.get("read",{}).get("offset",0),len(expected)-17)
            receipt,=r["receipts"]
            f=out/("job-"+job)/receipt["file"]
            assert f.read_bytes()==expected and receipt["sha256"]==digest(expected)
            inode=f.stat().st_ino
            cli(exe,"resume",*auth)
            assert f.stat().st_ino==inode and cli(exe,"query",*ref)["receipts"]==r["receipts"]
    print("OS01e graph",sector,"8 results, 8 resumes, 27 denials, 6 rollbacks")

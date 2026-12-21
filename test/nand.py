"""Regular NAND captures. No kernel flash emulation, no MTD access."""
from copy import deepcopy
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, record
from jffs2 import mini, object_at, published
from parity import fingerprint
from storage import storage_job


def capture(root, data, tags, size, ppb, split=False, area="main", marks=()):
    count=len(data)//size
    spare=len(tags)//count
    assert len(data)==size*count and len(tags)==spare*count
    parts=[data,tags] if split else [b"".join(data[i*size:(i+1)*size]+tags[i*spare:(i+1)*spare] for i in range(count))]
    members=[]
    for i,part in enumerate(parts):
        name=f"input-{i}"
        path=root/name
        path.write_bytes(part)
        path.chmod(0o400)
        members.append(dict(id=name,path=str(path)))
    cfg=dict(page_size=size,spare_size=spare,pages_per_block=ppb,area=area,marks=list(marks))
    layer=dict(id="pages",kind="nand",inputs=[m["id"] for m in members],nand=cfg)
    return dict(members=members,views=[layer],target="pages")


def mark(area,index,state):
    return dict(area=area,index=index,condition=state,source=f"report-{area}-{index}")


def maps(x):
    if isinstance(x,dict):
        if x.get("kind") in ("nand-page","nand-spare"):
            yield x
        for item in x.values():
            yield from maps(item)
    elif isinstance(x,list):
        for item in x:
            yield from maps(item)


def reject_ambiguous(exe):
    with TemporaryDirectory() as d:
        root=Path(d)
        work,out=root/"work",root/"out"
        work.mkdir()
        out.mkdir()
        cfg=root/"capture.json"
        raw=capture(root,bytes(8192),bytes(256),512,4,True)
        one=mark("main",1,"corrected")
        for i,patch in enumerate([
                dict(area="whole"),dict(page_size=511),dict(pages_per_block=3),
                dict(spare_size=17),dict(spare_size=0),dict(marks=[one,one]),
                dict(marks=[mark("block",4,"bad")]),dict(marks=[mark("main",1,"bad")]),
                dict(marks=[mark("spare",1,"unknown")]),dict(marks=[dict(one,source="")]),
                "other","none","length"]):
            spec=deepcopy(raw)
            layer=spec["views"][0]
            if patch=="other":
                layer["kind"]="linear"
            elif patch=="none":
                del layer["nand"]
            elif patch=="length":
                layer["length"]=8192
            else:
                layer["nand"].update(patch)
            cfg.write_text(json.dumps(spec))
            cli(exe,"plan","--storage",cfg,"--work",work,"--output",out,"--driver","lucene",fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())
        print("NAND rejected",i+1,"invalid capture plans")


def check(exe):
    reject_ambiguous(exe)
    img,expected,n=mini()
    options=["--driver","jffs2","--include-live"]
    for layout in ("plain","packed","split"):
        with TemporaryDirectory() as d:
            root=Path(d)
            tags=b"T"*(0 if layout=="plain" else 32*64)
            spec=capture(root,img,tags,2048,32,layout=="split",marks=[mark("main",0,"corrected")])
            if tags:
                tag=spec["members"][-1]
                tag["gaps"]=[dict(offset=2048 if layout=="packed" else 0,length=1)]
            r,b=storage_job(exe,root,spec,options)
            fingerprint(root,r,img)
            assert r["coverage"]["corrected"]==2048 and r["coverage"]["missing"]==0
            assert published(r,b)==expected and len(b)==17 and r["summary"]["written"]==7615
            k=object_at(r,3)
            pos=n.pos["patch"]+68
            assert any(x["condition"]=="corrected" and x["observation"]=="report-main-0" and x["address"]==pos for x in maps(k["content"])),k["content"][1]
            print("NAND",layout,"JFFS2 17 objects 7615 bytes, main digest, physical mark and patch")
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=capture(root,img,b"t"*4096,256,8,marks=[mark("main",6,"uncorrectable")])
        r,b=storage_job(exe,root,spec,options+["--allow-partial"])
        k=object_at(r,3)
        assert k["grade"]=="partial" and k["readable"]==21
        items=[(s["logical"]["offset"],body) for s,body in zip(r["receipts"],b,strict=True) if s["candidate_id"]==k["id"]]
        assert items==[(500,b"patched!"),(6987,bytes(13))]
        assert r["coverage"]["missing"]==256
        assert any(x["condition"]=="uncorrectable" and x["address"]==6*272 for x in maps(r["coverage"]))
        print("NAND main failure 256 bytes, retained patch and explicit zeros at 500 and 6987")
    tags=record().ljust(16384,b"t")
    for split in (False,True):
        with TemporaryDirectory() as d:
            root=Path(d)
            spec=capture(root,img,tags,256,8,split,"spare",[mark("spare",1,"verified"),mark("main",0,"uncorrectable")])
            r,b=storage_job(exe,root,spec,["--driver","lucene"])
            fingerprint(root,r,tags)
            assert b==[record()]
            evidence=list(maps(r["candidates"][0]["content"]))
            assert len(evidence)==67 and all(x["kind"]=="nand-spare" and x["view"]=="pages" for x in evidence)
            assert evidence[1]["condition"]=="verified" and evidence[1]["address"]==(64 if split else 576)
            print("NAND spare stream split",split,"67 pages, physical offsets preserved")
    with TemporaryDirectory() as d:
        root=Path(d)
        body=record().ljust(8192,b"t")+record().ljust(8192,b"s")
        spec=capture(root,body,bytes(512),512,4,marks=[mark("block",0,"bad")])
        r,b=storage_job(exe,root,spec,["--driver","lucene"])
        assert b==[record()] and r["summary"]["gaps"]==[dict(offset=0,length=2048)]
        assert next(maps(r["candidates"]))["address"]==16*528
        assert any(x["condition"]=="bad" for x in maps(r["coverage"]))
        print("NAND bad block 2048 bytes withheld, later object at original physical location")


if __name__=="__main__":
    check(sys.argv[1])

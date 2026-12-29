"""XF03c. Check reverse mapping at actual export, not just inspection."""
import struct
import sys
from contextlib import contextmanager
from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory

from xfsdevices import create, require_lab, spec, trial, write_at
from xfsrefcount import inspect, originals, read_at, reseal
from xfsreverse import layout

UNIT = 4096
TREE = 1<<62
ATTR = 1<<63
UNWRITTEN = 1<<61
ALLOCATOR = (1<<64)-5


class Map:
    def __init__(self,root):
        self.image=root/"image"
        page,levels,pages=layout(self.image)
        assert levels==pages==1
        self.at=page*UNIT
        self.raw=read_at(self.image,self.at,UNIT)
        assert self.raw[:6]==b"RMB3\x00\x00"
        n=struct.unpack_from(">H",self.raw,6)[0]
        assert 0<n<(UNIT-56)//24
        self.rows=[struct.unpack_from(">IIQQ",self.raw,56+i*24) for i in range(n)]

    @contextmanager
    def edit(self,add,remove=None):
        table=list(self.rows)
        if remove is not None:
            table.remove(remove)
        table.extend(add)
        table.sort(key=lambda r:(r[0],r[2],r[3]&~UNWRITTEN))
        page=bytearray(self.raw)
        struct.pack_into(">H",page,6,len(table))
        for i,row in enumerate(table):
            struct.pack_into(">IIQQ",page,56+i*24,*row)
        reseal(page)
        try:
            write_at(self.image,self.at,page)
            yield
        finally:
            write_at(self.image,self.at,self.raw)
            assert read_at(self.image,self.at,UNIT)==self.raw


def check(exe,root,prev):
    create(root,"rmapgone")
    doc=spec(root,None)
    _,truth=originals(root,UNIT,20)
    home={}
    source={}
    for line in (root/"shares").read_text().splitlines():
        tag,name,number,logical,at,length,_=line.split()
        assert tag=="DRE_SHARED"
        assert home.setdefault(name,int(number))==int(number)
        for off in range(0,int(length),UNIT):
            source[name,int(logical)+off]=int(at)+off
    old,twin,third=(home[k] for k in ("source","twin","third"))
    tree=Map(root)
    odd=list(range(UNIT,20*UNIT,2*UNIT))
    def parts(binary,variant,keep):
        report,bodies=trial(binary,root,variant,"--allow-partial")
        assert len(bodies)==len(keep)
        if not keep:
            assert report["summary"]["written"]==0 and report["summary"]["status"]=="partial"
            return
        c,=report["candidates"]
        assert int(c["file"]["key"]["object"])==old and c["file"]["status"]=="deleted"
        assert c["grade"]=="partial" and c["readable"]==UNIT*len(keep)
        if binary==exe:
            proof,=[x for x in c["evidence"] if x["check"]=="XFS reverse mapping"]
            assert proof["result"]=="corroborated" and f"{len(keep)*UNIT} readable" in proof["reason"]
        assert [r["physical"] for r in c["file"]["runs"] if r["state"]=="data"]==[source["source",i] for i in keep]
        for off,b,rec in zip(keep,bodies,report["receipts"],strict=True):
            assert rec["candidate_id"]==c["id"] and rec["verified"]
            assert rec["logical"]=={"offset":off,"length":UNIT} and b==truth[old][off:off+UNIT]
            assert rec["sha256"]==sha256(b).hexdigest() and rec["file"].endswith(".part")

    def live(binary,variant,wanted,partial=None,problem=False):
        r,data=trial(binary,root,variant,"--include-live")
        by_id={x["id"]:x for x in r["candidates"]}
        assert len(data)==len(wanted)
        seen=set()
        for rec,body in zip(r["receipts"],data,strict=True):
            item=by_id[rec["candidate_id"]]
            no=int(item["file"]["key"]["object"])
            assert item["file"]["status"]=="live" and item["grade"]=="mapped"
            assert no in wanted and no not in seen and body==truth[no]
            assert rec["verified"] and rec["sha256"]==sha256(body).hexdigest()
            if binary==exe:
                ev,=[x for x in item["evidence"] if x["check"]=="XFS reverse mapping"]
                if variant["members"][0].get("gaps"):
                    assert ev["result"]=="incomplete" and f"{len(body)} bytes" in ev["reason"]
                else:
                    assert ev["result"]=="corroborated" and f"{len(body)} readable" in ev["reason"]
            seen.add(no)
        assert seen==wanted
        assert all(c["file"]["status"] in {"live","deleted"} for c in by_id.values())
        if partial is not None:
            c,=[c for c in by_id.values() if int(c["file"]["key"]["object"])==partial]
            assert c["grade"]=="partial" and c["readable"]==19*UNIT
        issues=r["filesystems"][0].get("issues",[])
        assert any(x["check"]=="XFS reverse mapping" for x in issues)==problem

    both={twin,third}
    if prev:
        live(prev,doc,both)
        parts(prev,doc,odd)
    live(exe,doc,both)
    parts(exe,doc,odd)
    gap=spec(root,None)
    gap["members"][0]["gaps"]=[dict(offset=tree.at+123,length=1)]
    parts(exe,gap,[])
    live(exe,gap,both,problem=True)

    # A currently recorded claim blocks even the historical owner's own
    # number. The other nine fragments must still have their true offsets.
    target=source["source",odd[-1]]//UNIT
    choices=((old,19),(ALLOCATOR,0),(twin,UNWRITTEN|40),(third,ATTR),(third,TREE))
    for ino,offset in choices:
        with tree.edit([(target,1,ino,offset)]):
            a=inspect(exe,root,doc,target*UNIT,UNIT)
            assert a["conflict_bytes"]==UNIT
            if prev:
                parts(prev,doc,odd)
            parts(exe,doc,odd[:-1])
            live(exe,doc,both,problem=True)
    print("XF03c deleted",len(choices),10,9,0,2,int(bool(prev)),flush=True)

    # A valid but contradictory live claim: retain every other logical
    # position in the damaged object and all of the independent copy.
    pos=source["twin",UNIT]//UNIT
    before=(pos,1,twin,1)
    assert before in tree.rows
    for ino,offset in ((third,40),(twin,42),(twin,UNWRITTEN|1),(twin,ATTR|1),(ALLOCATOR,0)):
        with tree.edit([(pos,1,ino,offset)],before):
            if prev:
                live(prev,doc,both)
            live(exe,doc,{third},twin)
            r,bodies=trial(exe,root,doc,"--include-live","--allow-partial")
            candidates={x["id"]:x for x in r["candidates"]}
            keep={}
            for body,rec in zip(bodies,r["receipts"],strict=True):
                c=candidates[rec["candidate_id"]]
                if int(c["file"]["key"]["object"])!=twin:
                    continue
                off=rec["logical"]["offset"]
                assert rec["logical"]["length"]==len(body)==UNIT
                assert off not in keep and rec["file"].endswith(".part") and rec["verified"]
                assert rec["sha256"]==sha256(body).hexdigest()
                assert body==truth[twin][off:off+UNIT]
                keep[off]=body
            assert set(keep)==set(range(0,20*UNIT,UNIT))-{UNIT}
    pages=[r for r in tree.rows if r[2]==twin and r[3]==TREE]
    assert pages
    p,n,_,_=pages[0]
    with tree.edit([(p,n,third,TREE)],pages[0]):
        if prev:
            live(prev,doc,both)
        live(exe,doc,{third})
    parts(exe,doc,odd)
    live(exe,doc,both)
    print("XF03c live",5,19,1,2,int(bool(prev)),flush=True)


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as tmp:
        check(Path(sys.argv[1]).resolve(strict=True),Path(tmp),
              Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None)

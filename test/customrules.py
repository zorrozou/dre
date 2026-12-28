"""Independent synthetic byte strings for portable signature rules."""
import copy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from preview import Pair, PREVIEW, BODY, GZIP, cli, digest, output

HEAD=b"DreT"
TAIL=b"Dend"
FIXED=dict(name="sample",offset=2,header_hex=HEAD.hex(),fixed_bytes=32)
MASK=dict(FIXED,name="masked",header_hex=(HEAD+b"\x90\x00").hex(),mask_hex="fffffffff000")
END=dict(name="footer",header_hex=HEAD.hex(),footer_hex=TAIL.hex(),min_bytes=12,max_bytes=112)
FRAME=b"ab"+HEAD+b"\x95\xf1"+bytes(range(24))


def definition(root,rule,name="rule.json"):
    path=root/name
    path.write_text(json.dumps(rule))
    return path


def delivery(exe,data,rule,*args,expect=None,partial=True,driver=None,window=3):
    with TemporaryDirectory() as tmp:
        d=Path(tmp)
        j=Pair(exe,d,data)
        path=definition(d,rule)
        flags=["--rule",path,"--window",window,*args]
        if partial:
            flags.append("--allow-partial")
        estimate,report=j.check(*flags)
        assert driver is None or all(x["driver"]==driver for x in report["candidates"] or [])
        assert all(x["grade"] in ("partial","unverified") and x["disposition"] in ("fragments","withheld")
                   for x in report["candidates"] or [])
        if expect is not None:
            dirs=list(j.target.iterdir())
            if not expect:
                assert not dirs and not estimate["files"]
            else:
                folder,=dirs
                files=sorted(folder.iterdir())
                assert len(files)==estimate["files"]==len(expect)
                assert all(f.name.endswith(".part") for f in files)
                assert [f.read_bytes() for f in files]==expect
        return report["candidates"] or []


def positive(exe):
    assert len(FRAME)==32
    for rule in (FIXED,MASK):
        for offset,window in ((0,1),(79,3),(4095,8193)):
            raw=bytes(offset)+FRAME*2
            hits=delivery(exe,raw,rule,expect=[FRAME,FRAME],window=window,driver="custom-"+rule["name"])
            assert [x["region"]["offset"] for x in hits]==[offset,offset+len(FRAME)]
    assert not delivery(exe,FRAME[:6]+b"\x85"+FRAME[7:],MASK,expect=[])
    assert not delivery(exe,FRAME,FIXED,"--read","1:31",expect=[])
    assert not delivery(exe,FRAME,MASK,"--gap","7:1",expect=[])
    delivery(exe,FRAME,MASK,"--gap","16:3",expect=[FRAME[:16],FRAME[19:]])
    delivery(exe,FRAME,FIXED,partial=False,expect=[])
    delivery(exe,FRAME,FIXED,"--directory","unproven",expect=[])
    delivery(exe,FRAME,FIXED,"--match-sha256",digest(FRAME),expect=[])
    delivery(exe,FRAME,FIXED,"--max-record",31,expect=[])
    delivery(exe,FRAME[:-1],FIXED,expect=[])
    foot=HEAD+bytes(range(30))+TAIL
    row,=delivery(exe,foot,END,expect=[foot])
    assert row["grade"]=="partial"
    delivery(exe,foot+foot,END,expect=[foot,foot])
    delivery(exe,foot[:-4]+foot,END,expect=[foot])
    for bad in (foot[:-1],foot+TAIL,HEAD+TAIL,HEAD+bytes(105)+TAIL):
        row,=delivery(exe,bad,END,expect=[])
        assert row["grade"]=="unverified"
    delivery(exe,foot,END,"--gap","12:1",expect=[])
    delivery(exe,foot,END,"--gap",str(len(foot)-1)+":1",expect=[])
    print("FC05a fixed, masked and footer, 3 placements, filtered, lost fields and multiple endpoints",flush=True)


def sized(order="big",width=4,adjust=12):
    rule=dict(END,name="sized",length=dict(offset=4,width=width,order=order,adjust=adjust),min_bytes=8+width)
    payload=bytes(range(17))
    n=8+width+len(payload)
    data=HEAD+(n-adjust).to_bytes(width,order)+payload+TAIL
    return rule,data


def lengths(exe):
    for width in (1,2,4,8):
        for order in ("little","big"):
            rule,data=sized(order,width,-9 if order=="little" else 12)
            delivery(exe,data*2,rule,expect=[data,data])
    rule,data=sized()
    delivery(exe,data,rule,"--gap","15:3",expect=[data[:15],data[18:]])
    delivery(exe,data,rule,"--gap","5:1",expect=[])
    delivery(exe,data,rule,"--gap","28:1",expect=[])
    delivery(exe,data[:-1]+b"x",rule,expect=[])
    rule,data=sized(width=8)
    for n in (0,1,2**63-1,2**63,2**64-1):
        delivery(exe,HEAD+n.to_bytes(8,"big")+data[12:],rule,expect=[])
    print("FC05a 4 integer widths, 2 orders, both adjustments, overflow, gaps and footer mismatch",flush=True)


def invalid(exe):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        j=Pair(exe,root,FRAME)
        def reject(b):
            f=root/"invalid.json"
            f.write_bytes(b)
            j.plan("--rule",f,PREVIEW,fail=True)
        for data in (b"{}",b"[]",b"null",b"{}{}",b"\xff",
                     b'{"name":"a","name":"b"}',b'{"name":"a","Name":"b"}',
                     json.dumps(dict(FIXED,command="not a rule field")).encode()):
            reject(data)
        bad=[dict(FIXED,**changes) for changes in [
            dict(name="."),dict(name="path/to"),dict(name="A"),dict(name="x"*33),
            dict(offset=-1),dict(offset=2**24+1),dict(header_hex=""),dict(header_hex="00"*4),
            dict(header_hex="ff"*5),dict(header_hex="ab"*257),dict(header_hex="GGGGGGGG"),
            dict(header_hex="abcdef"),dict(mask_hex="ffff"),dict(mask_hex="ffffff00"),
            dict(fixed_bytes=5),dict(fixed_bytes=-1),dict(fixed_bytes=0),dict(min_bytes=10),
            dict(footer_hex="1"),dict(max_bytes=55),dict(length=dict(offset=4,width=4,order="big"))]]
        bad.extend([dict(END,min_bytes=7),dict(END,max_bytes=11),dict(MASK,header_hex=(HEAD+b"\x95\x11").hex())])
        rule,_=sized()
        for change in (dict(offset=-1),dict(offset=2**24+1),dict(order="native"),dict(width=3),dict(adjust=1<<26)):
            bad.append(dict(rule,length=dict(rule["length"],**change)))
        for rule in bad:
            reject(json.dumps(rule).encode())
        f=definition(root,FIXED)
        second=definition(root,MASK,"b.json")
        sym=root/"symlink"
        sym.symlink_to(f)
        for flags in (["--rule",sym],["--rule",root],["--rule",f,"--rule",f],["--rule",f]*17,
                      ["--rule",f,"--list-only"],["--stream-rule",second],["--rule",f,"--layout"]):
            j.plan(*flags,fail=True)
        for other in (dict(FIXED,name="alias"),dict(FIXED,fixed_bytes=31)):
            j.plan("--rule",f,"--rule",definition(root,other,"c.json"),fail=True)
        assert not list(j.work.iterdir())
    print("FC05a invalid rule shapes",len(bad),"plus paths, alias, duplicates and grants",flush=True)

def plan_checks(exe):
    with TemporaryDirectory() as tmp:
        d=Path(tmp)
        j=Pair(exe,d,FRAME+BODY)
        f=definition(d,FIXED)
        g=definition(d,END,"footer.json")
        p=j.plan(PREVIEW,"--rule",g,"--rule",f,*GZIP,"--allow-partial")
        assert p["request"]["drivers"]==["gzip","custom-footer","custom-sample"]
        assert "file-rule/1" in p["algorithm"] and str(f) not in json.dumps(p)
        f.write_text(json.dumps(dict(FIXED,header_hex=FIXED["header_hex"].upper(),mask_hex="ff"*4)))
        assert p==j.plan(PREVIEW,*GZIP,"--rule",f,"--rule",g,"--allow-partial")
        changed=copy.deepcopy(p)
        changed["request"]["rules"][1]["fixed_bytes"]+=1
        j.run(changed,fail=True)
        assert not list(j.work.iterdir())
        f.unlink()
        g.write_text("old path no longer contains JSON")
        r=j.run(p)
        assert r["summary"]["preview"]["files"]==2
        assert {x["driver"] for x in r["candidates"] if x["disposition"]!="withheld"}=={"gzip","custom-sample"}
        assert j.run(p,"resume")["candidates"]==r["candidates"]
    with TemporaryDirectory() as tmp:
        d=Path(tmp)
        j=Pair(exe,d,FRAME*2)
        f=definition(d,FIXED)
        raw,r=j.check("--rule",f,"--allow-partial","--carve-raw-fragments","--blocksize",512)
        assert raw["files"]==2 and raw["raw_files"]==3
    with TemporaryDirectory() as tmp:
        d=Path(tmp)
        f=definition(d,FIXED)
        for limit,target in (("--max-candidates",1),("--max-read",2),("--max-write",24)):
            folder=d/limit
            folder.mkdir()
            j=Pair(exe,folder,FRAME*3)
            p=j.plan("--rule",f,"--allow-partial",limit,target)
            j.run(p,fail=True)
            assert not any(x.is_file() for x in j.target.rglob("*"))
    print("FC05a canonical plan, two rules and a built-in, files removed, raw blocks and 3 budgets",flush=True)


def logical(exe):
    import squashfs
    image=squashfs.make({"demo":FRAME*2+BODY},alias=False)
    opts=("--driver","squashfs","--include-live")
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        j=Pair(exe,root,image)
        f=definition(root,MASK)
        result,r=j.check(*opts,"--stream-rule",f,"--check-stream","gzip","--save-index")
        assert result["files"]==1 and result["bytes"]==len(FRAME)*2+len(BODY)
        x,=r["candidates"]
        assert x["grade"]=="mapped"
        records=x["stream_check"]["records"]
        assert [(k["driver"],k["grade"],k["region"]["offset"]) for k in records]==[
            ("gzip","verified",64),("custom-masked","partial",0),("custom-masked","partial",32)]
        backup=definition(root,dict(MASK,fixed_bytes=31),"other.json")
        j.plan(*opts,"--rule",f,"--stream-rule",backup,fail=True)
        f.unlink()
        selected=j.plan(*opts,"--from-index",r["summary"]["index_id"],"--candidate",x["id"])
        again=j.run(selected)
        assert again["summary"]["delivered"]==1 and not again["candidates"][0].get("stream_check")
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        j=Pair(exe,root,image)
        f=definition(root,FIXED)
        _,r=j.check(*opts,"--stream-rule",f)
        assert r["summary"]["stream_records"]==2
    print("FC05a logical-only and mixed built-ins, 3 observations, one delivery, fresh index selection",flush=True)


def stops(exe,worker):
    from restart import Job,compare
    a=HEAD+b"abcdefgh"*3+TAIL
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"disk"
        raw=bytes((4<<20)-2)+a*79+FRAME*5
        src.write_bytes(raw)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        old=None
        for phase in ("direct","batch","validation-batch","published"):
            a_path=definition(root,END)
            b_path=definition(root,MASK,"m.json")
            j=Job(exe,worker,root/phase,spec,("--rule",a_path,"--rule",b_path,"--allow-partial"))
            p=j.plan()
            a_path.unlink()
            b_path.unlink()
            if phase=="direct":
                j.call("run",p)
            else:
                before=j.stop(p,phase,second=phase=="validation-batch")
                if phase=="validation-batch":assert len(before["candidates"])==64
                j.call("resume",p)
            r=j.report(p)
            assert j.files(p,r)==[a]*79+[FRAME]*5
            if old is not None:compare(r,old)
            else:old=r
    print("FC05a 84 adjacent records across a 4 MiB seam, 3 process exits, rule paths removed",flush=True)



def views(exe):
    from crosssources import images
    from streams import exercise, one
    number,body=sized()
    number=dict(number,header_hex=b"FLen".hex())
    marker=dict(END,header_hex=b"FEnd".hex())
    original=bytearray(70000)
    at=[4127,16417,32813,65533]
    items=[FRAME,b"FEnd"+bytes(range(50))+TAIL,b"FLen"+body[4:],FRAME]
    for pos,b in zip(at,items):
        original[pos:pos+len(b)]=b
    original=bytes(original)
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        flags=[]
        for i,r in enumerate((number,MASK,marker)):
            flags.extend(("--stream-rule",definition(root,r,str(i)+".json")))
        expected=sorted((k,p,len(b)) for p,b,k in zip(at,items,
                         ("custom-masked","custom-footer","custom-sized","custom-masked")))
        for fs,live in (("ext4",True),("ext4",False),("xfs",True),("ntfs",True),("squashfs",True)):
            disk=images(fs,{"pack":original},delete=not live)
            def trial(*extra):
                return exercise(exe,disk,fs,*flags,*extra,formats=(),live=live)
            s,c,r=trial()
            x=one(c)
            records=x["stream_check"]["records"]
            assert [(a["driver"],a["region"]["offset"],a["region"]["length"]) for a in records]==expected
            assert all(a["grade"]=="partial" and a["result"]=="prefix" for a in records)
            assert s["stream_records"]==4 and s["delivered"]==1 and one(r)["sha256"]==digest(original)
            if fs!="squashfs":
                assert disk.count(items[1])==1
                off=disk.index(items[1])+7
                _,cs,rs=trial("--gap",f"{off}:3","--allow-partial")
                affected=one(cs)["stream_check"]["records"]
                assert next(a for a in affected if a["driver"]=="custom-footer")["grade"]=="unverified"
                assert sum(a["logical"]["length"] for a in rs)==len(original)-3
            print("FC05a view",fs,live,"4 tentative records, one independent file",flush=True)

if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("remote lab with Python assertions required")
    exe=Path(sys.argv[1]).resolve()
    demos=Path(__file__).resolve().parents[1]/"examples"/"rules"
    for name,rule in zip(("fixed","masked","footer","length"),(FIXED,MASK,END,sized()[0])):
        assert json.loads((demos/(name+".json")).read_text())==rule
    positive(exe)
    lengths(exe)
    invalid(exe)
    plan_checks(exe)
    if os.getenv("DRE_RESTART_TEST"):
        logical(exe)
        stops(exe,os.environ["DRE_RESTART_TEST"])
        views(exe)

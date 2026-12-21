"""Independent producer, decoder and process boundaries for Btrfs LZO1X."""
import ctypes as ct
import hashlib
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from btrfs import blank, job, verify
from ext4 import tool
from restart import Job, compare


def decode(src, cap):
    lib=ct.CDLL("liblzo2.so.2")
    fn=lib.lzo1x_decompress_safe
    fn.argtypes=[ct.c_void_p,ct.c_size_t,ct.c_void_p,ct.POINTER(ct.c_size_t),ct.c_void_p]
    out=ct.create_string_buffer(cap)
    size=ct.c_size_t(cap)
    assert fn(src,len(src),out,ct.byref(size),None)==0 and 0<size.value<=cap
    return out.raw[:size.value]


def replay(exe,root,image,expected):
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    spec=dict(members=[dict(id="m",path=str(image))],target="m")
    ref=None
    for stage in ("run","probe","filesystem-batch","validated","published","index-ready"):
        j=Job(exe,worker,root/stage,spec,("--driver","btrfs","--include-live"))
        p=j.plan("--save-index")
        if stage=="run":
            j.call("run",p)
        else:
            j.stop(p,stage)
            j.call("resume",p)
        r=j.report(p)
        assert sorted(j.files(p,r))==sorted(expected.values())
        if ref is None:
            ref=r
        compare(r,ref)
        # Independent jobs have distinct plan IDs. Reopening one job must
        # preserve its own index seal; compare the actual objects across jobs.
        key=r["summary"]["index_id"]
        assert key.startswith(p["id"]+".") and len(key)==129
        j.call("resume",p)
        again=j.report(p)
        assert again["summary"]["index_id"]==key
        compare(again,ref)
    desired=expected["two"]
    which,=[x["id"] for x in ref["candidates"] if x["readable"]==len(desired)]
    p=j.plan("--from-index",r["summary"]["index_id"],"--candidate",which,
             "--match-sha256",hashlib.sha256(desired).hexdigest())
    j.call("run",p)
    assert j.files(p,j.report(p))==[desired]
    print("BT LZO 5 process exits, stable index and targeted delivery",flush=True)


def baseline(report,bodies,expected,label):
    # Count fully delivered originals by path, including identical content
    # retained under separate snapshot identities.
    assert any(k["driver"]=="btrfs" for k in report["candidates"])
    files={c["id"]:c["file"] for c in report["candidates"]}
    matched=set()
    for receipt,body in zip(report.get("receipts") or [],bodies,strict=True):
        names={x["path"] for x in files[receipt["candidate_id"]]["links"]}
        key,=names & expected.keys()
        assert key not in matched and body==expected[key]
        matched.add(key)
    assert 0<len(matched)<len(expected)
    print("BT LZO before and after",label,len(matched),len(expected),"originals",
          sum(len(expected[k]) for k in matched),sum(map(len,expected.values())),"bytes",flush=True)


def check(exe,root,sector):
    src=root/"src"
    src.mkdir(parents=True)
    expected={"inline":b"hi"*450, "tiny":b"hi","small":b"h"*13000,
              "two":(b"records"*18000 + hashlib.shake_256(b"q").digest(5072))*3 + b"last"*2000,
              "random":hashlib.shake_256(b"q").digest(90000),
              "repeat":(hashlib.shake_256(b"first").digest(384)*800)[:292011]}
    for name,body in expected.items():
        (src/name).write_bytes(body)
    image=root/"lzo.img"
    blank(image)
    tool("mkfs.btrfs","-q","-f","-s",sector,"-n",max(sector,16384),"-m","dup","-d","single",
         "--compress","lzo","-r",src,image)
    tool("btrfs","check","--readonly","--check-data-csum",image)
    image.chmod(0o400)
    data=image.read_bytes()
    r,bodies=job(exe,data,"--include-live")
    idx=verify(r,bodies,expected)
    if before:=os.getenv("DRE_BEFORE_LZO"):
        baseline(*job(Path(before).resolve(),data,"--include-live"),expected,sector)
    obj={x["file"]["links"][0]["path"]:x for x in idx.values()}
    checked=0
    for name in ("inline","small","two","repeat"):
        for part in obj[name]["content"]:
            if part["state"]=="data":
                continue
            d=part["decoding"]
            assert d["codec"]=="lzo1x" and part["state"]=="decoded"
            packed=b"".join(data[x["physical"]:x["physical"]+x["length"]] for x in d["inputs"])
            plain=decode(packed,sector)
            assert d["actual_size"]==len(plain)<=d["decoded_size"]==sector
            assert hashlib.sha256(packed).hexdigest()==d["input_sha256"]
            assert hashlib.sha256(plain).hexdigest()==d["output_sha256"]
            start=part["offset"]
            assert plain[:part["length"]]==expected[name][start:start+part["length"]]
            checked+=1
    assert checked>=(292011+sector-1)//sector
    assert obj["inline"]["content"][0]["state"]=="decoded"
    assert obj["tiny"]["content"][0]["state"]=="data"
    print("BT LZO single",sector,len(bodies),sum(map(len,bodies)),"bytes and",checked,"verified streams",flush=True)
    if sector==4096:
        parts=obj["repeat"]["content"]
        assert len(parts)==72
        initial=parts[0]["decoding"]["inputs"][0]["physical"]-8
        assert initial%sector==0
        for i in (0,1,2,3):
            at=initial+i*sector
            good=sum(1 for part in parts[:32] if all(x["physical"]+x["length"]<=at
                     for x in part["decoding"]["inputs"]))
            assert good==0 if not i else good>0
            changed=data[:at+1]+bytes([data[at+1]^1])+data[at+2:]
            for raw,opts in ((changed,()),(data,("--gap",f"{at+1}:1"))):
                broken,frags=job(exe,raw,"--include-live","--allow-partial",*opts)
                part,=[x for x in broken["candidates"] if x["grade"]=="partial"]
                assert part["readable"]==292011-131072+good*4096,(good,part["readable"])
                results=[(k["logical"]["offset"],b) for k,b in zip(broken["receipts"],frags,strict=True)
                         if k["candidate_id"]==part["id"]]
                assert sum(len(b) for a,b in results)==part["readable"]
                assert all(expected["repeat"][a:a+len(b)]==b for a,b in results)
            print("BT LZO gap or damaged sector",i,"kept prefix",good*4096,flush=True)
        budget,_=job(exe,data,"--include-live","--max-expanded","292011")
        assert any(e["check"]=="expanded-size" for x in budget["candidates"] for e in x["evidence"])
        replay(exe,root,image,expected)
    assert image.read_bytes()==data


if __name__=="__main__":
    if os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or not __debug__:
        raise RuntimeError("requires non-root remote lab")
    for sector in (4096,8192,16384,32768,65536):
        with TemporaryDirectory() as tmp:
            check(Path(sys.argv[1]).resolve(),Path(tmp),sector)

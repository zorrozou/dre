"""XF03m. Check lengths, holes and real data across split XFS deletion."""
from hashlib import sha256
from pathlib import Path
import re
import os
import sys
from tempfile import TemporaryDirectory

from ext4 import kernel_image
from xfsblockaliases import record
from xfsdevices import CURRENT_XFS, require_lab, seal_xlog, write_at
from xfs_shared_retire import read, spec, task
from xfsthin_stack import OPTIONS, resume, save_timeline

NAMES={"empty":0,"sparse":1,"holes":65577,"cut":0,"changed":131095,"mixed":12837}
TARGETS={"gone-"+k for k in ("sparse","holes","changed","mixed")}
TRUTH={prefix+"-"+k:bytes(n) if k!="mixed" else bytes(8192)+b"current"+bytes(549+4089)
       for prefix in ("gone","live") for k,n in NAMES.items()}


def verify(report,bodies,refs,missing=frozenset()):
    assert set(TRUTH)==set(refs) and len(set(refs.values()))==12
    labels={str(n):k for k,n in refs.items()}
    rows={labels[c["file"]["key"]["object"]]:c for c in report["candidates"]}
    assert set(rows)==set(TRUTH)-missing and len(rows)==len(report["candidates"])==len(bodies)
    by_id={c["id"]:name for name,c in rows.items()}
    with_bytes=set()
    for rec,body in zip(report["receipts"],bodies,strict=True):
        name=by_id.pop(rec["candidate_id"])
        c=rows[name]
        obj=c["file"]
        gone=name.startswith("gone-")
        assert body==TRUTH[name] and obj["size"]==len(body)==c["readable"]
        assert c["grade"]=="mapped" and obj["status"]==("deleted" if gone else "live")
        assert rec["verified"] and rec["sha256"]==sha256(body).hexdigest()
        assert rec["logical"]==dict(offset=0,length=len(body))
        link,=obj["links"]
        assert link["path"]=="controls/"+name and bool(link.get("proven"))!=gone
        assert link["visibility"]==("deleted" if gone else "visible")
        if name.endswith("-mixed"):
            wanted=[(0,8192,"known_zero"),(8192,4096,"data"),(12288,549,"known_zero")]
            with_bytes.add(name)
        else:
            wanted=[(0,len(body),"known_zero")] if body else []
        parts=c.get("content") or []
        assert [(p["offset"],p["length"],p["state"]) for p in parts]==wanted
        for part in parts:
            if part["state"]=="known_zero":
                assert part["reason"]=="sparse range"
                assert not any(part.get(key) for key in ("source_id","physical","mapping","derivation"))
            else:
                assert part["source_id"]=="volume" and part["physical"]>0
    assert not by_id and with_bytes=={"live-mixed","gone-mixed"}-missing
    return rows


def check_gap(exe,src,root,refs,items):
    name="gone-mixed"
    pos=items[name]["content"][1]["physical"]
    variant=spec(src,pos+3)
    r,b=read(task(exe,root/"gap",variant),*OPTIONS,"--object",str(refs[name]))
    obj,=r["candidates"]
    assert obj["readable"]==len(TRUTH[name])-1 and obj["grade"]=="partial"
    assert [(p["offset"],p["length"]) for p in obj["content"] if p["state"]=="missing"]==[(8195,1)]
    assert b==[TRUTH[name][:8195],TRUTH[name][8196:]]
    assert [rec["logical"] for rec in r["receipts"]]==[dict(offset=0,length=8195),dict(offset=8196,length=4641)]
    _,withheld=read(task(exe,root/"intact",variant),"--object",str(refs[name]))
    assert not withheld
    print("XF03m missing",1,len(b),sum(map(len,b)),flush=True)


def indexed(exe,prior,root,src,refs):
    job=task(exe,root/"index",spec(src))
    listed=job.plan("--list-only","--save-index",*OPTIONS[:2])
    idx=job.call("run",listed)["index_id"]
    saved=job.preserve(listed)
    args=("--from-index",idx,*OPTIONS[:3])
    whole,items=read(job,*args)
    verify(whole,items,refs)
    for name in sorted(TARGETS):
        _,payload=read(job,*args,"--object",str(refs[name]))
        assert payload==[TRUTH[name]]
        _,limited=read(job,*args,"--object",str(refs[name]),"--directory","controls")
        assert not limited
    assert job.preserve(listed)==saved
    print("XF03m indexed",len(TARGETS),len(items),flush=True)
    if prior:
        job.exe=prior
        prev=job.plan("--list-only","--save-index",*OPTIONS[:2])
        old=job.call("run",prev)["index_id"]
        assert prev["filesystems"]==[dict(name="xfs",version="42")]
        assert listed["filesystems"]==[dict(name="xfs",version=CURRENT_XFS)]
        assert idx!=old and prev["id"]!=listed["id"]
        for binary,foreign,which in ((prior,listed,idx),(exe,prev,old)):
            job.exe=binary
            job.call("resume",foreign,fail=True)
            other=job.plan("--from-index",which,*OPTIONS[:3])
            job.call("run",other,fail=True)
            assert not job.output(other).exists()
        assert job.preserve(listed)==saved
        print("sparse upgrade",42,CURRENT_XFS,4,flush=True)


def commits(obj):
    proof,=[e for e in obj["file"]["evidence"] if e["check"]=="XFS sparse retirement"]
    assert proof["result"]=="corroborated"
    m=re.search(r"at ([0-9a-f]{16}), last name removed ([0-9a-f]{16}), first clear ([0-9a-f]{16})",proof["reason"])
    linked,unlinked,clear=(int(a,16) for a in m.groups())
    assert 0<linked<unlinked<clear
    return linked,unlinked,clear


def variants(src,number,order):
    at,raw,decoded,physical=record(src,order)
    token=number.to_bytes(8,"little")
    first,=[i for i in range(512,len(decoded)-56) if decoded[i:i+2]==bytes.fromhex("3b12") and decoded[i+16:i+24]==token]
    core=first+56+12
    assert decoded[core:core+2]==b"NI" and decoded[core+152:core+160]==token
    seal=seal_xlog(raw)
    for pos,mask in ((first+4,1),(core+16,1),(core+16,2),(core+56,4),(core+64,1),(core+92,1),(core+144,1)):
        page=bytearray(raw)
        page[physical(pos)]^=mask
        seal(page)
        try:
            write_at(src,at,page)
            yield pos-core,mask
        finally:
            write_at(src,at,raw)


def faults(exe,root,src,refs,original):
    count=0
    for name in ("gone-mixed","gone-changed","gone-holes","gone-sparse"):
        for phase,order in enumerate(commits(original[name])):
            for point,mask in variants(src,refs[name],order):
                r,b=read(task(exe,root/("delta-"+str(count)),spec(src)),*OPTIONS)
                verify(r,b,refs,{name})
                count+=1
    assert count==84
    print("XF03m isolated",count,11,flush=True)


def fixed(exe,old,root,image,refs,mode):
    src=root/"source"
    src.write_bytes(image)
    src.chmod(0o400)
    held=mode=="xfs-empty-held"
    if old:
        r,b=read(task(old,root/"older",spec(src)),*OPTIONS)
        absent={name for name,no in refs.items() if all(c["file"]["key"]["object"]!=str(no) for c in r["candidates"])}
        assert absent<=TARGETS and (held or absent==TARGETS)
        verify(r,b,refs,absent)
        print("old sparse",mode,len(b),sum(map(len,b)),flush=True)
    r,b=read(task(exe,root/"current",spec(src)),*OPTIONS)
    items=verify(r,b,refs)
    witnesses={k for k,c in items.items() if any(v["check"]=="XFS sparse retirement"
               for v in c["file"]["evidence"])}
    assert witnesses<=TARGETS and (held or witnesses==TARGETS)
    if old:
        assert absent==witnesses
    assert len(b)==12 and sum(map(len,b))==419020
    print("XF03m complete",mode,len(items),sum(map(len,b)),flush=True)
    if not held:
        check_gap(exe,src,root,refs,items)
        indexed(exe,old,root,src,refs)
        resume(exe,root,spec(src),r,b,tag="XF03m")
        faults(exe,root,src,refs,items)
    assert src.read_bytes()==image


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for mode in ("xfs-empty-reset","xfs-empty-held"):
        refs={}
        image=kernel_image(mode,refs)
        try:
            with TemporaryDirectory() as td:
                fixed(exe,old,Path(td),image,refs,mode)
        except Exception as error:
            if path:=os.environ.get("DRE_XFS_EVIDENCE"):
                try:
                    save_timeline(Path(path),"XF03m",{"controls":image},refs)
                except Exception as failure:
                    error.add_note("Could not save controls: "+str(failure))
            raise
        del image

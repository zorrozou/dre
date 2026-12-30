"""XF03l. Verify empty XFS inode checkpoints before slot retirement."""
import gzip
import json
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from xfsdevices import CURRENT_XFS, require_lab
from xfs_shared_retire import core_faults, read, spec, task, verify
from xfsthin_stack import OPTIONS, SHARED, UNIT, geometry, resume, save_timeline, timeline


def retention(root,views,refs):
    target=save_timeline(root,"XF03l",views,refs)
    assert json.loads((target/"refs.json").read_text())==refs
    for name,image in views.items():
        with gzip.open(target/(name+".img.gz"),"rb") as src:
            for i in range(0,len(image),1<<20):
                assert src.read(1<<20)==image[i:i+(1<<20)]
            assert not src.read(1)
    print("XF03l retained",len(views),len(refs),flush=True)


def endpoints(obj):
    witness,=[e for e in obj["file"]["evidence"] if e["check"] in
              ("XFS shared retirement","XFS linked core retirement")]
    assert witness["result"]=="corroborated"
    text=witness["reason"]
    begin=int(re.search(r"(?:cleared|empty fork) ([0-9a-f]{16})",text)[1],16)
    match=re.search(r"([2-4]) checked empty forks through ([0-9a-f]{16})",text)
    end=int(match[2],16)
    assert 0<begin<end
    return begin,end


def verify_faults(exe,root,src,layout,objects):
    truth,main,shared,retained=layout
    count=0
    for key in (main,shared):
        def blocked():
            nonlocal count
            r,b=read(task(exe,root/("change-"+str(count)),spec(src)),*OPTIONS)
            got={c["file"]["key"]["object"] for c in r.get("candidates") or []}
            assert got==set(truth)-{key},(key,count,got)
            want=[truth[retained][1]]
            if key==shared:
                want.append(truth[main][1])
            else:
                want.extend((SHARED[:UNIT],SHARED[2*UNIT:]))
            assert sorted(b)==sorted(want)
            count+=1
        for order in endpoints(objects[key]):
            core_faults(src,int(key),{"changed":order},0,blocked)
    assert count==24
    print("XF03l invalid",count,flush=True)


def phase(exe,previous,root,name,views,refs):
    layout=geometry(views,refs,name)
    truth,main,shared,retained=layout
    src=root/"image"
    src.write_bytes(views[name])
    src.chmod(0o400)
    doc=spec(src)
    if previous:
        job=task(previous,root/"previous",doc)
        prior,data=read(job,*OPTIONS)
        verify(prior,data,layout,previous=True)
        assert prior["filesystems"][0]["driver"]==dict(name="xfs",version="41")
        print("old repeated",name,len(data),sum(map(len,data)),flush=True)
    job=task(exe,root/"task",doc)
    report,bodies=read(job,*OPTIONS)
    assert report["filesystems"][0]["driver"]==dict(name="xfs",version=CURRENT_XFS)
    objects=verify(report,bodies,layout)
    assert len(bodies)==4 and sum(map(len,bodies))==530405
    endpoints(objects[shared])
    if name=="later":
        endpoints(objects[main])
        resume(exe,root,doc,report,bodies,tag="XF03l")
        verify_faults(exe,root,src,layout,objects)
    assert src.read_bytes()==views[name]
    print("XF03l images",name,len(objects),len(bodies),sum(map(len,bodies)),flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    previous=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    with timeline("XF03l",held=True,empty=True) as (views,refs):
        with TemporaryDirectory() as temp:
            retention(Path(temp),views,refs)
        for name in ("later","base"):
            with TemporaryDirectory() as temp:
                phase(exe,previous,Path(temp),name,views,refs)

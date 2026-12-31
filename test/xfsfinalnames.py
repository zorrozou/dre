"""XF07f. Empty retired slots after two removals or replacement by rename."""
import argparse
from pathlib import Path

from restart import Job
from xfsaliases import PAYLOADS, check_report, references, saved, scope
from xfsblockaliases import record
from xfsdevices import CURRENT_XFS
from xfsdevices import retained_case, create, require_lab, seal_xlog, spec, trial, write_at
from xfsrefcount import read_at, reseal


def conflicts(exe,root,doc,ids,full,padded,block,*,tag="XF07f"):
    image=root/"image"
    count=0
    def check(where,was,change,key):
        nonlocal count
        try:
            write_at(image,where,change)
            r,b=trial(exe,root,doc,"--include-live")
            assert sorted(b)==sorted(v for k,v in PAYLOADS.items() if k!=key),(key,sorted(k for k,v in PAYLOADS.items() if v in b))
            assert {int(c["file"]["key"]["object"]) for c in r["candidates"]} == set(ids.values())-{ids[key]}
            count+=1
            print(tag,"conflict",count,key,flush=True)
        finally:
            write_at(image,where,was)

    for key in ("old","replace"):
        pos=ids[key]*512
        slot=read_at(image,pos,512)
        assert slot[:2]==b"IN" and int.from_bytes(slot[152:160],"big")==ids[key]
        assert not any(slot[176:])
        for index in (95,119,176,193):
            raw=bytearray(slot)
            raw[index]^=1
            reseal(raw,100)
            check(pos,slot,raw,key)
    # The current file remains readable. Changing its generation or
    # birth time must invalidate the reassignment as independent evidence.
    pos=ids["new"]*512
    slot=read_at(image,pos,512)
    assert slot[:2]==b"IN" and int.from_bytes(slot[152:160],"big")==ids["new"]
    assert slot[82] and not any(slot[176+slot[82]*8:])
    for index in (95,151,511):
        raw=bytearray(slot)
        raw[index]^=1
        reseal(raw,100)
        check(pos,slot,raw,"replace")

    def event(key,name):
        m,=[l["name_change"] for l in full[key]["file"]["links"] if l["path"]==name]
        return m
    first=event("old","archive/save")
    last=event("old","archive/revised")
    swap=event("replace","d/target")
    assert first["changed"]==last["observed"]
    for key,order,name,original in (
            ("old",first["observed"],b"save","old"),
            ("old",first["observed"],b"revised","old"),
            ("old",last["observed"],b"revised","old"),
            ("replace",swap["observed"],b"target","replace"),
            ("replace",swap["observed"],b"new","new"),
            ("replace",swap["changed"],b"target","new")):
        at,body,page,word=record(image,int(order),block=block)
        if padded:
            # XDB3 stores the inode, length and name in that order.
            width=8
            pattern=ids[original].to_bytes(width,"big")+bytes([len(name)])+name
            # A cross-directory rename can leave the same name bytes in
            # the old block as well. Only edit the observed parent's page.
            parent,={int(l["parent"]) for l in full[key]["file"]["links"]
                     if l["path"]==("archive/save" if key=="old" else "d/target")}
            owners=[]
            offset=512
            while (offset:=page.find(b"XDB3",offset))!=-1:
                if int.from_bytes(page[offset+40:offset+48],"big")==parent:
                    owners.append(offset)
                offset+=4
            start,=owners
            end=page.find(b"XDB3",start+4)
            if end<0:
                end=len(page)
            assert page.count(pattern,start,end)==1
            pos=page.index(pattern,start,end)
        else:
            # Short directories store the number after the name and type.
            width=4
            pattern=name+b"\1"+ids[original].to_bytes(width,"big")
            pos=page.index(pattern,512)+len(name)+1
            assert page.count(pattern,512)==1
        raw=bytearray(body)
        for i,v in enumerate(ids["active"].to_bytes(width,"big")):
            raw[word(pos+i)]=v
        seal_xlog(body)(raw)
        check(at,body,raw,key)
    r,b=trial(exe,root,doc,"--include-live")
    assert check_report(r,b,ids,PAYLOADS,padded=padded)==full
    print(tag,"restored",len(b),count,flush=True)


def upgrade(exe,prior,root,doc,ids,*,old="29",tag="XF07f",leaf=False,previous_keys=None):
    job=Job(exe,None,root/"upgrade",doc,("--driver","xfs","--include-live"))
    new=CURRENT_XFS
    jobs,indices={},{}
    for binary,version in ((prior,old),(exe,new)):
        job.exe=binary
        plan=job.plan("--list-only","--save-index")
        job.call("run",plan)
        report=job.report(plan)
        assert report["filesystems"][0]["driver"]==dict(name="xfs",version=version)
        jobs[version]=plan
        indices[version]=report["summary"]["index_id"]
    assert indices[old]!=indices[new] and jobs[old]["id"]!=jobs[new]["id"]
    for binary,foreign in ((prior,new),(exe,old)):
        job.exe=binary
        job.call("resume",jobs[foreign],fail=True)
        job.call("run",job.plan("--from-index",indices[foreign]),fail=True)
        assert not list(job.out.iterdir())
    previous_keys = ("active","new","raw") if previous_keys is None else previous_keys
    for binary,version,keys in ((prior,old,previous_keys),(exe,new,PAYLOADS)):
        job.exe=binary
        plan=job.plan("--from-index",indices[version])
        job.call("run",plan)
        report=job.report(plan)
        assert report["summary"]["reused_index"]==indices[version]
        check_report(report,job.files(plan,report),ids,keys,
                     padded=False,leaf=leaf,previous=leaf and version==old)
    print(tag,"upgrade",old,new,4,flush=True)


def run(exe,root,prior=None,mode="xaliaslast1k"):
    padded="block" in mode
    block=1024 if mode.endswith("1k") else 4096
    ids=references(root)
    doc=spec(root,None)
    if prior:
        r,b=trial(prior,root,doc,"--include-live")
        assert sorted(b)==sorted(PAYLOADS[k] for k in ("raw","active","new"))
        print("XF07f prior",mode,len(b),sum(map(len,b)),flush=True)
        if mode=="xaliaslast1k":
            upgrade(exe,prior,root,doc,ids)
    r,b=trial(exe,root,doc,"--include-live")
    full=check_report(r,b,ids,PAYLOADS,padded=padded)
    for k,rule in (("old","two hard links"),("replace","verified live file")):
        note,=[v for v in full[k]["evidence"] if v["check"]=="XFS linked versions"]
        assert note["result"]=="corroborated" and rule in note["reason"]
        if "initial" in mode:
            assert "empty inode" in note["reason"]
    print("XF07f complete",mode,len(b),sum(map(len,b)),flush=True)
    # Run full conflict and restart matrices for both directory encodings
    # using the 512 byte sector journal reader.
    if mode in ("xaliaslast1k","xaliasblocklast"):
        conflicts(exe,root,doc,ids,full,padded,block)
        scope(exe,root,doc,ids,tag="XF07f",block=block,padded=padded)
        saved(exe,root,doc,ids,tag="XF07f",padded=padded)


if __name__=="__main__":
    require_lab()
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    args=parser.parse_args()
    for family in ("xaliasblocklast","xaliaslast","xaliasblockinitial","xaliasinitial"):
        for layout in ("1k","","4k"):
            mode=family+layout
            with retained_case(mode) as td:
                root=Path(td)
                create(root,mode)
                run(args.exe.resolve(strict=True),root,args.previous,mode)

"""XF07i/j. Former names in XFS node directories and later updates."""
import argparse
from hashlib import sha256
import os
from pathlib import Path
import re

from acceptance import cli
from restart import Job,snapshot
from xfsaliases import compare,CURRENT,FORMER,PAYLOADS,path_hint,references
from xfsblockaliases import record
from xfsdevices import CURRENT_XFS,create,listing,retained_case,require_lab,seal_xlog,spec,trial,write_at
from xfssearch import log_extent

TARGETS = {"old":"d/memo","replace":"d/target","raw":"d/raw-ff"}


def objects(report,bodies,ids,want,*,node=True,updates=True,grown=False):
    found,labels = {},{}
    selected = {n:k for k,n in ids.items()}
    for c in report.get("candidates") or []:
        obj = c["file"]
        key = selected[int(obj["key"]["object"])]
        if key not in want:
            assert c["disposition"]=="withheld"
            continue
        assert key not in found and c["id"] not in labels
        labels[c["id"]] = key
        found[key] = c
        assert c["readable"]==obj["size"]==len(PAYLOADS[key])
        links = obj.get("links") or []
        if key in CURRENT:
            expected = {CURRENT[key]}
            if key=="active":
                expected.update(f"d/fill-{j:04}" for j in range(540))
            assert obj["status"]=="live" and len(links)==len(expected)
            assert {x["path"] for x in links}==expected
            assert all(x["proven"] and x["visibility"]=="visible" for x in links)
            continue
        assert obj["status"]=="deleted"
        expected = {"archive/revised","archive/save"} if key=="old" else set()
        if node:
            expected.add(TARGETS[key])
            if updates:
                expected.update(FORMER[key])
        assert len(links)==len(expected) and {path_hint(x) for x in links}==expected,(key,links)
        for hint in links:
            assert not hint["proven"] and hint["visibility"]=="deleted"
            if path_hint(hint)==TARGETS[key] and not grown:
                assert "name_change" not in hint and hint["parent"]
                assert "XFS node index and data in log record" in hint["reason"]
            elif path_hint(hint)!=TARGETS[key] and path_hint(hint).startswith("d/"):
                assert "name_change" not in hint and "XFS node (base " in hint["reason"]
                base,at = re.search(r"base ([0-9a-f]{16})\) index and data in log record ([0-9a-f]{16})",hint["reason"]).groups()
                assert int(base,16)<int(at,16)
    assert set(found)==set(want)
    for row,data in zip(report.get("receipts") or [],bodies,strict=True):
        k = labels.pop(row["candidate_id"])
        assert row["verified"] and data==PAYLOADS[k] and row["sha256"]==sha256(data).hexdigest()
        assert row["logical"]==dict(offset=0,length=len(data))
    assert not labels
    return found


def unchanged(a,b):
    assert a.keys()==b.keys()
    for k in a:
        x,y = a[k],b[k]
        for name in ("id","content","grade","disposition","readable"):
            assert x[name]==y[name]
        for name in ("key","runs","status","size"):
            assert x["file"][name]==y["file"][name]
        if k in CURRENT:
            assert x["file"]["links"]==y["file"]["links"]


def scope(exe,root,doc,ids):
    for opts,want in (
            (("--method","journal"),FORMER),
            (("--directory","d","--include-live"),CURRENT),
            (("--directory","d","--object",str(ids["replace"])),()),
            (("--directory","d","--object",str(ids["raw"])),()),
            (("--directory","d","--object",str(ids["old"])),()),
            (("--object",str(ids["replace"])),("replace",)),
            (("--method","current","--include-live"),CURRENT)):
        r,b = trial(exe,root,doc,*opts)
        objects(r,b,ids,want)
    deny = spec(root,None)
    deny["members"][0]["gaps"] = [log_extent(root/"image",expected_block=4096)]
    assert not listing(exe,root,deny,"--method","journal").get("candidates")
    print("XF07i scope 7 1",flush=True)


def stored(exe,prior,root,doc,ids,got):
    job = Job(exe,None,root/"saved",doc,("--driver","xfs","--include-live"))
    plan = job.plan("--list-only","--save-index")
    job.call("run",plan)
    source = job.report(plan)
    assert source["filesystems"][0]["driver"]==dict(name="xfs",version=CURRENT_XFS)
    assert not list(job.out.iterdir())
    token = source["summary"]["index_id"]
    replay = job.plan("--from-index",token)
    job.call("run",replay)
    r = job.report(replay)
    assert r["summary"]["reused_index"]==token
    assert objects(r,job.files(replay,r),ids,PAYLOADS)==got
    for c in source["candidates"]:
        same, = [v for v in got.values() if v["id"]==c["id"]]
        assert c["file"]["links"]==same["file"]["links"]
    image,hidden = root/"image",root/"offline"
    image.rename(hidden)
    try:
        def page(*args):
            return cli(exe,"query","--work",job.work,"--job",replay["id"],"--tree",*args)
        loose = page("--unplaced")
        hints = [x for x in loose["entries"] if x["kind"]=="hint"]
        assert len(hints)==8
        for row in hints:
            target = loose["targets"][row["target_index"]]["candidate_id"]
            match, = [got[k] for k in FORMER if got[k]["id"]==target]
            assert row["hint"] in match["file"]["links"]
        entries = {}
        for offset in (0,256,512):
            live = page("--directory","d","--limit",256,"--offset",offset)
            assert live["rows"]==542 and len(live["entries"])==min(542-offset,256)
            assert live.get("next",0)==(offset+256 if offset<512 else 0)
            for e in live["entries"]:
                assert e["name"] not in entries
                entries[e["name"]] = live["targets"][e["target_index"]]["candidate_id"]
        assert entries.pop("target")==got["new"]["id"]
        assert set(entries)=={"current",*(f"fill-{i:04}" for i in range(540))}
        assert set(entries.values())=={got["active"]["id"]}
    finally:
        hidden.rename(image)
    if prior:
        job.exe = prior
        old = job.plan("--list-only","--save-index")
        job.call("run",old)
        older = job.report(old)
        other = older["summary"]["index_id"]
        assert older["filesystems"][0]["driver"]==dict(name="xfs",version="37")
        assert other!=token and plan["id"]!=old["id"]
        before = snapshot(job.out)
        for binary,p,index in ((prior,plan,token),(exe,old,other)):
            job.exe = binary
            job.call("resume",p,fail=True)
            job.call("run",job.plan("--from-index",index),fail=True)
            assert snapshot(job.out)==before
        print("node prior upgrade",4,flush=True)
    count = 0
    worker = os.getenv("DRE_RESTART_TEST")
    if worker:
        for name in ("filesystem-batch","published","index-ready"):
            j = Job(exe,worker,root/name,doc,("--driver","xfs","--include-live"))
            index = name=="index-ready"
            p = j.plan("--list-only","--save-index") if index else j.plan()
            j.stop(p,name)
            j.call("resume",p)
            result = j.report(p)
            if index:
                assert result["candidates"]==source["candidates"]
            else:
                assert objects(result,j.files(p,result),ids,PAYLOADS)==got
            before = snapshot(j.out)
            j.call("resume",p)
            assert snapshot(j.out)==before
            count += 1
    print("XF07i offline",len(hints),live["rows"],count,flush=True)


def conflicts(exe,root,doc,ids,got):
    # Cases below change a lab log item and reseal its containing record.
    # They must independently withdraw name hints without losing the bytes.
    owner, = {int(l["parent"]) for k in TARGETS for l in got[k]["file"]["links"]
              if path_hint(l)==TARGETS[k]}
    stamp, = {int(re.search(r"log record ([0-9a-f]{16}),",l["reason"]).group(1),16)
              for k in TARGETS for l in got[k]["file"]["links"] if path_hint(l)==TARGETS[k]}
    image = root/"image"
    at,body,buf,word = record(image,stamp)
    def value(off,n):
        return int.from_bytes(buf[off:off+n],"big")
    rootpage, = [p for p in range(512,len(buf)-80)
                 if buf[p+8:p+10]==b"\x3e\xbe" and value(p+48,8)==owner]
    assert value(rootpage+56,2)==2 and value(rootpage+58,2)==1
    leaves = [p for p in range(512,len(buf)-80)
              if buf[p+8:p+10]==b"\x3d\xff" and value(p+48,8)==owner]
    assert len(leaves)==2
    first, = [p for p in leaves if value(p+4,4)==0]
    last, = [p for p in leaves if value(p,4)==0]
    assert value(first,4)==value(rootpage+76,4) and value(last+4,4)==value(rootpage+68,4)
    free, = [p for p in range(512,len(buf)-80)
             if buf[p:p+4]==b"XDF3" and value(p+40,8)==owner]
    assert value(free+52,4)==value(free+56,4)==4
    pages = [p for p in range(512,len(buf)-80)
             if buf[p:p+4]==b"XDD3" and value(p+40,8)==owner]
    assert len(pages)==4
    name = buf.index(b"raw-\xff")
    assert value(name-9,8)==ids["raw"] and buf[name-1]==5
    items = [rootpage+i for i in (3,9,23,47,55,57,59,67,71,75,79)]
    items.extend([first+3,last+7,first+59,last+55,first+71,last+71])
    items.extend(free+i for i in (3,15,39,47,51,55,59,65))
    items.extend(p+47 for p in pages)
    items.append(name+4)
    assert len(set(items))==len(items)==30
    renew = seal_xlog(body)
    for off in items:
        bad = bytearray(body)
        bad[word(off)] ^= 1
        renew(bad)
        try:
            write_at(image,at,bad)
            r,b = trial(exe,root,doc,"--include-live")
            after = objects(r,b,ids,PAYLOADS,node=False)
            unchanged(got,after)
        finally:
            write_at(image,at,body)
    r,b = trial(exe,root,doc,"--include-live")
    assert objects(r,b,ids,PAYLOADS)==got
    print("XF07i isolated",len(items),len(items)*sum(n.startswith("d/") for names in FORMER.values() for n in names),len(items)*len(got),flush=True)


def exercise(exe,prior,root,mode,tools):
    create(root,mode)
    if tools:
        compare(root,tools,mode,"node baseline")
    ids = references(root)
    doc = spec(root,None)
    report,bodies = trial(exe,root,doc,"--include-live")
    got = objects(report,bodies,ids,PAYLOADS,grown="grow" in mode)
    total = sum(len(got[k]["file"]["links"]) for k in FORMER)
    if prior:
        r,b = trial(prior,root,doc,"--include-live")
        previous = objects(r,b,ids,PAYLOADS,updates=False,grown="grow" in mode)
        unchanged(previous,got)
        previous_count = sum(len(previous[k]["file"].get("links") or []) for k in FORMER)
        print("node prior hints",mode,previous_count,total,flush=True)
    print("XF07i matched",mode,len(got),sum(map(len,bodies)),total,flush=True)
    if mode=="xaliasnode":
        scope(exe,root,doc,ids)
        stored(exe,prior,root,doc,ids,got)
        conflicts(exe,root,doc,ids,got)


if __name__=="__main__":
    require_lab()
    p = argparse.ArgumentParser()
    p.add_argument("exe",type=Path)
    p.add_argument("--previous",type=Path)
    p.add_argument("--tools",type=Path)
    args = p.parse_args()
    for mode in ("xaliasnode","xaliasnode1k","xaliasnode4k"):
        with retained_case(mode) as root:
            exercise(args.exe.resolve(strict=True),args.previous,root,mode,args.tools)

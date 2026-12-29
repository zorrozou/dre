"""XF07c. Distinguish a former name from the same path on the live volume."""
import argparse
from hashlib import sha256, shake_256
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import cli
from baseline import run_one, save
from restart import Job, snapshot
from xfscases import FROZEN
from xfsdevices import create, listing, require_lab, spec, trial
from xfssearch import log_extent

FORMER = {"old": ("d/memo","d/copy","d/revised","archive/save","archive/revised"),
          "replace": ("d/target",), "raw": ("d/raw-ff","d/plain")}
CURRENT = {"new":"d/target", "active":"d/current"}
LENGTHS = dict(old=18049, replace=5031, new=7113, raw=6119, active=2617)
PAYLOADS = {key:shake_256(key.encode()).digest(n) for key,n in LENGTHS.items()}


def references(root):
    ids={}
    for row in (root/"aliases").read_text().splitlines():
        tag,k,n,size=row.split()
        assert tag=="DRE_ALIAS" and int(size)==LENGTHS[k] and k not in ids
        ids[k]=int(n)
    assert set(ids)==set(PAYLOADS) and len(set(ids.values()))==5
    return ids


def path_hint(link):
    if "original" in link:
        assert link["original"]==dict(encoding="bytes",components_hex="64/7261772dff")
        assert link["path"].startswith("d/~dre-") and not link["proven"]
        return "d/raw-ff"
    return link["path"]


def check_report(r,bodies,ids,keys,*,previous=False):
    labels={n:k for k,n in ids.items()}
    items,found={},{}
    events={}
    for c in r.get("candidates") or []:
        obj=c["file"]
        key=labels[int(obj["key"]["object"])]
        if key not in keys:
            assert c["disposition"]=="withheld"
            continue
        assert key not in found and c["id"] not in items
        items[c["id"]]=key
        found[key]=c
        assert c["readable"]==obj["size"]==LENGTHS[key]
        if key in CURRENT:
            link,=obj["links"]
            assert obj["status"]=="live" and link["path"]==CURRENT[key]
            assert link["visibility"]=="visible" and link["proven"] and "name_change" not in link
            continue
        assert obj["status"]=="deleted" and obj["key"]["snapshot"].startswith("xlog-")
        aliases={}
        for link in obj["links"]:
            name=path_hint(link)
            assert link["visibility"]=="deleted" and not link["proven"] and link["parent"]
            assert name not in aliases
            aliases[name]=link
            if previous:
                assert "name_change" not in link
                continue
            event=link["name_change"]
            assert event["timeline"]=="xlog" and isinstance(event["observed"],str)
            assert isinstance(event["changed"],str)
            assert 0<int(event["observed"])<int(event["changed"])
            kind={"d/plain":"last_unlink","archive/revised":"last_unlink",
                  "d/target":"reassigned"}.get(name,"removed_while_linked")
            assert event["kind"]==kind and kind in link["reason"]
            events[name]=event
        assert set(aliases)==set(FORMER[key])
    assert set(found)==set(keys)
    for rec,b in zip(r.get("receipts") or [],bodies,strict=True):
        key=items.pop(rec["candidate_id"])
        assert b==PAYLOADS[key] and rec["verified"] and rec["sha256"]==sha256(b).hexdigest()
        assert rec["logical"]==dict(offset=0,length=len(b))
    assert not items
    if not previous and FORMER.keys()<=set(keys):
        assert len(events)==8
        for group in (FORMER["old"],FORMER["raw"]):
            when=[int(events[name]["changed"]) for name in group]
            assert all(a<b for a,b in zip(when,when[1:]))
    return found


def compare(root,tools,mode):
    for name,args in (("xfsrecover",("-q","-o","$OUT")),("xfsrecover-go",("-out","$OUT"))):
        binary=tools/name
        assert sha256(binary.read_bytes()).hexdigest()==FROZEN[name]
        result=run_one(root/"image",name,[binary,*args,"$INPUT"],
                       {k:PAYLOADS[k] for k in FORMER},
                       lambda path:path.startswith(("files/","partial/","raw/")))
        assert result["exit"]==0 and set(result["confirmed"])<=FORMER.keys()
        print("XF07c legacy",mode,name,len(result["confirmed"]),flush=True)


def scope(exe,root,doc,ids):
    for args,expected in (
            (("--method","journal"),FORMER),
            (("--directory","d","--include-live"),CURRENT),
            (("--directory","archive","--include-live"),()),
            (("--directory","d","--object",str(ids["replace"])),()),
            (("--object",str(ids["old"])),("old",)),
            (("--method","current","--include-live"),CURRENT)):
        r,b=trial(exe,root,doc,*args)
        check_report(r,b,ids,expected)
    deny=spec(root,None)
    deny["members"][0]["gaps"]=[log_extent(root/"image")]
    r=listing(exe,root,deny,"--method","journal")
    assert not r.get("candidates")
    print("XF07c scope",6,1,flush=True)


def saved(exe,root,doc,ids):
    args=("--driver","xfs","--include-live")
    j=Job(exe,None,root/"job",doc,args)
    plan=j.plan("--list-only","--save-index")
    j.call("run",plan)
    before=j.report(plan)
    assert not list(j.out.iterdir())
    idx=before["summary"]["index_id"]
    resume=j.plan("--from-index",idx)
    j.call("run",resume)
    r=j.report(resume)
    found=check_report(r,j.files(resume,r),ids,PAYLOADS)
    assert r["summary"]["reused_index"]==idx
    for key in found:
        links=found[key]["file"]["links"]
        source,=[c for c in before["candidates"] if c["id"]==found[key]["id"]]
        assert source["file"]["links"]==links
    inactive=root/"unplugged"
    image=root/"image"
    image.rename(inactive)
    try:
        def page(*options):
            return cli(exe,"query","--work",j.work,"--job",resume["id"],"--tree",*options)
        loose=page("--unplaced")
        hints=[e for e in loose["entries"] if e["kind"]=="hint"]
        assert len(hints)==8
        labels={v["id"]:k for k,v in found.items()}
        for row in hints:
            k=labels[loose["targets"][row["target_index"]]["candidate_id"]]
            assert k in FORMER and row["hint"] in found[k]["file"]["links"]
        live=page("--directory","d")
        assert live["rows"]==2
        target,=[e for e in live["entries"] if e["name"]=="target"]
        assert live["targets"][target["target_index"]]["candidate_id"]==found["new"]["id"]
    finally:
        inactive.rename(image)
    events=0
    worker=os.getenv("DRE_RESTART_TEST")
    if worker:
        for step in ("filesystem-batch","published","index-ready"):
            job=Job(exe,worker,root/step,doc,args)
            opts=("--list-only","--save-index") if step=="index-ready" else ()
            p=job.plan(*opts)
            job.stop(p,step)
            job.call("resume",p)
            result=job.report(p)
            if opts:
                assert result["candidates"]==before["candidates"]
            else:
                check_report(result,job.files(p,result),ids,PAYLOADS)
                assert result["candidates"]==r["candidates"]
            state=snapshot(job.out)
            job.call("resume",p)
            assert state==snapshot(job.out)
            events+=1
    print("XF07c offline",len(hints),live["rows"],events,flush=True)


def check(exe,root,mode,prior,tools):
    create(root,mode)
    doc=spec(root,None)
    ids=references(root)
    if prior:
        r,b=trial(prior,root,doc,"--include-live")
        expected=set(PAYLOADS)
        if mode=="xalias4k" and len(b)==4:
            expected.remove("raw")
        previous=check_report(r,b,ids,expected,previous=True)
    r,b=trial(exe,root,doc,"--include-live")
    got=check_report(r,b,ids,PAYLOADS)
    with (root/"image").open("rb") as image:
        for key,c in got.items():
            spans=c["content"]
            body=bytearray()
            for item in spans:
                assert item["offset"]==len(body) and item["state"]=="data" and item["source_id"]=="main"
                image.seek(item["physical"])
                body.extend(image.read(item["length"]))
            assert body==PAYLOADS[key]
    if prior:
        for key,c in got.items():
            if key not in previous:
                assert key=="raw" and any(e["check"]=="XFS linked versions" for e in c["evidence"])
                continue
            earlier=previous[key]
            assert c["id"]==earlier["id"] and c["content"]==earlier["content"]
            assert {path_hint(x) for x in c["file"]["links"]}=={path_hint(x) for x in earlier["file"]["links"]}
        print("XF07c prior",mode,len(previous),len(got),flush=True)
    print("XF07c versions",mode,len(b),sum(map(len,b)),5,1,2,flush=True)
    if tools:
        compare(root,tools,mode)
    if mode=="xalias":
        inventory=root/"names.json"
        save(inventory,{"sample":os.fsdecode(b"raw-\xff")})
        assert os.fsencode(json.loads(inventory.read_text())["sample"])==b"raw-\xff"
        scope(exe,root,doc,ids)
        saved(exe,root,doc,ids)


if __name__=="__main__":
    require_lab()
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    parser.add_argument("--tools",type=Path)
    a=parser.parse_args()
    for mode in ("xalias","xalias1k","xalias4k"):
        with TemporaryDirectory() as t:
            check(a.exe.resolve(strict=True),Path(t),mode,a.previous,a.tools)

"""SN01a. Compare by confirmed path, never by inode or source path alone."""
from hashlib import sha256
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from diagnose import diagnosis
from ext4 import tool
from lvmsnapshot import ext_images
from preview import Pair,cli,GZIP,BODY
from receiptcheck import review
from restart import snapshot

PATH="docs/report"
ALIAS="docs/link"
SIBLING="docs2/report"
COPY="docs/separate"
EXT=("--driver","ext4","--include-live")
SCOPE=("--directory","docs")


def versions(exe,work,ids,paths,*options,fail=False):
    args=["versions","--work",work]
    for x in ids:args+=["--job",x]
    for x in paths:args+=["--path",x]
    proc=subprocess.run([exe,*map(str,[*args,*options])],timeout=45,capture_output=True)
    if fail:
        assert proc.returncode and not proc.stdout,(proc.returncode,proc.stdout[:124])
        return
    assert not proc.returncode,proc.stderr[:190]
    a=json.loads(proc.stdout)
    assert str(work.parent) not in str(a)
    assert a["rows"]==sum(s["rows"] for s in a["sources"])
    assert a["whole"]==sum(s["whole"] for s in a["sources"])
    assert 0<=a["contents"]<=a["whole"]<=a["rows"]
    return a


def compare_brief(exe, work, ids, paths, *args):
    complete = versions(exe, work, ids, paths, *args)
    brief = versions(exe, work, ids, paths, *args, "--brief")
    assert not brief.get("items") and not complete.get("hits")
    assert {k:v for k,v in complete.items() if k!="items"} == {k:v for k,v in brief.items() if k!="hits"}
    keys = [item["job_id"] for item in complete["sources"]]
    for source, hit in zip(complete.get("items", []), brief.get("hits", []), strict=True):
        row = dict(source)
        row["source"] = keys.index(row.pop("job_id"))
        stream = row.pop("key").get("stream")
        if stream:
            row["stream"] = stream
        row.pop("file", None)
        row.pop("sha256", None)
        assert row == hit, (row, hit)
    return complete


def prepare(root):
    before,after,old,new=ext_images(root)
    aliases=root/"aliases.img"
    aliases.write_bytes(before)
    tool("debugfs","-w","-f","-",aliases,data=(
         "mkdir /docs2\nln /docs/report /docs/link\nln /docs/report /docs2/report\n"
         "sif /docs/report links_count 3\n"
         f"write {root/'first'} /docs/separate\n").encode())
    data=aliases.read_bytes()
    assert data.count(old)==2
    return before,after,data,old,new


def submit(exe,root,work,i,raw,flags):
    folder=root/("view-"+str(i))
    folder.mkdir()
    j=Pair(exe,folder,raw)
    j.work=work
    p=j.plan(*flags)
    r=j.run(p)
    d=diagnosis(j,p)[0]
    if r["receipts"]:
        assert review(j,p)["all_verified"]
    assert j.src.read_bytes()==raw and d["finished"]
    return j,p,r,d


def suite(exe,root):
    before,after,aliases,old,new=prepare(root)
    work=root/"work"
    work.mkdir()
    start=before.index(old)
    jobs=[]
    for i,(raw,flags) in enumerate((
      (before,(*EXT,*SCOPE)),(after,(*EXT,*SCOPE)),(before,(*EXT,"--list-only")),
      (aliases,(*EXT,*SCOPE)),(aliases,EXT),
      (before,(*EXT,*SCOPE,"--gap",f"{start+17}:73","--allow-partial")),
      (before,(*EXT,"--directory","docs2")),(before,("--driver","ext4")))):
        jobs.append(submit(exe,root,work,i,raw,flags))
    ids=[p["id"] for j,p,r,d in jobs]
    pinned=[p["id"]+"@"+d["snapshot"] for j,p,r,d in jobs]
    paths=[PATH,ALIAS,SIBLING,COPY]
    for j,p,r,d in jobs:
        j.src.rename(j.root/"absent")
        if j.target.exists():j.target.rename(j.root/"unavailable")
    saved=snapshot(work)
    def ask(*more,keys=ids,select=paths,fail=False):
        return versions(exe,work,keys,select,*more,fail=fail)
    all_rows=ask()
    rows=all_rows["items"]
    by_job=[[v for v in rows if v["job_id"]==x] for x in ids]
    assert [len(v) for v in by_job]==[1,1,1,2,2,1,0,0],all_rows["sources"]
    assert all_rows["rows"]==8 and all_rows["whole"]==6 and all_rows["contents"]==2
    assert [x["job_id"]+"@"+x["snapshot"] for x in all_rows["sources"]]==pinned
    a,b,c=[x[0] for x in by_job[:3]]
    assert a["key"]==b["key"]==c["key"] and a["candidate_id"]==b["candidate_id"]
    assert a["sha256"]==sha256(old).hexdigest() and b["sha256"]==sha256(new).hexdigest()
    assert a["content_group"]==1 and b["content_group"]==2
    assert c["delivery"]["grade"]=="listed" and not c["delivery"]["whole"]
    for i,expected in ((3,[PATH,ALIAS]),(4,[PATH,ALIAS,SIBLING])):
        multi,independent=sorted(by_job[i],key=lambda x:-len(x["paths"]))
        assert multi["paths"]==expected and independent["paths"]==[COPY]
        assert multi["key"]["object"]!=independent["key"]["object"]
        assert multi["candidate_id"]!=independent["candidate_id"]
        assert multi["file"]!=independent["file"]
        assert multi["sha256"]==independent["sha256"]==a["sha256"]
        assert multi["content_group"]==independent["content_group"]==1
    fragment=by_job[5][0]
    assert fragment["delivery"]["written"]==len(old)-73 and not fragment["delivery"]["whole"]
    for v in (c,fragment):
        assert not set(v).intersection(("content_group","file","sha256"))
    assert ask(keys=pinned)==all_rows
    assert ask("--driver","ext4")==all_rows and ask("--driver","xfs")["rows"]==0
    assert ask(select=[SIBLING])["rows"]==1
    by_num=ask("--object",a["key"]["object"],select=[])
    assert [v["rows"] for v in by_num["sources"]]==[1,1,1,1,1,1,0,0]
    assert sorted(by_num["items"][3]["paths"])==sorted([PATH,ALIAS])
    assert sorted(by_num["items"][4]["paths"])==sorted([PATH,ALIAS,SIBLING])
    assert all(v["candidate_id"]==a["candidate_id"] for v in by_num["items"])
    assert ask("--object",a["key"]["object"],select=[COPY])["rows"]==0
    assert all(v["paths"]==[ALIAS] for v in ask(select=[ALIAS])["items"])
    assert ask(select=["docs/Report","docs","docs/*"])["rows"]==0
    summary=ask("--summary")
    assert "items" not in summary and summary=={k:v for k,v in all_rows.items() if k!="items"}
    for size in (1,3,8,64):
        seen=[]
        while True:
            a=ask("--limit",size,"--offset",len(seen),keys=pinned)
            assert a["rows"]==8 and a["contents"]==2
            seen.extend(a["items"])
            if not a.get("next"):break
            assert a["next"]==len(seen) and len(seen)<8
        assert seen==rows
    assert not ask("--offset",2**31-1).get("items")
    custom=ask(keys=ids[::-1])
    assert {r["job_id"] for r in custom["items"]}==set(ids[:6])
    denied=0
    for keys in ([],[ids[0],ids[0]],ids+[ids[0]],["1"],["0"*64],[ids[0]+"@"],
                 [ids[0]+"@"+pinned[1].split("@")[1]],[pinned[0]+"@"]):
        ask(keys=keys,fail=True)
        denied+=1
    for choice in ([],[""],[".."],["/docs/report"],["docs/../report"],["docs//report"],
                   ["docs:report"],[PATH,PATH],["a"*4097],[str(i) for i in range(17)]):
        ask(select=choice,fail=True)
        denied+=1
    for opts in (("--summary","--offset",0),("--limit",65),("--driver",""),("--offset",-1),("--limit",-1)):
        ask(*opts,fail=True)
        denied+=1
    # RU03i. All original images and export roots are now absent.
    find = lambda *opts: ask(*opts, keys=pinned, select=[])
    exact = ask(select=[PATH], keys=pinned)
    assert find("--name", "report", "--directory", "docs") == exact
    assert find("--contains", "EPO", "--suffix", "RT", "--directory", "docs", "--ignore-case") == exact
    assert find("--contains", "epo", "--directory", "docs2") == ask(select=[SIBLING], keys=pinned)
    assert find("--name", "REPORT")["rows"] == 0
    assert find("--name", "REPORT", "--ignore-case", "--directory", "DOCS")["rows"] == 0
    assert find("--name", "*port")["rows"] == 0
    assert find("--contains", "docs")["rows"] == 0
    assert find("--name", "separate") == ask(select=[COPY],keys=pinned)
    assert find("--suffix", "ink") == ask(select=[ALIAS],keys=pinned)
    for cursor in (0, 2, 4, 6, 8):
        compare_brief(exe, work, pinned, [], "--name", "report", "--offset", cursor, "--limit", 2)
    assert compare_brief(exe, work, pinned, paths) == all_rows
    known = find("--name", "report")
    assert known["rows"] == 6 and known["whole"] == 4 and known["contents"] == 2
    assert [r["paths"] for r in known["items"]] == [[PATH]]*4+[[PATH,SIBLING],[PATH]]
    assert not find("--name", "report", "--status", "deleted")["rows"]
    assert not find("--name", "report", "--max-size", 0)["rows"]
    assert not find("--name", "report", "--max-size", len(old)-1)["rows"]
    assert find("--name", "report", "--min-size", len(old), "--max-size", len(old)) == known
    assert find("--name", "report", "--summary") == {k:v for k,v in known.items() if k!="items"}
    for width in (1,2,5,64):
        parts = []
        while True:
            page = find("--name", "report", "--limit", width, "--offset", len(parts))
            assert page["rows"] == len(known["items"]) and page["sources"] == known["sources"]
            parts.extend(page["items"])
            if not page.get("next"):
                break
            assert page["next"] == len(parts) < known["rows"]
        assert parts == known["items"]
    denied_find = [
        ("--ignore-case",), ("--name", ""), ("--name", "a/b"), ("--name", "."),
        ("--directory", "docs/.."), ("--directory", "/docs"), ("--suffix", ":data"),
        ("--name", "r", "--contains", "r"), ("--name", "r", "--suffix", "r"),
        ("--name", "report", "--object", "123"), ("--path", PATH, "--min-size", 1),
        ("--min-size", -1), ("--max-size", -1), ("--min-size", 2, "--max-size", 1),
        ("--min-size", 0, "--min-size", 1), ("--suffix", "a", "--suffix", "b"),
        ("--max-size", 1<<63), ("--contains", "q"*4097), ("--name", "report", "--limit", 65),
        ("--suffix", "port", "--summary", "--offset", 0)]
    for opts in denied_find:
        ask(*opts, keys=pinned, select=[], fail=True)
    ask("--name","report",keys=[pinned[0],ids[1]+"@"+pinned[0].split("@")[1]],select=[],fail=True)
    print("RU03i offline",len(ids),known["rows"],known["whole"],known["contents"],
          "blocked",len(denied_find)+1,flush=True)
    assert snapshot(work)==saved
    print("SN01a eight views",all_rows["rows"],all_rows["whole"],all_rows["contents"],"and",denied,"denials",flush=True)



def verify_driver(job,p,report,driver,originals):
    refs={(key if isinstance(key,tuple) else (key,"")):
          (data if isinstance(data,str) else sha256(data).hexdigest())
          for key,data in originals.items()}
    names=sorted(set(x[0] for x in refs))
    seen=set()
    ids=set()
    for i in range(0,len(names),16):
        batch=names[i:i+16]
        index=0
        while True:
            page=versions(job.exe,job.work,[p["id"]],batch,"--driver",driver,"--offset",index)
            for v in page.get("items",[]):
                if v["status"]!="live":continue
                assert v["job_id"]==p["id"] and v["delivery"]["whole"]
                x,=[x for x in report["candidates"] if x["id"]==v["candidate_id"]]
                assert x["file"]["key"]==v["key"] and x["driver"]==v["driver"]==driver
                ids.add(x["id"])
                for path in v["paths"]:
                    k=(path,v["key"].get("stream",""))
                    assert path in batch and k not in seen and refs[k]==v["sha256"],(driver,k)
                    seen.add(k)
            if not page.get("next"):break
            assert index<page["next"]
            index=page["next"]
    assert seen==set(refs) and seen
    print("SN01a FS05",driver,len(seen),len(ids),flush=True)
    selected=0
    for stream in sorted({k[1] for k in refs}):
        positions=sorted({k[0] for k in refs if k[1]==stream})
        for i in range(0,len(positions),16):
            batch=positions[i:i+16]
            page=versions(job.exe,job.work,[p["id"]],batch,"--stream="+stream,"--status","live","--limit",64)
            assert page["rows"]==page["whole"] and not page.get("next")
            got={}
            for row in page.get("items",[]):
                assert row["status"]=="live" and row["key"].get("stream","")==stream
                for path in row["paths"]:
                    assert path not in got
                    got[path]=row["sha256"]
            assert got=={k:refs[k,stream] for k in batch}
            selected+=len(got)
    assert selected==len(refs)
    print("SN01b FS05",driver,selected,flush=True)
    known=set(refs)
    exact={k:[] for k in ids}
    short={"project/原件-数据-💾.txt":"__-__-~1.TXT",
           "project/a long name with spaces and capitals.BIN":"ALONGN~1.BIN"}
    objects={}
    for x in report["candidates"]:
        if x["id"] not in ids:continue
        key=x["file"]["key"]
        # Independent 8.3 names on the lab FAT12 fixture. Do not count these
        # alternate links as extra deliveries or infer any aliases on exFAT.
        for link in x["file"].get("links",[]):
            path=link.get("path")
            if not link.get("proven") or (path,key.get("stream","")) not in known:continue
            exact[x["id"]].append(path)
            if driver=="fat" and path.startswith("project/"):
                alias="project/"+short.get(path,path.split("/")[-1].upper())
                assert alias!=path and (alias,"") not in refs
                refs[alias,""]=refs[path,""]
                exact[x["id"]].append(alias)
        objects.setdefault((key["volume"],key["object"]),set()).add(x["id"])
    recovered=set()
    for (volume,num),expected in objects.items():
        got=set()
        index=0
        while True:
            page=versions(job.exe,job.work,[p["id"]],[],"--driver",driver,"--volume",volume,
                          "--object",num,"--status","live","--offset",index,"--limit",64)
            for v in page.get("items",[]):
                assert v["job_id"]==p["id"] and v["delivery"]["whole"] and v["driver"]==driver
                assert v["candidate_id"] not in got and not v.get("name_unconfirmed")
                assert v["key"]["volume"]==volume and v["key"]["object"]==num
                assert 1<=len(v["paths"])<=16 and len(set(v["paths"]))==len(v["paths"])
                assert sorted(v["paths"])==sorted(exact[v["candidate_id"]]),(driver,v["paths"],exact[v["candidate_id"]])
                for path in v["paths"]:
                    assert refs[path,v["key"].get("stream","")]==v["sha256"]
                got.add(v["candidate_id"])
            if not page.get("next"):break
            assert index<page["next"]
            index=page["next"]
        assert got==expected and not got.intersection(recovered)
        recovered.update(got)
    assert recovered==ids
    verify_search(job,p,report,driver,refs,exact)
    print("SN02b FS05",driver,len(objects),len(recovered),flush=True)



def verify_search(job, plan, report, driver, refs, exact):
    """RU03j. Resolve every confirmed name and stream against independent contents."""
    sizes = {item["candidate_id"]:item["logical"]["length"] for item in report["receipts"]}
    digest = {item["candidate_id"]:item["sha256"] for item in report["receipts"]}
    common = ("--driver", driver, "--status", "live")
    page = versions(job.exe, job.work, [plan["id"]], [], *common, "--min-size", 0, "--summary")
    assert page["whole"] == len(exact) and not page.get("items")
    sealed = plan["id"]+"@"+page["sources"][0]["snapshot"]
    saved = job.preserve(plan)
    compare_brief(job.exe, job.work, [sealed], [], *common, "--min-size", 0, "--limit", 64)
    queries = 0
    objects = {x["id"]:x["file"]["key"].get("stream","") for x in report["candidates"] if x["id"] in exact}
    assert set(objects) == set(exact)
    for ident, names in sorted(exact.items()):
        stream, size = objects[ident], sizes[ident]
        for path in names:
            directory, _, name = path.rpartition("/")
            query = [*common, "--name", name, "--stream="+stream, "--min-size", size, "--max-size", size]
            if directory:
                query += ["--directory", directory]
            result = versions(job.exe, job.work, [sealed], [], *query, "--limit", 64)
            assert not result.get("next") and result["whole"] > 0
            matched = {}
            for row in result["items"]:
                key = row["candidate_id"]
                assert row["size"] == size and row["key"].get("stream", "") == stream
                assert not row.get("paths_truncated") and not row.get("name_unconfirmed")
                assert all(p.split("/")[-1] == name and (not directory or p.startswith(directory+"/"))
                           for p in row["paths"])
                if not row["delivery"]["whole"]:
                    continue
                assert key not in matched and digest[key] == row["sha256"]
                for alias in row["paths"]:
                    assert refs[alias, stream] == row["sha256"]
                matched[key] = set(row["paths"])
            expected = {}
            for key, paths in exact.items():
                if objects[key] != stream or sizes[key] != size:
                    continue
                group = {p for p in paths if p.split("/")[-1] == name and
                         (not directory or p.startswith(directory+"/"))}
                if group:
                    expected[key] = group
            assert matched == expected and path in matched[ident], (driver, path, matched, expected)
            queries += 1
    assert queries == len(refs)
    assert not versions(job.exe, job.work, [sealed], [], *common, "--suffix", ".outside-fixture")["rows"]
    assert saved == job.preserve(plan)
    print("RU03j driver",driver,"aliases",queries,"candidates",len(exact),"bytes",sum(sizes[x] for x in exact),flush=True)


def modes(exe,root):
    work=root/"views"
    work.mkdir()
    before=ext_images(root)[0]
    a,estimate,report,diag=submit(exe,root,work,11,before,(*EXT,*SCOPE,"--report-only"))
    item=versions(exe,work,[estimate["id"]],[PATH])
    assert item["rows"]==1 and item["whole"]==item["contents"]==0
    assert item["sources"][0]["mode"]=="estimate" and not item["items"][0].get("file")
    _,carved,_,_=submit(exe,root,work,12,BODY,(*GZIP,"--report-only"))
    p=a.plan(*EXT,*SCOPE,"--max-read",len(before)+512)
    a.run(p,fail=True)
    d=diagnosis(a,p)[0]
    assert not d["finished"] and d.get("stop_code")=="read_bytes",d
    initial=snapshot(work)
    for bad in (carved,p):
        versions(exe,work,[estimate["id"],bad["id"]],[PATH],fail=True)
    assert snapshot(work)==initial
    print("SN01a estimate only, unfinished and carving jobs rejected",flush=True)

if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use the test lab")
    with TemporaryDirectory() as td:suite(Path(sys.argv[1]).resolve(),Path(td))
    with TemporaryDirectory() as td:modes(Path(sys.argv[1]).resolve(),Path(td))

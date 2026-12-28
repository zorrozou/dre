"""Remote CLI checks for the saved tree. No source or destination needed at query time."""
from pathlib import Path
import json
import os
import subprocess
import sys
import tempfile

from acceptance import cli, digest, run_job
from btrfs import format_single, source_tree
from ext4 import kernel_image
from names import ALIAS


def size(obj):
    # Same serialization for both sides; neither includes prompts or model output.
    text = json.dumps(obj, ensure_ascii=False, separators=(",",":"), sort_keys=True)
    if os.getenv("DRE_COUNT_TREE")=="1":
        import tiktoken
        enc = tiktoken.get_encoding("o200k_base")
        return len(enc.encode_ordinary(text))
    return len(text.encode())


def measure(topic, report, page):
    full, short = size(report), size(page)
    unit = "o200k_base" if os.getenv("DRE_COUNT_TREE")=="1" else "bytes"
    print("tree", topic, unit, full, short, round((1-short/full)*100,1), flush=True)


def inspect(exe, image, args, check):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        s, _, _ = run_job(exe, root, image, args)
        ref = ["--work",root/"work","--job",s["job_id"]]
        report = cli(exe,"query",*ref)
        state = root/"work"/("job-"+s["job_id"])/"state.json"
        before = state.read_bytes()
        (root/"source").rename(root/"unplugged")
        (root/"out").rename(root/"offsite")
        def page(*flags):
            p = cli(exe,"query",*ref,"--tree",*flags)
            assert p["job_id"]==s["job_id"] and p["status"]==s["status"]
            return p
        check(report,page)
        for flags in [("--tree","--summary"),("--tree","--limit",257),
                      ("--tree","--offset",-1),("--tree","--directory","../bad"),
                      ("--tree","--directory","x","--unplaced"),("--unplaced",),
                      ("--tree","--offset",10000000)]:
            cli(exe,"query",*ref,*flags,fail=True)
        assert before==state.read_bytes()
        assert not (root/"source").exists() and not (root/"out").exists()


def sparse(report,page):
    root = page()
    counts = root["counts"]
    assert counts["paths"]==172 and counts["candidates"]==counts["deliveries"]==1
    assert len(report["candidates"])==1 and len(report["receipts"])==1
    truth = {link["path"] for link in report["candidates"][0]["file"]["links"] if link["proven"]}
    assert truth=={"sparse"} | {d+"/"+str(i).zfill(4)+"-"+"n"*47
                              for d,n in (("medium",20),("wide",151)) for i in range(n)}
    assert [(r["name"],r.get("paths",1)) for r in root["entries"]]==[("medium",20),("wide",151),("sparse",1)]
    assert root["targets"][0]["single"]==report["receipts"][0]
    assert page("--unplaced")["rows"]==0 and page("--directory","med")["rows"]==0
    measure("xfs-root",report,root)
    for folder,n in (("medium",20),("wide",151)):
        full = page("--directory",folder,"--limit",256)
        assert full["rows"]==n and len(full["targets"])==1
        target = full["targets"][0]
        assert target["single"]==report["receipts"][0]
        assert all(e["target_index"]==0 for e in full["entries"])
        assert {folder+"/"+e["name"] for e in full["entries"]}=={t for t in truth if t.startswith(folder+"/")}
        rows,off = [],0
        while True:
            p=page("--driver","xfs","--object",target["key"]["object"],"--directory",folder,"--limit",13,"--offset",off)
            assert p["targets"]==[target] and p["counts"]==full["counts"]
            rows.extend(p["entries"])
            if "next" not in p:
                break
            assert p["next"]==off+13
            off=p["next"]
        assert rows==full["entries"]
        measure("xfs-"+folder,report,full)


def historical(report,page):
    assert page()["rows"]==page("--directory","project")["rows"]==0
    p=page("--unplaced")
    assert p["counts"]["candidates"]==4 and p["counts"]["deliveries"]==5, p
    expected={"project/report.txt","project/report-link","project/renamed"}
    links=[e for e in p["entries"] if e["kind"]=="hint" and e["hint"]["path"] in expected]
    assert {e["hint"]["path"] for e in links}==expected
    assert len({e["target_index"] for e in links})==1
    assert all(not e["hint"]["proven"] for e in links)
    part,=[t for t in p["targets"] if t["receipts"]==2]
    assert part["grade"]=="partial" and "single" not in part and part["written"]==2<<20
    print("tree XFS old names, four versions and five receipts",flush=True)


def joined(report,page):
    p=page("--unplaced")
    assert p["counts"]["candidates"]==2 and p["counts"]["deliveries"]==1 and p["counts"]["written"]==4272
    row,=[e for e in p["entries"] if e["kind"]=="carved"]
    fmt=p["targets"][row["target_index"]]
    assert fmt["receipts"]==0 and fmt["via"]==report["receipts"][0]["candidate_id"]
    print("tree XFS and Lucene single receipt verified",flush=True)


def subvolumes(report,page):
    root=page()
    assert root["counts"]["paths"]==10 and root["counts"]["candidates"]==8
    dirs=("docs","older/docs")
    selected=[]
    for d in dirs:
        p=page("--directory",d)
        assert p["counts"]["paths"]==5 and len(p["targets"])==4
        rows={e["name"]:p["targets"][e["target_index"]] for e in p["entries"]}
        assert rows["report"]==rows["other"]
        assert all(x["key"]==next(c["file"]["key"] for c in report["candidates"] if c["id"]==x["candidate_id"]) for x in rows.values())
        selected.append(rows["report"])
    assert selected[0]["key"]["tree"]!=selected[1]["key"]["tree"]
    assert selected[0]["single"]["sha256"]!=selected[1]["single"]["sha256"]
    measure("btrfs-root",report,root)


def names(report,page):
    literal=page("--directory",ALIAS)
    assert literal["rows"]==1 and literal["entries"][0]["name"]=="child.bin"
    assert literal["targets"][0]["single"]["sha256"]==digest(b"literal parent")
    h=page("--unplaced")
    assert h["counts"]["hints"]==8
    colliding,=[e for e in h["entries"] if e.get("hint",{}).get("path")==ALIAS+"/child.bin"]
    assert h["targets"][colliding["target_index"]]["single"]["sha256"]==digest(b"untrusted parent")
    assert page("--directory","project")["rows"]==4
    print("tree ext4 substitute and literal directories kept separate",flush=True)


def ntfs_reference(exe):
    from ntboot import ALL, erased, new
    raw, values = new(512, 4096)
    damaged = erased(raw, 4)
    target = values[-1]
    correct = digest(target)
    start = raw.index(target)
    cases = [
        ([], "not_checked", "not_checked", 3),
        (["--match-sha256", correct], "matched", "different", 1),
        (["--match-sha256", digest(b"unknown")], "different", "different", 0),
        (["--match-sha256", correct, "--gap", f"{start+4096}:73", "--allow-partial"], "unavailable", "different", 0),
    ]
    for flags, expect, other, count in cases:
        def validate(report, page):
            targets = page()["targets"]
            assert len(targets) == 3
            assert sum(x["receipts"] for x in targets) == count
            for item in targets:
                is_target = item["size"] == len(target)
                assert item["original_sha256_result"] == (expect if is_target else other), item
                if item["receipts"]:
                    assert item["single"]["verified"]
                if is_target and expect == "matched":
                    assert item["single"]["sha256"] == correct and item["grade"] == "mapped"
                    measure("ntfs-reference", report, page())
                if is_target and expect == "unavailable":
                    assert item["grade"] == "partial" and item["written"] == 0
            for n, item in enumerate(targets):
                one = page("--limit", 1, "--offset", n)["targets"]
                assert one == [item]
        inspect(exe, damaged, ["--driver", "ntfs", *ALL, *flags], validate)
    print("tree NTFS: offline comparison, three streams, four reference states, paging and receipts passed", flush=True)


def old_reports(exe, previous):
    """Read previously completed NTFS jobs without executing old plans."""
    from ntboot import new
    from selectfiles import Job
    from restart import snapshot
    image, originals = new(512, 4096)
    options = [
        ([], ["not_checked"] * 3),
        (["--match-sha256", digest(originals[1])], ["different", "different", "matched"]),
        (["--list-only"], ["not_checked"] * 3),
    ]
    with tempfile.TemporaryDirectory() as tmp:
        folder = Path(tmp)
        job = Job(previous, folder, "ntfs", image)
        saved = []
        for flags, expected in options:
            result, _ = job.run("--include-live", *flags)
            assert result["filesystems"][0]["driver"]["version"] == "5"
            ref = ["--work", job.work, "--job", result["summary"]["job_id"]]
            # Job.run includes a resume. Compare both readers on that same
            # final checkpoint so cumulative read counts refer to one time.
            saved.append((ref, cli(previous, "query", *ref), expected))
        (folder/"source").rename(folder/"offline")
        job.out.rename(folder/"offsite")
        before = snapshot(folder)
        for ref, report, expected in saved:
            assert cli(exe, "query", *ref) == report
            page = cli(exe, "query", *ref, "--tree")
            assert sorted(t["original_sha256_result"] for t in page["targets"]) == expected
        assert snapshot(folder) == before
    print("tree ntfs/5: three offline reports, prior read counts and stored files unchanged", flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("isolated lab only")
    exe=Path(sys.argv[1]).resolve()
    ntfs_reference(exe)
    if previous := os.getenv("DRE_NTFS_PREVIOUS"):
        old_reports(exe, previous)
    inspect(exe,kernel_image("xfs-tree"),["--driver","xfs","--include-live"],sparse)
    inspect(exe,kernel_image("xfs"),["--driver","xfs","--allow-partial"],historical)
    inspect(exe,kernel_image("xfs-join"),["--driver","xfs","--driver","lucene"],joined)
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        src,_=source_tree(root)
        inspect(exe,format_single(root,src).read_bytes(),["--driver","btrfs","--include-live"],subvolumes)
    recipe=Path(__file__).with_name("create-names.sh")
    image=subprocess.run(["sudo","-n","unshare","--mount","--propagation","private",
                          "/bin/bash","-s","--","ext4"],input=recipe.read_bytes(),check=True,stdout=subprocess.PIPE).stdout
    inspect(exe,image,["--driver","ext4","--include-live"],names)

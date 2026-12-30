"""NTFS 3.1 fallback boot, protected system records and stream exclusions."""
import hashlib
import os
from pathlib import Path
import sys
import tempfile

from acceptance import digest
from ext4 import kernel_image, tool
from indexed import deny
from ntfs import layout
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped

CURRENT_NTFS = "16"
MODE=("--method","backup-boot")
ALL=(*MODE,"--include-live")


def num(x,i,w=8):
    return int.from_bytes(x[i:i+w],"little")


def new(sector,cluster):
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        path=root/"image"
        with path.open("xb")as f:
            f.truncate(48<<20)
        tool("mkntfs","-F","-Q","-s",sector,"-c",cluster,path)
        values=[hashlib.shake_256(str(k).encode()).digest(size) for k,size in enumerate((400,17,cluster*2+1179))]
        for k,body in enumerate(values):
            (root/"value").write_bytes(body)
            opts=("-N","notes") if k==1 else ()
            tool("ntfscp",*opts,path,root/"value","/note" if k<2 else "/other")
        return path.read_bytes(),values


def erased(x,slots=0):
    sector=num(x,11,2)
    assert x[:sector]==x[-sector:] and (num(x,40)+1)*sector==len(x)
    m,_,r=layout(x)
    return bytes(sector)+x[sector:m]+bytes(slots*r)+x[m+slots*r:]


def check(exe,x,values,*extra,mirrored=False):
    with tempfile.TemporaryDirectory() as tmp:
        job=Job(exe,Path(tmp),"ntfs",x)
        r,files=job.run(*ALL,*extra,"--save-index")
        assert r["summary"]["status"]=="partial" and sorted(files)==sorted(values),(str(r["filesystems"])[:635],list(map(len,files)))
        for c in r["candidates"]:
            ev=c["evidence"]
            [item]=[e for e in ev if e["check"]=="NTFS backup boot"]
            assert item["result"]=="corroborated" and "serial has no independent checksum" in item["reason"]
            assert any(e["check"]=="bootstrap" and e["result"]=="mirror" for e in ev)==mirrored
        idx=r["summary"]["index_id"]
        q,b=job.run(*ALL,*extra,"--from-index",idx)
        assert q["summary"]["reused_index"]==idx and files==b
        assert r["receipts"]==q["receipts"] and r["candidates"]==q["candidates"]
        deny(job,"--include-live",*extra,"--from-index",idx)
        assert (Path(tmp)/"source").read_bytes()==x
        return r


def layouts(exe):
    for s,c in ((512,512),(512,1024),(512,4096),(1024,2048),(2048,4096),(4096,4096),(512,32768),(4096,65536)):
        x,want=new(s,c)
        base=check(exe,erased(x),want)
        lost=check(exe,erased(x,4),want,mirrored=True)
        gap=check(exe,x,want,"--gap",f"0:{s}")
        torn=check(exe,x[:510]+b"XX"+x[512:],want)
        for report in (base,lost,gap,torn):
            assert sorted(c["file"]["key"].get("stream","") for c in report["candidates"])==["","","notes"]
            for row in report["candidates"]:
                for run in row["file"]["runs"]:
                    i,n,a=run["offset"],run["length"],run["physical"]
                    body=next(v for v in want if len(v)==row["file"]["size"])
                    assert run["state"]=="data" and body[i:i+n]==x[a:a+n]
        print("NT05b",s,c,"four variants",4*len(want),4*sum(map(len,want)),"bytes, ADS, source runs and index scope",flush=True)

def native(exe):
    lz=b"after unlink, "*4681+b"ab"+(hashlib.shake_256(b"entropy").digest(512)*8+bytes(4096))*8+b"last"*1961
    sparse=bytes(4096).join(hashlib.shake_256(str(i).encode()).digest(4096) for i in range(416))
    examples=[("ntfs",[b"DRE-kernel-data\n"*8192+b"EndOfRecord",b"",b"abc",b"live"]),("ntfs-lz",[lz]),
              ("ntfs-list",[sparse]),("ntfs-list-deleted",[sparse])]
    for name,values in examples:
        raw=kernel_image(name)
        x=erased(raw,4)
        r=check(exe,x,values,mirrored=True)
        if name=="ntfs":
            with tempfile.TemporaryDirectory() as tmp:
                j=Job(exe,Path(tmp),"ntfs",x)
                _,dead=j.run(*MODE)
                assert sorted(dead)==sorted(values[:-1])
                report,live=j.run(*ALL,"--directory","project")
                assert live==[b"live"]
                item=next(c for c in report["candidates"] if c["file"]["status"]=="live")
                assert {z["path"] for z in item["file"]["links"]}=={"project/alive","project/active-link"}
        if name=="ntfs-lz":
            assert all(p["state"]=="decoded" for p in r["candidates"][0]["content"])
        if name.startswith("ntfs-list"):
            rows=r["candidates"][0]["file"]["runs"]
            assert len(rows)==831 and sum(p["state"]=="known_zero"for p in rows)==415
        print("NT05b",name,len(values),sum(map(len,values)),"bytes with primary sector and four system slots missing",flush=True)


def boundaries(exe, raw, original):
    damaged = erased(raw, 4)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        shift = 137
        payload = b"!" * shift + damaged + b"?" * 113
        job = Job(exe, root, "ntfs", payload)
        selected = ("--read", f"{shift}:{len(raw)}")
        report, actual = job.run(*ALL, *selected)
        assert sorted(actual) == sorted(original)
        assert report["filesystems"][0]["status"] == "partial"
        for args in [ALL, (*ALL, "--read", f"{shift}:{len(raw)-1}"),
                     (*ALL, *selected, "--gap", f"{shift+len(raw)-1}:1"),
                     ("--include-live", *selected)]:
            result, bodies = job.run(*args)
            assert not bodies and not result["candidates"] and not result["receipts"]
        assert (root/"source").read_bytes() == payload
    with tempfile.TemporaryDirectory() as tmp:
        job = Job(exe, Path(tmp), "ntfs", raw)
        result, bodies = job.run(*ALL)
        assert result["filesystems"][0]["status"] == "unsupported" and not bodies
        job.plan(*ALL, "--method", "standard", fail=True)
        result, bodies = job.run("--include-live", "--method", "standard")
        assert result["summary"]["status"] == "completed" and sorted(bodies) == sorted(original)
    print("NT05b selected range at 137 bytes, method separation, tail loss and ordinary controls passed", flush=True)


def coverage(exe, raw, values):
    # Address only gaps on this newly formatted volume. Missing mandatory
    # witnesses must leave zero deliveries even when fragments are allowed.
    mft, cluster, record = layout(raw)
    mirror = num(raw, 56)*cluster
    damaged = erased(raw)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        job = Job(exe, root, "ntfs", damaged)
        for pos in [mirror+i*record for i in range(4)] + [mft+i*record for i in (5, 6, 7)]:
            deny(job, *ALL, "--allow-partial", "--gap", f"{pos}:1")
        assert not list(job.out.iterdir()) and (root/"source").read_bytes() == damaged
    with tempfile.TemporaryDirectory() as tmp:
        job = Job(exe, Path(tmp), "ntfs", raw)
        result, bodies = job.run("--include-live", "--gap", f"{mft+7*record}:1")
        assert result["summary"]["status"] == "partial" and sorted(bodies) == sorted(values)
        issues = result["filesystems"][0]["issues"]
        assert any(i["check"] == "NTFS metadata coverage" and i["result"] == "incomplete" for i in issues)
    print("NT05b 7 missing witnesses with no delivery, incomplete metadata coverage reported on standard", flush=True)


def integrity(exe, raw, original):
    from digests import check as match
    value = original[-1]
    expected = digest(value)
    start = raw.index(value)
    for data, opts in [(raw, ("--include-live",)), (erased(raw, 4), ALL)]:
        with tempfile.TemporaryDirectory() as tmp:
            job = Job(exe, Path(tmp), "ntfs", data)
            listing, empty = job.run(*opts, "--list-only", "--save-index")
            assert not empty and len(listing["candidates"]) == len(original)
            index = listing["summary"]["index_id"]
            result, copies = job.run(*opts, "--from-index", index)
            assert sorted(copies) == sorted(original)
            assert all(c["grade"] == "mapped" and "checked_sha256" not in c for c in result["candidates"])
            for c in result["candidates"]:
                assert any(e["check"] == "mapping" and "not independently authenticated" in e["reason"]
                           for e in c["evidence"])
            for rec, body in zip(result["receipts"], copies, strict=True):
                assert rec["verified"] and rec["sha256"] == digest(body)
            checked = match(job, [expected], [value], *opts, "--from-index", index)
            assert checked["summary"]["digest_matches"] == 1
            wrong = digest(b"other version")
            match(job, [wrong], [], *opts, missing=[wrong])
            restricted = match(job, [expected], [], *opts, "--directory", "elsewhere", missing=[expected])
            assert not restricted["summary"].get("digest_checks")
            offset, loss = 4096, 73
            fault = ("--gap", f"{start+offset}:{loss}")
            partial, others = job.run(*opts, *fault)
            assert sorted(others) == sorted(original[:-1])
            item, = [c for c in partial["candidates"] if c["grade"] == "partial"]
            assert item["readable"] == len(value)-loss and item["disposition"] == "withheld"
            fragments, bodies = job.run(*opts, *fault, "--allow-partial")
            assert sorted(bodies) == sorted(original[:-1]+[value[:offset], value[offset+loss:]])
            assert all(rec["verified"] for rec in fragments["receipts"])
            incomplete = match(job, [expected], [], *opts, *fault, "--allow-partial", missing=[expected])
            assert not any("checked_sha256" in c for c in incomplete["candidates"] if c["grade"] == "partial")
            assert (Path(tmp)/"source").read_bytes() == data
    print("NT05b both methods: listed, mapped, original digest, mismatches, scope, 73-byte loss and partial opt-in passed", flush=True)


def reopen(exe, raw, values, worker):
    replay(exe, erased(raw, 4), values, worker, ALL, "NT05b")


def replay(exe, raw, values, worker, options, tag):
    from restart import snapshot
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root, raw, 1 << 20, 4)
        hashes = [digest(Path(item["path"]).read_bytes()) for item in spec["members"]]
        control = None
        for stage in ("run", "probe", "filesystem-batch", "validated", "writing", "published", "receipt", "index-ready"):
            job = Restart(exe, worker, root/stage, spec, ("--driver", "ntfs", *options))
            plan = job.plan("--save-index")
            if stage == "run":
                job.call("run", plan)
            else:
                job.stop(plan, stage)
                job.call("resume", plan)
            report = job.report(plan)
            if control is None:
                control = report
            assert report["summary"]["status"] == "partial"
            assert sorted(job.files(plan, report)) == sorted(values)
            compare(report, control)
            outputs = snapshot(job.out)
            job.call("resume", plan)
            compare(job.report(plan), control)
            assert snapshot(job.out) == outputs
            assert job.report(plan)["summary"]["index_id"] == report["summary"]["index_id"]
        exhausted = job.plan("--max-read", len(raw)+512)
        job.call("run", exhausted, fail=True)
        assert job.report(exhausted)["summary"]["status"] == "budget_exhausted"
        assert not job.output(exhausted).exists()
        assert hashes == [digest(Path(item["path"]).read_bytes()) for item in spec["members"]]
    print(tag, "four input members, 7 process exits, two resumes, stable outputs, budget and source digests passed", flush=True)


def versions(exe, previous, raw, values, worker, previous_version="5"):
    from restart import snapshot
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        image = root/"volume"
        image.write_bytes(raw)
        image.chmod(0o400)
        spec = dict(members=[dict(id="disk", path=str(image))], target="disk")
        args = ("--driver", "ntfs", "--include-live")
        for before, after, version in [(previous, exe, previous_version), (exe, previous, CURRENT_NTFS)]:
            job = Restart(before, worker, root/version, spec, args)
            plan = job.plan("--list-only", "--save-index")
            job.call("run", plan)
            inventory = job.report(plan)
            assert inventory["filesystems"][0]["driver"]["version"] == version
            key = inventory["summary"]["index_id"]
            job.exe = after
            job.call("resume", plan, fail=True)
            incompatible = job.plan("--from-index", key)
            job.call("run", incompatible, fail=True)
            assert not snapshot(job.out)
            rebuilt = job.plan("--save-index")
            job.call("run", rebuilt)
            recovered = job.report(rebuilt)
            assert recovered["summary"]["index_id"] != key
            assert sorted(job.files(rebuilt, recovered)) == sorted(values)
        assert image.read_bytes() == raw
    print("NT05b incompatible driver versions reject previous plans and indexes in both directions, new plans match originals", flush=True)


def checks(exe):
    raw, values = new(512, 4096)
    boundaries(exe, raw, values)
    coverage(exe, raw, values)
    integrity(exe, raw, values)
    if worker := os.environ.get("DRE_RESTART_TEST"):
        reopen(exe, raw, values, worker)
        if previous := os.environ.get("DRE_NTFS_PREVIOUS"):
            versions(exe, previous, raw, values, worker)


if __name__=="__main__":
    if not __debug__ or os.geteuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("Run with assertions enabled in the designated private Linux lab.")
    exe=Path(sys.argv[1]).resolve()
    layouts(exe)
    native(exe)
    checks(exe)

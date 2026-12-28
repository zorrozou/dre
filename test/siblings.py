"""Independent checks of two LV domains on the same PV and MD mirror."""
import copy
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

from acceptance import cli, digest
from extjournal import SIZE, LOG, ROLE, HISTORY, truth
from lvm import group, volume, stripe, segment, pv, START, PE, uuid
from md import START as MD
from mdread import graph
from storage import storage_job, MIB

DEV = 84*MIB
ARGS = ["--driver", "ext4", *HISTORY]


def epochs(mode="epochs"):
    script = Path(__file__).with_name("create-extlog.sh")
    with tempfile.TemporaryFile() as tmp:
        p = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                            "/bin/bash", "-s", "--", mode],
                           input=script.read_bytes(), stdout=tmp, stderr=subprocess.PIPE, timeout=90)
        assert p.returncode == 0, p.stderr[-500:]
        assert tmp.tell() == 2*(SIZE+LOG)
        tmp.seek(0)
        old, before, data, log = tmp.read(SIZE), tmp.read(LOG), tmp.read(SIZE), tmp.read(LOG)
        assert data != old and before != log
        for a, b in ((data, old), (log, before)):
            assert a[1128:1144] == b[1128:1144] != bytes(16)
        return data, log, before


def attach(spec, inputs):
    for ident, lv, length in [("primary", "source", SIZE), ("companion", "archive", LOG)]:
        spec["views"].append(dict(id=ident, kind="lvm2", inputs=inputs[:], length=length,
                                  lvm=dict(lv=lv)))
    spec["target"] = "primary"
    spec["attachments"] = [dict(id="wal", role=ROLE, view="companion")]
    return spec


def stack(root, data, log, *, mirror=True, holes=None, mode="plain"):
    start = SIZE//PE - int(mode=="overlap")
    logs = stripe(0, LOG//PE, [("pv0", start)])
    if mode=="zero":
        logs = segment(0, LOG//PE, "zero")
    lvs = [volume("source", [stripe(0, SIZE//PE, [("pv0", 0)])]), volume("archive", [logs])]
    path = pv(root, "pv", 0, group(count=1, lvs=lvs, dev=DEV), dev=DEV)
    path.chmod(0o600)
    with path.open("r+b") as f:
        f.seek(START)
        f.write(data)
        f.write(log)
    path.chmod(0o400)
    if not mirror:
        return attach(dict(members=[dict(id="raw", path=str(path))], views=[]), ["raw"])
    raw = path.read_bytes()
    spec = graph(root, [raw,raw], DEV, span=DEV+2*MIB, level=1, unit=0, layout=0, holes=holes)
    return attach(spec, ["array"])


def verify(report, bodies, mirror=True):
    files = truth()
    del files["live"]
    assert sorted(bodies)==sorted(files.values()), [len(b) for b in bodies]
    assemblies = report["lvm_assemblies"]
    assert [a["lv"] for a in assemblies]==["source", "archive"]
    assert len({a["lv_id"] for a in assemblies})==2
    assert assemblies[0]["inventory_digest"]==assemblies[1]["inventory_digest"]
    assert assemblies[0]["group"]==assemblies[1]["group"]
    assert len(report.get("assemblies", []))==int(mirror)
    by_id = {r["candidate_id"]: b for r,b in zip(report["receipts"],bodies,strict=True)}
    found = {}
    for c in report["candidates"]:
        name, = [n for n,b in files.items() if b==by_id[c["id"]]]
        found[name] = c
        assert c["grade"]=="mapped" and c["file"]["status"]=="deleted"
        assert c["file"]["key"]["snapshot"].startswith("jbd2-")
        assert any(x["check"]=="external journal" and x["result"]=="bound" for x in c["evidence"])
        base = (MD if mirror else 0)+START+(SIZE if name=="brief" else 0)
        for part in c["file"]["runs"]:
            if part["state"]=="known_zero":
                assert name=="sparse"
                continue
            assert part["member"]==("wal" if name=="brief" else "data")
        for z in c["content"]:
            if z["state"]=="known_zero":
                assert name=="sparse"
                continue
            assert z["source_id"] in ({"leaf0","leaf1"} if mirror else {"raw"})
            loc = z["offset"]
            run, = [p for p in c["file"]["runs"] if p["offset"]<=loc<p["offset"]+p["length"]]
            assert z["physical"]==base+run["physical"]+loc-run["offset"], (z,run,base)
            assert z["length"]<=run["length"]+run["offset"]-loc
    assert set(found)==set(files)
    return found


def withheld(report, bodies):
    assert not bodies and len(report["candidates"])==3
    for item in report["candidates"]:
        assert item["disposition"]=="withheld"
        assert not item["file"]["key"].get("snapshot")
        assert not item["content"] and item["file"].get("unresolved")


def gaps(exe, data, log, found):
    alpha = found["alpha"]["file"]["runs"][0]["physical"]
    inline = found["brief"]["file"]["runs"][0]["physical"]
    holes = {0:[(START+alpha+91,73)], 1:[(START+SIZE+inline+11,23)]}
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = stack(root,data,log,holes=holes)
        r,b = storage_job(exe,root,spec,ARGS)
        checked = verify(r,b)
        for label, offset, n, leaf in [("alpha",91,73,"leaf1"),("brief",11,23,"leaf0")]:
            assert any(z["offset"]<=offset and z["offset"]+z["length"]>=offset+n and
                       z["source_id"]==leaf for z in checked[label]["content"])
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = stack(root,data,log)
        r,b = storage_job(exe,root,spec,[*ARGS,"--gap",f"{alpha+91}:73"])
        assert sorted(b)==sorted([truth()["brief"],truth()["sparse"]])
        item, = [c for c in r["candidates"] if c["disposition"]=="withheld"]
        assert item["region"]["length"]==len(truth()["alpha"])
        assert sum(z["length"] for z in item["content"] if z["state"]=="missing")==73
    print("complementary mirror holes, logical data grant preserved")


def replay(exe, data, log, old):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = stack(root,data,log)
        r,b = storage_job(exe,root,spec,[*ARGS,"--save-index"])
        verify(r,b)
        key = r["summary"]["index_id"]
        one = json.loads((root/"plan.json").read_text())
        assert "+lvm-siblings/1" in one["algorithm"]
        work,out,doc = root/"work",root/"out",root/"graph.json"
        doc.write_text(json.dumps(spec))
        def plan(*opts):
            p = cli(exe,"plan","--storage",doc,"--work",work,"--output",out,*ARGS,*opts)
            path = root/(p["id"]+".json")
            path.write_text(json.dumps(p))
            return p, ("--plan",path,"--approve",p["id"])
        def query(p):
            return cli(exe,"query","--work",work,"--job",p["id"])
        saved = query(one)
        assert saved["receipts"]==r["receipts"] and saved["candidates"]==r["candidates"]
        second, run = plan("--from-index",key)
        cli(exe,"run",*run)
        same = query(second)
        assert same["summary"]["reused_index"]==key
        for name in ("receipts","candidates","lvm_assemblies","assemblies","attachments"):
            assert r[name]==same[name],name
        for leaf in spec["members"]:
            path = Path(leaf["path"])
            st = path.stat()
            path.chmod(0o600)
            with path.open("r+b") as stream:
                stream.seek(MD+START+SIZE)
                assert stream.read(LOG)==log
                stream.seek(MD+START+SIZE)
                stream.write(old)
            path.chmod(0o400)
            os.utime(path,ns=(st.st_atime_ns,st.st_mtime_ns))
            assert path.stat().st_mtime_ns==st.st_mtime_ns and path.stat().st_size==st.st_size
        for old_plan,args in [(one,("--plan",root/"plan.json","--approve",one["id"])), (second,run)]:
            cli(exe,"resume",*args,fail=True)
            assert query(old_plan)==(saved if old_plan is one else same)
            for receipt in r["receipts"]:
                path = out/("job-"+old_plan["id"])/receipt["file"]
                assert digest(path.read_bytes())==receipt["sha256"]
        rejected, args = plan("--from-index",key)
        assert rejected["id"]!=second["id"]
        cli(exe,"run",*args,fail=True)
        assert not (out/("job-"+rejected["id"])).exists()
        new, args = plan()
        cli(exe,"run",*args)
        after = query(new)
        assert r["lvm_assemblies"]==after["lvm_assemblies"]
        assert not after.get("receipts")
        withheld(after,[])
        assert query(one)==saved
        print("S43 earlier journal only, same identities, size and mtime, old resume and index rejected")


def invalid(exe, data, log):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        work, out, doc = root/"work",root/"out",root/"spec"
        work.mkdir()
        out.mkdir()
        valid = stack(root,data,log,mirror=False)
        for mode in ("alias","alias-id","version","digest","group","alias-slice","partial","backup","hardlink"):
            spec = copy.deepcopy(valid)
            a,b = spec["views"]
            if mode=="alias":
                b["lvm"]["lv"]="source"
            elif mode=="alias-id":
                a["lvm"]["lv_id"]=b["lvm"]["lv_id"]=uuid("LV-source")
            elif mode=="version":
                a["lvm"]["sequence"]=7
                b["lvm"]["sequence"]=8
            elif mode in ("digest","group"):
                a["lvm"].update(vg=uuid("alpha"), digest="0"*64)
                b["lvm"].update(vg=uuid("beta" if mode=="group" else "alpha"), digest="1"*64)
            elif mode=="alias-slice":
                del b["lvm"]
                b["kind"]="slice"
                b["offset"]=START
            elif mode=="partial":
                spec["views"].append(dict(id="span",kind="slice",inputs=["raw"],length=DEV))
                b["inputs"]=["span"]
            elif mode=="backup":
                b["lvm"].update(backup="raw",vg=uuid("alpha"),sequence=7,digest="0"*64)
            elif mode=="hardlink":
                os.link(root/"pv",root/"clone")
                spec["members"].append(dict(id="copy", path=str(root/"clone")))
                b["inputs"]=["copy"]
            doc.write_text(json.dumps(spec))
            cli(exe,"plan","--work",work,"--output",out,"--storage",doc,*ARGS,fail=True)
            assert not list(work.iterdir()) and not list(out.iterdir())
    for mode in ("overlap", "zero", "wrong-length", "wrong-id"):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            work, out, doc = root/"work",root/"out",root/"spec"
            work.mkdir()
            out.mkdir()
            spec = stack(root,data,log,mirror=False,mode=mode)
            if mode=="wrong-length":
                spec["views"][1]["length"]-=PE
            if mode=="wrong-id":
                spec["views"][1]["lvm"]["lv_id"]=uuid("LV-source")
            doc.write_text(json.dumps(spec))
            p = cli(exe,"plan","--work",work,"--output",out,"--storage",doc,*ARGS)
            doc.write_text(json.dumps(p))
            cli(exe,"run","--plan",doc,"--approve",p["id"],fail=True)
            assert not list(out.iterdir()),mode
    print("9 invalid declarations before approval and 4 invalid assemblies after approval")


def stripes(exe, data, log):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        unit,dev = 4096,42*MIB
        g = group(count=2,dev=dev,lvs=[
            volume("source",[stripe(0,SIZE//PE,[("pv0",0),("pv1",0)],unit)]),
            volume("archive",[stripe(0,LOG//PE,[("pv1",SIZE//(2*PE)),("pv0",SIZE//(2*PE))],unit)])])
        members = []
        for i in range(2):
            p = pv(root,"dev"+str(i),i,g,dev=dev)
            members.append(dict(id=p.name,path=str(p)))
            p.chmod(0o600)
            with p.open("r+b") as f:
                f.seek(START)
                for buf,slot in ((data,i),(log,1-i)):
                    for k in range(slot*unit,len(buf),2*unit):
                        f.write(buf[k:k+unit])
            p.chmod(0o400)
        spec = attach(dict(members=members,views=[]),["dev0","dev1"])
        spec["views"][1]["inputs"].reverse()
        r,b = storage_job(exe,root,spec,ARGS)
        assert sorted(b)==sorted(v for k,v in truth().items() if k!="live")
        for c in r["candidates"]:
            for z in c["content"]:
                if z["state"]=="known_zero":
                    continue
                pos = z["offset"]
                run, = [p for p in c["file"]["runs"] if p["offset"]<=pos<p["offset"]+p["length"]]
                q,at = divmod(run["physical"]+pos-run["offset"],unit)
                journal = run["member"]=="wal"
                assert z["source_id"]=="dev"+str(q%2 ^ int(journal))
                assert z["physical"]==START+(SIZE//2 if journal else 0)+(q//2)*unit+at
        print("two PV stripes in opposite directions, logical and raw origins verified")


def snapshot_denial(exe):
    import lvmsnapshot
    import lvmthin
    for thin in (False,True):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            if thin:
                size = 4*PE
                meta = lvmthin.metadata(root,{1:{0:1},3:{0:1}})
                paths = lvmthin.install(root,meta,bytes(64*PE),[("source",1,size,""),("archive",3,size,"")])
                names = ["source","archive"]
            else:
                current,_,_,cow,_ = lvmsnapshot.basecase()
                paths = lvmsnapshot.image(root,current,cow)
                size = len(current)
                names = ["base","prior"]
            spec = attach(dict(members=[dict(id="disk"+str(i),path=str(p)) for i,p in paths.items()],
                               views=[]),["disk0","disk1"])
            for name,view in zip(names,spec["views"],strict=True):
                view.update(lvm=dict(lv=name),length=size)
            work,out,doc = root/"work",root/"out",root/"spec"
            work.mkdir()
            out.mkdir()
            doc.write_text(json.dumps(spec))
            p = cli(exe,"plan","--work",work,"--output",out,"--storage",doc,*ARGS)
            doc.write_text(json.dumps(p))
            result = subprocess.run([exe,"run","--plan",doc,"--approve",p["id"]],capture_output=True,timeout=45)
            assert result.returncode and b"sibling LVM volumes" in result.stderr,result.stderr[-300:]
            assert not list(out.iterdir())
    print("classic snapshot and shared thin blocks denied as sibling volumes")


def main(exe):
    data, log, old = epochs()
    for mirror in (False, True):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            spec = stack(root,data,log,mirror=mirror)
            r, b = storage_job(exe,root,spec,ARGS)
            found = verify(r,b,mirror)
            from blockstack import verify as verify_stack
            verify_stack(exe,"journal-mirror" if mirror else "journal-pv",spec,ARGS,r,json.loads((root/'plan.json').read_text()))
            print("S25b", "mirrored" if mirror else "direct", len(b), sum(map(len,b)))
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = stack(root,data,old)
        r,b = storage_job(exe,root,spec,ARGS)
        withheld(r,b)
        print("prior epoch, no deleted history")
    gaps(exe,data,log,found)
    replay(exe,data,log,old)
    invalid(exe,data,log)
    stripes(exe,data,log)
    snapshot_denial(exe)
    data, log, _ = epochs("remount")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        r,b = storage_job(exe,root,stack(root,data,log,mirror=False),ARGS)
        withheld(r,b)
        assert "missing transaction sequence" in str(r["filesystems"])
        print("remount barrier with no younger inode proof retained")


if __name__ == "__main__":
    if (not __debug__ or os.environ.get("DRE_REMOTE_LAB") != "1" or
            os.environ.get("DRE_PRIVATE_MOUNT") != "1" or os.geteuid() == 0):
        raise SystemExit("Use the designated lab as its unprivileged test user")
    main(Path(sys.argv[1]).resolve())

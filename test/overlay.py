"""Independent merged-tree oracle and raw ext4 layer failures. Lab only."""
from pathlib import Path
import json
import os
import re
import subprocess
import sys
import tempfile

from acceptance import digest
from ext4 import tool
from storage import storage_job


def images(root,profile='normal'):
    recipe = Path(__file__).with_name("create-overlay-image.sh")
    p = root / "disk.img"
    with p.open("xb") as out:
        result = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation",
                                 "private", "/bin/bash", "-s","--",profile],
                                input=recipe.read_bytes(), stdout=out, stderr=subprocess.PIPE,
                                timeout=180)
    if result.returncode:
        raise RuntimeError(result.stderr.decode()[-1000:])
    assert p.stat().st_size == 64 << 20
    p.chmod(0o400)
    return p, result.stderr.decode()


def oracle(lines):
    expected, = [json.loads(s[11:]) for s in lines.splitlines() if s.startswith("DRE-MERGED ")]
    assert len(expected) == 9 and expected["cfg/alias"] == expected["cfg/linked"]
    assert not {"cfg/remove", "mask", "tree/old"} & expected.keys()
    return expected


def merged_job(exe, manifest, members, ports, *extra):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        order = root / "layers.json"
        order.write_text(json.dumps(manifest))
        order.chmod(0o400)
        spec = dict(members=[dict(id="order", path=str(order)), *members],
                    target="order", views=[], attachments=ports)
        return storage_job(exe, root, spec, ["--driver", "overlay", "--include-live", *extra])


def check(r, bodies, expected):
    found = {}
    objects = {c["id"]: c for c in r.get("candidates") or []}
    assert len(objects) == len(r.get("candidates") or [])
    for receipt, data in zip(r.get("receipts") or [], bodies, strict=True):
        x = objects[receipt["candidate_id"]]
        assert x["driver"] == "overlay" and x["file"]["status"] == "live"
        assert x["grade"] == "mapped" and not x["file"].get("unresolved")
        for link in x["file"]["links"]:
            if link["visibility"] != "visible":
                continue
            assert link["proven"] and link["layer"] == x["file"]["metadata_layer"]
            assert link["path"] not in found
            found[link["path"]] = digest(data)
    assert found == expected, (found.keys(), expected.keys(), r["filesystems"])
    return {link["path"]: x for x in objects.values() for link in x["file"]["links"]
            if link["visibility"] == "visible"}


def view(exe, img, *extra, hole=None, absent=False, redirect=False):
    mode = dict(format="dre-overlay/1", mode="trusted", layers=[
        dict(id="rw", member="disk", root="upper"), dict(id="base", member="disk", root="base")])
    if redirect: mode["redirect_dir"]=True
    member = dict(id="backing", path=str(img), role="ext4")
    if hole is not None:
        member["gaps"] = [dict(offset=hole, length=1)]
    members = [member]
    ports = [dict(id="disk", view="backing", role="ext4")]
    if absent:
        mode["layers"][0]["member"] = "other"
        members.append(dict(id="gone", missing_bytes=64 << 20, role="ext4"))
        ports.append(dict(id="other", view="gone", role="ext4"))
    return merged_job(exe, mode, members, ports, *extra)


def verify(exe, p, lines):
    expected = oracle(lines)
    subprocess.run(["go", "test", "-race", "-count=1", "./internal/fs/ext4"],
                   env=dict(os.environ, DRE_OVERLAY_FIXTURE=str(p)), check=True, timeout=90)
    r, bodies = view(exe, p)
    paths = check(r, bodies, expected)
    assert len(bodies) == 8
    assert paths["cfg/alias"]["id"] == paths["cfg/linked"]["id"]
    attr = paths["cfg/mode"]
    assert attr["file"]["metadata_layer"] == "rw" and attr["file"]["data_layer"] == "base"
    assert attr["readable"] == 32771
    assert paths["cfg/replace"]["file"]["data_layer"] == "rw"
    assert all(piece["source_id"] == "backing" for piece in attr["content"])
    hidden = {link["path"] for x in r["candidates"] for link in x["file"]["links"]
              if link["visibility"] == "hidden"}
    assert hidden == {"tree/old", "cfg/replace", "cfg/mode", "cfg/remove", "mask"}, hidden
    assert all(x["disposition"] == "withheld" for x in r["candidates"]
               if x["file"].get("unresolved"))
    for name in ("cfg", "tree"):
        check(*view(exe, p, "--directory", name),
              {k: v for k, v in expected.items() if k.startswith(name+"/")})
    # One unreadable byte in an external xattr block invalidates the upper
    # inventory. That is different from an empty writable layer.
    stat = tool("debugfs", "-R", "stat /upper/cfg/mode", p)
    at = int(re.search(rb"File ACL:\s+(\d+)", stat)[1])
    assert at > 0
    for opts in [dict(hole=at*4096+60), dict(absent=True)]:
        bad, outputs = view(exe, p, "--allow-partial", **opts)
        assert not outputs and bad["filesystems"][0]["status"] == "partial"
        assert bad.get("candidates") and all(c["disposition"] == "withheld" for c in bad["candidates"])
    # Rewrite an isolated copy, preserving the same name and size but
    # changing the backing inode generation with a valid inode checksum.
    altered = p.with_name("reused.img")
    altered.write_bytes(p.read_bytes())
    oldgen = int(re.search(rb"Generation:\s+(\d+)", tool("debugfs", "-R", "stat /base/cfg/mode", p))[1])
    tool("debugfs", "-w", "-R", "sif /base/cfg/mode generation "+str(oldgen ^ 1), altered)
    current = tool("debugfs", "-R", "stat /base/cfg/mode", altered)
    assert int(re.search(rb"Generation:\s+(\d+)", current)[1]) == oldgen ^ 1
    filtered = {k:v for k,v in expected.items() if k != "cfg/mode"}
    changed, items = view(exe, altered, "--allow-partial")
    check(changed, items, filtered)
    assert len(items) == 7
    print("OverlayFS ext4 passed kernel vs offline 9 names, 8 files, 5 hidden, "
          "metacopy 32771, stale origin, opaque, whiteout and missing layer", flush=True)


def redirects(exe,p,lines):
    expected, = [json.loads(s[11:]) for s in lines.splitlines() if s.startswith("DRE-MERGED ")]
    assert len(expected)==17 and expected["keep-alias"]==expected["same/renamed/plain"]
    attrs = {x.split()[1]:json.loads(x.split(" ",2)[2]) for x in lines.splitlines() if x.startswith("DRE-MOVE ")}
    assert len(attrs)==2
    for name,value in {"same/renamed":b"first","dst/received":b"/src/files"}.items():
        assert bytes.fromhex(attrs[name]["trusted.overlay.redirect"])==value
        assert len(bytes.fromhex(attrs[name]["trusted.overlay.origin"]))==29
    original=digest(p.read_bytes())
    r,b=view(exe,p,redirect=True)
    paths=check(r,b,expected)
    assert len(b)==15 and sum(map(len,b))==50884
    assert paths["same/renamed/plain"]["id"]==paths["keep-alias"]["id"]
    meta=paths["same/renamed/nested/meta"]["file"]
    assert meta["metadata_layer"]=="rw" and meta["data_layer"]=="base"
    assert paths["same/renamed/nested/replace"]["file"]["data_layer"]=="rw"
    assert paths["dst/received/added"]["file"]["data_layer"]=="rw"
    for k in ("same/renamed/plain","same/renamed/nested/meta","dst/received/deep/item","dst/received/under"):
        link,=[x for x in paths[k]["file"]["links"] if x["path"]==k]
        assert "verified directory redirect" in link["reason"]
    hidden={l["path"] for x in r["candidates"] for l in x["file"]["links"] if l["visibility"]=="hidden"}
    assert {"same/first/plain","src/files/deep/item","same/renamed/nested/drop"}<=hidden
    for parent in ("same/first","src/files","same/renamed","dst/received"):
        _,bodies=view(exe,p,"--directory",parent,redirect=True)
        assert sorted(digest(x) for x in bodies)==sorted(v for k,v in expected.items() if k.startswith(parent+"/"))
    for opts in ({},{"absent":True,"redirect":True},{"hole":1024,"redirect":True}):
        failed,bodies=view(exe,p,"--allow-partial",**opts)
        assert not bodies and failed["filesystems"][0]["status"]=="partial"
    # Directory data block checksums also cover inode generation.
    # Modifying just that inode makes the lower inventory unreadable.
    damaged=p.with_name("bad-directory.img")
    damaged.write_bytes(p.read_bytes())
    oldgen=int(re.search(rb"Generation:\s+(\d+)",tool("debugfs","-R","stat /base/same/first",p))[1])
    tool("debugfs","-w","-R","sif /base/same/first generation "+str(oldgen^1),damaged)
    damaged.chmod(0o400)
    err=subprocess.run(["e2fsck","-fn",damaged],capture_output=True,timeout=40,env=dict(os.environ,LC_ALL="C"))
    assert err.returncode==4 and b"checksum" in err.stdout.lower(),(err.returncode,err.stdout[-600:])
    incomplete,safe=view(exe,damaged,"--allow-partial",redirect=True)
    assert incomplete["filesystems"][0]["status"]=="partial"
    check(incomplete,safe,{k:expected[k] for k in ("cfg/new","cfg/replace","dst/received/added",
                                                "same/renamed/nested/replace","tree/new")})
    # Change a single upper origin handle. Independent e2fsck must
    # accept the resulting volume before treating this as an identity test.
    for name,omit in [("same/renamed",{"same/renamed/plain","same/renamed/nested/meta"}),
                      ("dst/received",{"dst/received/deep/item","dst/received/under"})]:
        altered=p.with_name("stale-"+name.split("/")[0]+".img")
        altered.write_bytes(p.read_bytes())
        target="/upper/"+name
        old=bytearray.fromhex(attrs[name]["trusted.overlay.origin"])
        old[-1]^=1
        mark=altered.with_suffix(".mark")
        mark.write_bytes(old)
        tool("debugfs","-w","-R",f"ea_set -f {mark} {target} trusted.overlay.origin",altered)
        altered.chmod(0o400)
        readback=altered.with_suffix(".back")
        tool("debugfs","-R",f"ea_get -f {readback} {target} trusted.overlay.origin",altered)
        assert readback.read_bytes()==old
        tool("e2fsck","-fn",altered)
        failed,bodies=view(exe,altered,"--allow-partial",redirect=True)
        check(failed,bodies,{k:v for k,v in expected.items() if k not in omit})
        assert failed["filesystems"][0]["status"]=="partial"
        assert "unverified lower" in str(failed["filesystems"])
        print("OV02 stale",name,"retained",len(bodies),"objects and",len(expected)-len(omit),"names",flush=True)
    if os.getenv("DRE_RESTART_TEST"):
        replay_redirects(exe,p,b)
    assert digest(p.read_bytes())==original
    print("OV02 kernel 17 names, 15 objects, 50884 bytes, same-parent, cross-parent, lower alias, metacopy and filters",flush=True)


def replay_redirects(exe,p,expected):
    from restart import Job, compare
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        order=root/"order"
        manifest=dict(format="dre-overlay/1",mode="trusted",redirect_dir=True,layers=[
            dict(id="rw",member="disk",root="upper"),dict(id="base",member="disk",root="base")])
        order.write_text(json.dumps(manifest))
        order.chmod(0o400)
        spec=dict(members=[dict(id="order",path=str(order)),dict(id="backing",path=str(p),role="ext4")],
                  target="order",attachments=[dict(id="disk",view="backing",role="ext4")])
        ref=None
        for phase in ("run","probe","filesystem-batch","validated","published","index-ready"):
            j=Job(exe,worker,root/phase,spec,("--driver","overlay","--include-live"))
            plan=j.plan("--save-index")
            if phase=="run":
                j.call("run",plan)
            else:
                j.stop(plan,phase)
                j.call("resume",plan)
            r=j.report(plan)
            assert sorted(j.files(plan,r))==sorted(expected)
            if ref is None:
                ref=r
            compare(r,ref)
        key=r["summary"]["index_id"]
        old="same/first"
        plan=j.plan("--from-index",key,"--directory",old)
        j.call("run",plan)
        assert not j.files(plan,j.report(plan))
        info=order.stat()
        order.chmod(0o600)
        # Same length and mtime, different rule. The cached view cannot
        # authorize an export after mount semantics changed.
        changed=json.dumps(manifest).replace('"redirect_dir": true','"redirect_dir":false')
        assert len(changed)==info.st_size
        order.write_text(changed)
        order.chmod(0o400)
        os.utime(order,ns=(info.st_atime_ns,info.st_mtime_ns))
        plan=j.plan("--from-index",key)
        j.call("run",plan,fail=True)
        assert not j.output(plan).exists()
        print("OV02 five exits, hidden source filter and equal-size rule change rejected",flush=True)


def user_order(mode="user"):
    return dict(format="dre-overlay/1", mode=mode, layers=[
        dict(id=root, member="disk", root=root) for root in ("upper", "middle", "base")])


def user_view(exe, p, *opts, mode="user"):
    return merged_job(exe, user_order(mode),
                      [dict(id="backing", path=str(p), role="ext4")],
                      [dict(id="disk", view="backing", role="ext4")], *opts)


def check_user(r, bodies, expected, marker):
    paths = check(r, bodies, expected)
    fs, = r["filesystems"]
    assert fs["status"] == ("partial" if marker else "completed")
    if marker:
        issue, = fs["issues"]
        assert issue["check"] == "user.overlay.metacopy" and issue["result"] == "withheld"
    assert len(paths) == 15 and len(bodies) == 14 and sum(map(len, bodies)) == 32868
    assert paths["cfg/alias"]["id"] == paths["cfg/linked"]["id"]
    # chmod copied the content to the upper layer. An empty file alongside
    # the xattr whiteout is visible. The marker is not a deliverable file.
    for name, source in (("cfg/mode", "upper"), ("layers/covered", "upper"),
                         ("layers/empty", "middle"), ("layers/shared", "middle"),
                         ("below/only", "middle"), ("layers/base", "base")):
        obj = paths[name]["file"]
        assert obj["metadata_layer"] == obj["data_layer"] == source
    assert paths["layers/empty"]["file"]["size"] == 0
    hidden = set()
    for item in r["candidates"]:
        meta = item["file"]["metadata_layer"]
        for link in item["file"]["links"]:
            if link["visibility"] == "hidden":
                hidden.add((meta, link["path"]))
    want = {("middle", p) for p in ("cfg/second", "layers/covered")}
    want.update(("base", p) for p in ("below/old", "cfg/mode", "cfg/remove", "cfg/replace",
                 "cfg/second", "layers/covered", "layers/drop", "layers/shared", "mask", "tree/old"))
    if marker:
        want.add(("base", "probe"))
    assert hidden == want and r["summary"]["withheld"] == (14 if marker else 12)
    probes = [c for c in r["candidates"] if any(l["path"] == "probe" for l in c["file"]["links"])]
    assert len(probes) == (2 if marker else 0)
    for item in probes:
        info = item["file"]
        assert item["disposition"] == "withheld" and info["unresolved"] and not info.get("data_layer")
        assert info["links"][0]["visibility"] == ("unknown" if info["metadata_layer"] == "upper" else "hidden")
        assert not info["links"][0]["proven"] and not item.get("readable")
    assert not {b"lower", b"upper"} & set(bodies)
    return probes


def user_restart(exe, p, expected):
    from restart import Job, snapshot
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve()
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        order = root/"order"
        order.write_text(json.dumps(user_order()))
        order.chmod(0o400)
        spec = dict(members=[dict(id="order", path=str(order)), dict(id="backing", path=str(p), role="ext4")],
                    target="order", attachments=[dict(id="disk", view="backing", role="ext4")])
        args = ("--driver", "overlay", "--include-live")
        j = Job(exe, worker, root/"fresh", spec, args)
        plan = j.plan("--save-index")
        j.stop(plan, "filesystem-batch")
        j.call("resume", plan)
        r = j.report(plan)
        current = r["filesystems"][0]["driver"]["version"]
        probes = check_user(r, j.files(plan, r), expected, True)
        index_id = r["summary"]["index_id"]
        for candidate in probes:
            task = j.plan("--from-index", index_id, "--candidate", candidate["id"], "--allow-partial")
            j.call("run", task)
            assert not j.files(task, j.report(task))
        task = j.plan("--from-index", index_id, "--directory", "layers")
        j.call("run", task)
        again = j.report(task)
        check(again, j.files(task, again), {k: v for k, v in expected.items() if k.startswith("layers/")})
        old = os.getenv("DRE_BEFORE_USERXATTR")
        if not old:
            return
        # Demonstrate the historical behaviour only with our private 5-byte
        # test strings. A prior list and its seal must not authorize output.
        prev = Job(old, worker, root/"prior", spec, args)
        before = prev.plan("--list-only", "--save-index")
        prev.call("run", before)
        legacy = prev.report(before)
        previous = legacy["filesystems"][0]["driver"]["version"]
        assert (previous, current) == ("3", "5")
        leaked, = [c for c in legacy["candidates"] if c["file"].get("data_layer") == "base"
                   and any(l["path"] == "probe" and l["visibility"] == "visible" for l in c["file"]["links"])]
        key = legacy["summary"]["index_id"]
        task = prev.plan("--from-index", key, "--candidate", leaked["id"])
        prev.call("run", task)
        assert prev.files(task, prev.report(task)) == [b"lower"]
        prev.exe = exe
        original = snapshot(prev.out)
        prev.call("resume", before, fail=True)
        rejected = prev.plan("--from-index", key, "--candidate", leaked["id"])
        assert rejected["id"] != task["id"]
        prev.call("run", rejected, fail=True)
        assert not prev.output(rejected).exists() and snapshot(prev.out) == original
        print(f"OV03 overlay/{previous} selected the 5-byte lower payload, old plan and index refused by overlay/{current}", flush=True)


def repeat_user_meta(n):
    """Check root lookup stability independently of DRE on fresh filesystems."""
    assert 1<=n<=256
    counts={}
    reference=None
    for _ in range(n):
        with tempfile.TemporaryDirectory() as tmp:
            _,lines=images(Path(tmp).resolve(),"user-meta")
            mode,=[s for s in lines.splitlines() if s.startswith("DRE-ROOT ")]
            assert mode in ("DRE-ROOT user-meta direct 15","DRE-ROOT user-meta both 15")
            assert "DRE-USER-META error 1\n" in lines
            items,=[json.loads(s[11:]) for s in lines.splitlines() if s.startswith("DRE-MERGED ")]
            assert len(items)==15 and "probe" not in items
            if reference is None:
                reference=items
            assert reference==items
            counts[mode]=counts.get(mode,0)+1
    print("OV03 repeated kernel references",n,counts,flush=True)


def userxattr(exe, marker):
    with tempfile.TemporaryDirectory() as tmp:
        p, lines = images(Path(tmp).resolve(), "user-meta" if marker else "user")
        original = digest(p.read_bytes())
        expected, = [json.loads(s[11:]) for s in lines.splitlines() if s.startswith("DRE-MERGED ")]
        if marker:
            assert "DRE-USER-META error 1\n" in lines and "probe" not in expected
            mode,=[s for s in lines.splitlines() if s.startswith("DRE-ROOT ")]
            assert mode in ("DRE-ROOT user-meta direct 15","DRE-ROOT user-meta both 15"),mode
            assert len(expected)==15
        assert "user.overlay.opaque" in lines and "trusted.overlay." not in lines
        for flags in ((), ("--allow-partial",)):
            r, data = user_view(exe, p, *flags)
            check_user(r, data, expected, marker)
        wrong, data = user_view(exe, p, "--allow-partial", mode="trusted")
        assert not data and wrong["filesystems"][0]["status"] == "partial"
        if marker and os.getenv("DRE_RESTART_TEST"):
            user_restart(exe, p, expected)
        assert digest(p.read_bytes()) == original
        print("OV03 userxattr 3 layers, 15 paths, 14 delivered, 32868 bytes, ambiguous marker", marker, flush=True)


if __name__ == "__main__":
    if (os.getuid() == 0 or os.environ.get("DRE_REMOTE_LAB") != "1" or
            os.environ.get("DRE_PRIVATE_MOUNT") != "1"):
        raise SystemExit("Requires non-root remote private mount lab")
    with tempfile.TemporaryDirectory() as tmp:
        verify(sys.argv[1], *images(Path(tmp).resolve()))
    with tempfile.TemporaryDirectory() as tmp:
        redirects(sys.argv[1],*images(Path(tmp).resolve(),"redirect"))
    userxattr(sys.argv[1], False)
    userxattr(sys.argv[1], True)
    if repeats:=os.environ.get("DRE_OVERLAY_USER_REPEATS"):
        repeat_user_meta(int(repeats))

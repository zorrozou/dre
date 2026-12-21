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


if __name__ == "__main__":
    if (os.getuid() == 0 or os.environ.get("DRE_REMOTE_LAB") != "1" or
            os.environ.get("DRE_PRIVATE_MOUNT") != "1"):
        raise SystemExit("Requires non-root remote private mount lab")
    with tempfile.TemporaryDirectory() as tmp:
        verify(sys.argv[1], *images(Path(tmp).resolve()))
    with tempfile.TemporaryDirectory() as tmp:
        redirects(sys.argv[1],*images(Path(tmp).resolve(),"redirect"))

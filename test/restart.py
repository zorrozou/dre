"""Actual process exits on a private thin snapshot. Run only on the remote lab."""
import copy
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

from acceptance import cli, digest
from lvm import PE, M, START, change
from lvmbranch import branches, pool
from lvmthin import metadata, install, expected
from lvmread import graph


def snapshot(root):
    result = {}
    for f in root.rglob("*"):
        assert not f.is_symlink()
        if f.is_file():
            st = f.stat()
            result[str(f.relative_to(root))] = (st.st_ino, st.st_nlink, st.st_mode, digest(f.read_bytes()))
    return result


class Job:
    def __init__(self, exe, worker, root, spec, args=("--driver", "ext4", "--include-live")):
        self.exe, self.worker = exe, worker
        self.root, self.work, self.out = root, root/"work", root/"out"
        self.spec = root/"storage.json"
        self.args = args
        self.work.mkdir(parents=True)
        self.out.mkdir()
        self.spec.write_text(json.dumps(spec))

    def plan(self, *opts):
        target = [] if "--list-only" in opts or "--report-only" in opts else ["--output", self.out]
        p = cli(self.exe, "plan", "--storage", self.spec, "--work", self.work, *target, *self.args, *opts)
        path = self.root/(p["id"]+".json")
        path.write_text(json.dumps(p))
        return p

    def call(self, command, p, fail=False):
        return cli(self.exe, command, "--plan", self.root/(p["id"]+".json"), "--approve", p["id"], fail=fail)

    def report(self, p):
        return cli(self.exe, "query", "--work", self.work, "--job", p["id"])

    def output(self, p):
        return self.out/("job-"+p["id"])

    def stop(self, p, stage, second=False, *, after_empty=False):
        env = dict(os.environ, DRE_VIEW_CHILD="1", DRE_VIEW_PLAN=json.dumps(p), DRE_VIEW_APPROVE=p["id"],
                   DRE_VIEW_STAGE=stage, DRE_VIEW_SECOND=str(int(second)))
        proc = subprocess.run([self.worker, "-test.run=^TestStopAtViewTransition$"],
                              env=env, capture_output=True, timeout=60)
        assert proc.returncode == 73, (stage, proc.returncode, proc.stdout[-500:], proc.stderr[-500:])
        before = self.report(p)
        if stage in ("published", "intent", "writing", "reserved") and not second:
            if after_empty and stage=="writing":
                # A zero-byte file has no payload write. Its publication
                # precedes the first write event for a subsequent file.
                entry, = before["receipts"]
                assert entry["logical"]["length"]==0 and entry["sha256"]==digest(b"") and entry["verified"]
            else:
                assert not before.get("receipts"),(stage,before.get("receipts"))
        if stage in ("listing-batch", "index-ready", "index-loaded"):
            assert not before["summary"].get("index_id")
        if stage == "published":
            assert snapshot(self.output(p))
        return before

    def files(self, p, r):
        output = self.output(p)
        items = r.get("receipts") or []
        assert len(items) == r["summary"]["delivered"]
        assert sorted(a["file"] for a in items) == sorted(snapshot(output))
        data = []
        for a in items:
            b = (output/a["file"]).read_bytes()
            assert a["verified"] and digest(b) == a["sha256"] and len(b) == a["logical"]["length"]
            data.append(b)
        assert sum(map(len, data)) == r["summary"]["written"]
        return data

    def preserve(self, p):
        work = snapshot(self.work/("job-"+p["id"]))
        assert "state.json" in work
        return self.report(p), work, snapshot(self.output(p))


def compare(r, ref):
    for k in ("candidates", "receipts", "coverage", "filesystems", "lvm_assemblies", "assemblies", "attachments"):
        assert r.get(k) == ref.get(k), k
    for k in ("status", "unscanned", "written", "delivered", "candidates", "withheld", "gaps"):
        assert r["summary"].get(k) == ref["summary"].get(k), k


def verify_indexed_files(exe,image,driver,expected,name):
    """Compare independent runs and each job's own reopened index seal."""
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    spec=dict(members=[dict(id="m",path=str(image.resolve()))],target="m")
    ref=None
    with tempfile.TemporaryDirectory() as tmp:
        for stage in ("run","probe","filesystem-batch","validated","published","index-ready"):
            j=Job(exe,worker,Path(tmp)/stage,spec,("--driver",driver,"--include-live"))
            p=j.plan("--save-index")
            if stage=="run":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r=j.report(p)
            assert sorted(j.files(p,r))==sorted(expected.values())
            if ref is None:
                ref=r
            compare(r,ref)
            key=r["summary"]["index_id"]
            assert key.startswith(p["id"]+".") and len(key)==129
            j.call("resume",p)
            again=j.report(p)
            assert again["summary"]["index_id"]==key
            compare(again,ref)
        desired=expected[name]
        which,=[x["id"] for x in ref["candidates"]
                if any(link["path"]==name for link in x["file"]["links"])]
        p=j.plan("--from-index",key,"--candidate",which,"--match-sha256",digest(desired))
        j.call("run",p)
        assert j.files(p,j.report(p))==[desired]
        print(driver,"5 process exits, stable index and targeted delivery",flush=True)


def run(job, data, *opts):
    p = job.plan(*opts)
    job.call("run", p)
    r = job.report(p)
    assert r["summary"]["status"] == "completed"
    assert job.files(p, r) == data
    return p, r


def stable(make, old):
    cases = [
        ("save", ["--save-index"], [old], ("created", "probe", "filesystem-batch", "validated", "reserved",
                                          "writing", "intent", "published", "receipt", "index-ready", "done")),
        ("list", ["--list-only", "--save-index"], [], ("listing-batch", "index-ready", "done")),
        ("reuse", [], [old], ("index-loaded", "published")),
    ]
    count = 0
    for mode, opts, data, stages in cases:
        def prepare(label):
            job = make(mode+"-"+label)
            if mode == "reuse":
                _, r = run(job, [old], "--save-index")
                return job, ["--from-index", r["summary"]["index_id"]]
            return job, opts

        control, args = prepare("baseline")
        _, ref = run(control, data, *args)
        for stage in stages:
            job, params = prepare(stage)
            p = job.plan(*params)
            before = job.stop(p, stage)
            if stage == "done":
                compare(before, ref)
            for _ in range(2):
                job.call("resume", p)
                r = job.report(p)
                compare(r, ref)
                if mode == "reuse":
                    assert r["summary"]["reused_index"] == params[1]
                else:
                    assert r["summary"]["index_id"].startswith(p["id"]+".")
                assert job.files(p, r) == data
            count += 1
        print("S43", mode, len(stages), "process exits, each resumed twice", flush=True)
    assert count == 16


def fixture(root):
    images, lost, relative, old, new = branches(root)
    table, raw = pool(images, {1: [lost]})
    oldblock = table[2][lost]
    spare = len(raw)//PE
    raw += raw[oldblock*PE:(oldblock+1)*PE]
    moved, replaced = copy.deepcopy(table), copy.deepcopy(table)
    moved[2][lost] = spare
    replaced[2] = dict(table[3])
    metas, offsets = [], []
    for j, (mapping, image) in enumerate(zip([table, moved, replaced], [images[1], images[1], images[2]])):
        folder = root/("tree-"+str(j))
        folder.mkdir()
        assert expected(mapping[2], raw, len(image)) == (image, 0)
        metas.append(metadata(folder, mapping, len(raw)//PE))
        offsets.append(START+mapping[2][lost]*PE)
    assert len(set(offsets)) == len(set(metas)) == 3
    names = ["home", "prior", "next", "retained"]
    vols = [(name, d, len(images[0]), '    origin = "home"' if d > 1 else "") for d, name in enumerate(names, 1)]
    paths = install(root, metas[0], raw, vols, dev=40*M)
    return paths, metas, offsets, relative, [old, old, new]


def inspect(r, relative, expect):
    a, = r["lvm_assemblies"]
    f, = r["candidates"]
    key, thin = f["file"]["key"], a["thin"]
    assert f["storage_version"] == key["storage_version"] == a["storage_version"]
    assert thin["transaction_id"] == 7 and thin["device_id"] == 2
    assert any(link["path"] == "docs/report" for link in f["file"]["links"])
    hit, = [x for x in f["content"] if x["offset"] <= relative < x["offset"]+x["length"]]
    assert hit["source_id"] == "disk1" and hit["physical"]+relative-hit["offset"] == expect
    return (key["object"], key["volume"], a["lv_id"], a["group"]), (f["id"], f["storage_version"], thin["metadata_digest"])


def encoded(obj):
    # Exact JSON for these controlled fixtures. Check against both original
    # digests before constructing deliberately inconsistent test records.
    return (json.dumps(obj, separators=(",", ":"), ensure_ascii=False)
            .replace("<", r"\u003c").replace(">", r"\u003e").replace("&", r"\u0026").encode())


def seal(state):
    inventory = copy.deepcopy(state["report"])
    inventory["summary"] = dict(job_id="", status="", scanned=0, unscanned=0,
                                read_bytes=0, candidates=0, delivered=0, written=0, withheld=0)
    obj = dict(Version="dre/index/1", Plan=state["plan"],
               Fingerprint=state["source_digest"], Inventory=inventory)
    return state["plan"]["id"]+"."+digest(encoded(obj))


def isolate(job, previous, buf):
    # Inject only a previous thin metadata digest into this disposable job.
    # Current input files, plan, candidate keys and logical bytes stay fixed.
    p, current = run(job, [buf], "--save-index")
    file = job.work/("job-"+p["id"])/"state.json"
    original = file.read_bytes()
    wrapper = json.loads(original)
    state = wrapper["body"]
    assert digest(encoded(state)) == wrapper["digest"]
    assert seal(state) == current["summary"]["index_id"]
    prior = previous["lvm_assemblies"][0]["thin"]["metadata_digest"]
    assembly = state["report"]["lvm_assemblies"][0]
    thin = assembly["thin"]

    def version():
        return digest(encoded(dict(VG=assembly["group"]["id"], LV=assembly["lv_id"],
                                   Digest=assembly["group"]["digest"], Snapshot=None, Thin=thin)))

    assert thin["metadata_digest"] != prior
    assert version() == assembly["storage_version"]
    thin["metadata_digest"] = prior
    for consistent in (False, True):
        if consistent:
            # The first record is already invalid offline. Bind the changed
            # thin proof to its matching version for the independent reopen.
            assembly["storage_version"] = version()
        bad = seal(state)
        state["report"]["summary"]["index_id"] = bad
        wrapper["digest"] = digest(encoded(state))
        file.write_bytes(encoded(wrapper))
        stored = snapshot(file.parent), snapshot(job.output(p))
        denied = job.plan("--from-index", bad)
        if consistent:
            assert job.report(p)["lvm_assemblies"] == [assembly]
        for action, plan, reason in (
            ("query", p, "invalid job record"),
            ("resume", p, "source or plan changed"),
            ("run", denied, "source image, missing ranges or selected layout changed"),
        ):
            if action == "query":
                if consistent:
                    continue
                args = ["--work", job.work, "--job", p["id"]]
            else:
                args = ["--plan", job.root/(plan["id"]+".json"), "--approve", plan["id"]]
            if not consistent:
                reason = "invalid job record"
            proc = subprocess.run([job.exe, action, *args], capture_output=True, timeout=60)
            assert proc.returncode and reason.encode() in proc.stderr, (consistent, action, proc.stderr[-500:])
            assert not job.output(denied).exists()
            assert (snapshot(file.parent), snapshot(job.output(p))) == stored
    file.write_bytes(original)
    job.call("resume", p)
    compare(job.report(p), current)
    _, reused = run(job, [buf], "--from-index", current["summary"]["index_id"])
    compare(reused, current)
    print("S43 unchanged source and plan, stale thin digest rejected offline, rebound history rejected on reopen")


def remap(make, paths, metas, offsets, relative, data):
    job = make("archives")
    past = []
    identities, versions = [], []
    for j, buf in enumerate(data):
        if j:
            st = paths[0].stat()
            change(paths[0], START, metas[j])
            os.utime(paths[0], ns=(st.st_atime_ns, st.st_mtime_ns))
            now = paths[0].stat()
            for attr in ("st_ino", "st_size", "st_mtime_ns", "st_mode"):
                assert getattr(st, attr) == getattr(now, attr)
            assert now.st_ctime_ns != st.st_ctime_ns
        source = [digest(f.read_bytes()) for f in paths.values()]
        if j:
            for trial, p, snapshot_before in past:
                trial.call("resume", p, fail=True)
                assert trial.preserve(p) == snapshot_before
            for key in indexes:
                denied = job.plan("--from-index", key)
                job.call("run", denied, fail=True)
                assert not job.output(denied).exists()
            for trial, p, snapshot_before in past:
                assert trial.preserve(p) == snapshot_before
        if j:
            isolate(make("isolated-"+str(j)), r, buf)
        p, r = run(job, [buf], "--save-index")
        pl, listing = run(job, [], "--list-only", "--save-index")
        indexes = [report["summary"]["index_id"] for report in (r, listing)]
        _, control = run(make("direct-"+str(j)), [buf])
        compare(r, control)
        fixed, varying = inspect(r, relative, offsets[j])
        identities.append(fixed)
        versions.append(varying)
        past.extend((job, task, job.preserve(task)) for task in (p, pl))
        for key in indexes:
            task, replay = run(job, [buf], "--from-index", key)
            compare(replay, r)
            assert replay["summary"]["reused_index"] == key
            past.append((job, task, job.preserve(task)))
        if j < 2:
            stages = ("filesystem-batch", "writing", "published", "index-ready", "listing-batch", "index-loaded")
            for stage in stages:
                trial = make("stop-"+str(j)+"-"+stage)
                opts = ["--save-index"]
                if stage == "listing-batch":
                    opts.append("--list-only")
                if stage == "index-loaded":
                    _, saved = run(trial, [buf], "--save-index")
                    opts = ["--from-index", saved["summary"]["index_id"]]
                p = trial.plan(*opts)
                trial.stop(p, stage)
                past.append((trial, p, trial.preserve(p)))
        assert source == [digest(f.read_bytes()) for f in paths.values()]
        print("S43 view", j, "physical", offsets[j], "length", len(buf), "sha256", digest(buf), flush=True)
    assert all(i == identities[0] for i in identities)
    assert all(len(set(field)) == 3 for field in zip(*versions))
    print("S43 stale resume 10+20, stale indexes 2+2 rejected, old reports, checkpoints and files preserved")


if __name__ == "__main__":
    assert os.environ.get("DRE_REMOTE_LAB") == "1" and os.getuid() != 0
    exe, worker = map(Path, sys.argv[1:])
    with tempfile.TemporaryDirectory() as name:
        root = Path(name)
        paths, metas, offsets, relative, data = fixture(root)
        spec = graph(paths, "prior")
        def make(label):
            return Job(exe, worker, root/label, spec)
        stable(make, data[0])
        remap(make, paths, metas, offsets, relative, data)

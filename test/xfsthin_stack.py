"""IT03c, IT03e and IT03f. XFS snapshots over MD with three retirement schedules."""
import argparse
from contextlib import contextmanager
import gzip
import json
import os
from hashlib import sha256, shake_256
from pathlib import Path
from tempfile import TemporaryDirectory, mkdtemp

from classic_scope import NAMES
from ext4 import kernel_image
from fsranges import fingerprint
from lvm import M, PE
from mdten import compare
from parity import encode
from restart import Job, compare as same_report
from stack import signature
from stack_support import inputs, placement
from thin_scope import observed
from thin_stack import address, check_part, coverage, restrict, write_pool
from trace_reads import IncompleteTrace, complete_copy, trace
from xfsdevices import require_lab


OPTIONS = ("--include-live", "--allow-partial", "--join-fragments", "--jobs", "4")
LENGTH = 384*M
UNIT = 2*PE
SHARED = shake_256(b"shared").digest(3*UNIT)


def body(name):
    return shake_256(name.encode()).digest(2*PE+6117)


def fixture(*, held=False,empty=False):
    assert not empty or held
    refs = {}
    raw = kernel_image("xfs-timeline-empty" if empty else "xfs-timeline-held" if held else "xfs-timeline", refs)
    assert len(raw) == 3*LENGTH
    assert refs["prior-report"] == refs["later-report"]
    order = ("prior", "later", "base")
    views = {name: raw[i*LENGTH:(i+1)*LENGTH] for i, name in enumerate(order)}
    return views, refs


def save_timeline(directory, tag, views, refs):
    """Preserve unmounted synthetic images only, never arbitrary plan inputs."""
    require_lab()
    assert directory.is_absolute() and directory.is_dir() and not directory.is_symlink()
    assert directory.stat().st_uid==os.geteuid() and directory.stat().st_mode&0o077==0
    assert tag.isascii() and tag.isalnum()
    assert set(views)==({"controls"} if tag=="XF03m" else {"prior","later","base"})
    assert all(isinstance(v,bytes) and len(v)==LENGTH for v in views.values())
    assert all(isinstance(k,str) and type(v) is int for k,v in refs.items())
    target=Path(mkdtemp(dir=directory,prefix=tag+"-"))
    for name,raw in views.items():
        with gzip.open(target/(name+".img.gz"),"xb",compresslevel=1) as stream:
            stream.write(raw)
        print("XFS saved timeline",tag,name,sha256(raw).hexdigest(),flush=True)
    with (target/"refs.json").open("x") as stream:
        json.dump(refs,stream,sort_keys=True)
    return target


@contextmanager
def timeline(tag,*,held=False,empty=False):
    require_lab()
    views,refs=fixture(held=held,empty=empty)
    try:
        yield views,refs
    except Exception as exc:
        if directory:=os.environ.get("DRE_XFS_EVIDENCE"):
            try:
                save_timeline(Path(directory),tag,views,refs)
            except Exception as failure:
                exc.add_note("Failed to retain synthetic timeline: "+str(failure))
        raise


def geometry(views, refs, name):
    image = views[name]
    report, shared, retained = (str(refs[k]) for k in (name+"-report", "prior-shared", "prior-retained"))
    pos = image.index(body(name))
    first = image.index(SHARED)
    assert len({report, shared, retained}) == 3
    assert pos % 4096 == first % 4096 == 0
    links = {"project/report"}
    if name != "base":
        links.update(("project/copy", "project/alias"))
    if name == "later":
        links.add("project/renamed")
    truth = {
        report: (pos, body(name), name == "later", links),
        shared: (first, SHARED, name != "prior", {"project/shared"}),
        retained: (first+UNIT, SHARED[UNIT:2*UNIT], False, {"project/retained"}),
    }
    return truth, report, shared, retained


def base_case(exe, root, image, losses):
    path = root/"flat"
    if not path.exists():
        path.write_bytes(image)
        path.chmod(0o400)
    gaps = [dict(offset=a, length=b-a) for a, b in losses]
    spec = dict(members=[dict(id="plain", path=str(path), gaps=gaps)], target="plain")
    with TemporaryDirectory(dir=root) as td:
        job = Job(exe, None, Path(td), spec, ("--driver", "xfs"))
        plan = job.plan(*OPTIONS)
        job.call("run", plan)
        ref = job.report(plan)
        return signature(ref), job.files(plan, ref), ref["summary"]["status"]


def validate(report, parts, truths, losses, context):
    truth, main, shared, retained = truths
    objects = {x["file"]["key"]["object"]: x for x in report["candidates"]}
    assert len(objects) == len(report["candidates"]) == 3 and truth.keys() == objects.keys(), (
        sorted(truth),sorted(objects),len(report["candidates"]),str(report["filesystems"])[:600])
    files = {x["id"]: [] for x in objects.values()}
    for rec, payload in zip(report["receipts"], parts, strict=True):
        files[rec["candidate_id"]].append((rec["logical"]["offset"], payload))
    used = set()
    for key, obj in objects.items():
        pos, original, removed, names = truth[key]
        assert obj["storage_version"] == report["lvm_assemblies"][0]["storage_version"]
        f = obj["file"]
        assert f["size"] == len(original) and f["status"] == ("deleted" if removed else "live")
        assert {link["path"] for link in f["links"]} == names, (key, f["links"], names)
        assert all(bool(link.get("proven")) != removed for link in f["links"])
        if removed:
            assert obj["version"].startswith("xlog-")
        reserved = removed and key == shared
        gaps = [(UNIT, 2*UNIT)] if reserved else []
        for a, b in losses:
            if pos <= a < pos+len(original):
                assert b <= pos+len(original)
                if reserved and UNIT <= a-pos < 2*UNIT:
                    continue
                gaps.append((a-pos, b-pos))
        gaps.sort()
        assert obj["grade"] == ("partial" if gaps else "mapped")
        actual = []
        cursor = 0
        for part in obj["content"]:
            assert cursor == part["offset"] and part["length"] > 0
            end = cursor+part["length"]
            if reserved and UNIT <= cursor < 2*UNIT:
                assert part["state"] == "missing" and end <= 2*UNIT
                assert not (part.get("source_id") or part.get("mapping") or part.get("derivation"))
            else:
                used.update(check_part(part, pos, *context))
            if part["state"] == "missing":
                if actual and actual[-1][1] == cursor:
                    actual[-1] = (actual[-1][0], end)
                else:
                    actual.append((cursor, end))
            cursor = end
        assert cursor == len(original) and gaps == actual, (key, gaps, actual)
        expected = []
        cursor = 0
        for a, b in gaps+[(len(original), len(original))]:
            if cursor < a:
                expected.append((cursor, original[cursor:a]))
            cursor = b
        assert files[obj["id"]] == expected
        assert obj["readable"] == sum(len(part) for _, part in expected)
    return objects, used


def select(exe, root, spec, name, truths, objects, tag):
    truth, main, shared, retained = truths
    job = Job(exe, None, root/"index", spec, ("--driver", "xfs"))
    source = job.plan("--list-only", "--save-index", *OPTIONS[:2])
    index = job.call("run", source)["index_id"]
    saved = job.preserve(source)
    args = ("--from-index", index, *OPTIONS[:3])

    def query(*extra):
        flags = args[:3] if "--match-sha256" in extra else args
        plan = job.plan(*flags, *extra)
        summary = job.call("run", plan)
        assert summary["reused_index"] == index
        report = job.report(plan)
        assert summary == report["summary"] and job.preserve(source) == saved
        return job.files(plan, report)

    current = query("--directory", "project")
    assert sorted(current) == sorted(x[1] for x in truth.values() if not x[2])
    item = objects[main]["id"]
    assert query("--candidate", item) == [body(name)]
    assert query("--object", main) == [body(name)]
    for check in NAMES:
        result = query("--object", main, "--match-sha256", sha256(body(check)).hexdigest())
        assert result == ([body(name)] if check == name else [])
    if tag in ("IT03e", "IT03f"):
        kept = [SHARED] if name == "prior" else [SHARED[:UNIT], SHARED[2*UNIT:]]
        assert query("--object", shared) == kept
        assert query("--candidate", objects[shared]["id"]) == kept
        assert query("--object", retained) == [SHARED[UNIT:2*UNIT]]
        current_shared = query("--object", shared, "--directory", "project")
        assert current_shared == ([SHARED] if name == "prior" else [])
    print(tag, "scope", name, len(current), sum(map(len, current)), 3, 2, flush=True)


def resume(exe, root, spec, report, parts, *, tag="IT03c"):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    stages = ("created", "index-loaded", "validated", "published", "receipt", "done")
    for stage in stages:
        job = Job(exe, worker, root/stage, spec, ("--driver", "xfs"))
        src = job.plan("--list-only", "--save-index", *OPTIONS[:2])
        index = job.call("run", src)["index_id"]
        saved = job.preserve(src)
        plan = job.plan("--from-index", index, *OPTIONS[:3])
        job.stop(plan, stage)
        for _ in range(2):
            assert job.call("resume", plan)["reused_index"] == index
            current = job.report(plan)
            same_report(current, report)
            assert job.files(plan, current) == parts
            assert job.preserve(src) == saved
    print(tag, "exits", len(stages), len(parts), sum(map(len, parts)), flush=True)


def exercise(exe, root, image, truths, name, pool, blocks, level, layout, chunk, mode, reference, cache, tag):
    tables, roots, positions, disk = pool
    device = NAMES.index(name)+1
    table = tables[device]
    truth, main, shared, retained = truths
    key = dict(shared=shared, tail=shared, retained=retained).get(mode, main)
    delta = PE+89 if key == main else 89
    if mode == "tail":
        delta += 2*UNIT
    logical = truth[key][0]+delta
    if mode == "other":
        # The other snapshot owns these physical data blocks. Reading
        # them must not be necessary to satisfy a request for this LV.
        sibling = tables[5-device]
        assert table[logical//PE] != sibling[logical//PE]
        physical = address(sibling, logical)
    else:
        physical = address(table, logical)
    _, slot, p, q, off, data = placement(level, layout, chunk, physical)
    assert physical%chunk+73 <= chunk
    absent = (slot,) if level == 5 else (slot, p)
    if mode == "both":
        assert level == 6
        absent = tuple(data)
    parity = p if level == 5 else q
    faults = {} if mode in ("whole", "both") else {f"leaf{parity}": [(off, 73)]}
    losses, rebuilt, zero = coverage(0, len(image), table, level, layout, chunk, absent, faults)
    assert rebuilt and zero and losses == ([] if mode in ("whole", "other", "both") else [(logical, logical+73)])
    spec, limits = inputs(root, blocks, len(disk), name, len(image), level, layout, chunk, absent, faults)
    dropped = restrict(spec, limits, tables, table)
    before = fingerprint(spec)
    job = Job(exe, None, root/"job", spec, ("--driver", "xfs"))
    plan = job.plan(*OPTIONS)
    result = trace(exe, root, job.root/(plan["id"]+".json"), plan["id"], list(limits))
    assert result.returncode == 0, result.stderr[:200]
    total, calls, detached = observed(root, limits)
    report = job.report(plan)
    summary = report["summary"]
    parts = job.files(plan, report)
    assert summary == json.loads(result.stdout) and total == summary["read_bytes"] and calls
    proof, = report["lvm_assemblies"]
    info = proof["thin"]
    assert proof["lv"] == name and info["device_id"] == device
    assert info.get("origin", "") == ("" if name == "base" else "base")
    assert info["device_root"] == roots[device] and info["chunk"] == PE
    assert info["observed_mappings"] == info["declared_mappings"] == len(table)
    assert info["unknown_logical_blocks"] == info["unverified_allocations"] == 0
    assert len(report["assemblies"]) == 1
    compare(job.root, report, image, losses, rebuilt=rebuilt, zero=zero)
    if tuple(losses) not in cache:
        cache[tuple(losses)] = base_case(exe, reference, image, losses)
    expected, original, status = cache[tuple(losses)]
    assert signature(report) == expected and parts == original and summary["status"] == status
    context = spec, table, positions[device], level, layout, chunk, absent, faults
    objects, methods = validate(report, parts, truths, losses, context)
    assert bool(losses) == ("parity-unavailable" in methods)
    if mode == "both":
        assert "raid-pq" in methods
    if tag in ("IT03e", "IT03f") and name != "prior":
        witness, = [x for x in objects[shared]["file"]["evidence"] if x["check"] == "XFS shared retirement"]
        assert witness["result"] == "corroborated" and "inode "+retained in witness["reason"]
        if name == "later":
            assert any(x["check"] == "XFS linked core retirement" for x in objects[main]["file"]["evidence"])
        if tag=="IT03f":
            assert "checked empty forks" in witness["reason"]
            if name=="later":
                assert any("checked empty forks" in x["reason"] for x in objects[main]["file"]["evidence"])
    if level == 6 and mode == "whole":
        select(exe, root, spec, name, truths, objects, tag)
    if level == 6 and mode == "body" and name == "later":
        resume(exe, root, spec, report, parts, tag=tag)
    assert fingerprint(spec) == before
    if detached:
        raise IncompleteTrace
    print(tag if tag == "IT03c" else tag+"-trace", "complete", level, layout, name, mode, len(parts), summary["written"], rebuilt, zero,
          sum(b-a for a, b in losses), dropped, total, calls, ",".join(sorted(methods)), flush=True)
    return len(parts), summary["written"], sum(b-a for a, b in losses)


def main(exe, *, held=False, empty=False):
    tag = "IT03f" if empty else "IT03e" if held else "IT03c"
    with timeline(tag,held=held,empty=empty) as (views,refs):
        run_views(exe,views,refs,tag)


def run_views(exe,views,refs,tag):
    assert tag in ("IT03c","IT03e","IT03f")
    held=tag!="IT03c"
    with TemporaryDirectory() as td:
        root = Path(td)
        pool = write_pool(root, [views[n] for n in NAMES], True)
        for name in ("prior", "later", "base"):
            reference = root/name
            reference.mkdir()
            truths = geometry(views, refs, name)
            cache = {}
            counts = []
            for level, layout, chunk in ((5, 2, 16384), (6, 3, 8192)):
                blocks = encode(pool[-1], level, layout, level-2, chunk)
                modes = ["whole", "body", "shared", "retained"]
                if held:
                    modes.append("tail")
                if name != "base":
                    modes.append("other")
                if level == 6:
                    modes.append("both")
                for mode in modes:
                    def run():
                        with TemporaryDirectory(dir=root) as folder:
                            return exercise(exe, Path(folder), views[name], truths, name, pool, blocks,
                                            level, layout, chunk, mode, reference, cache, tag)
                    counts.append(complete_copy(run))
            if held:
                receipts, written, missing = map(sum, zip(*counts, strict=True))
                cases = 11 if name == "base" else 13
                unavailable = 10 if name == "prior" else 8
                pieces = 3 if name == "prior" else 4
                full = sum(len(v[1]) for v in truths[0].values()) - (0 if name == "prior" else UNIT)
                assert len(counts) == cases and len(cache) == 5 and missing == 8*73
                assert receipts == cases*pieces+unavailable and written == cases*full-unavailable*73
                print(tag, "summary", name, cases, len(cache), receipts, written, missing, unavailable*73, flush=True)
            else:
                print(tag, "image", name, len(cache), refs[name+"-report"], truths[0][truths[1]][0], flush=True)
            (reference/"flat").unlink()


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    modes=parser.add_mutually_exclusive_group()
    modes.add_argument("--empty-checkpoints",action="store_true",help="verify repeated empty inode checkpoints")
    modes.add_argument("--split-retirement", action="store_true", help="run the IT03e held-handle timeline")
    args = parser.parse_args()
    main(args.exe.resolve(strict=True), held=args.split_retirement or args.empty_checkpoints,empty=args.empty_checkpoints)

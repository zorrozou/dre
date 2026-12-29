"""MP01h. Preserve physical capture evidence through MD and LVM composition."""
from copy import deepcopy
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, record
from capture import authorized, proof, recorded, refused, VERIFY
from compose_direct import unchanged as matches_grants
from compose_lvm import select
from compose_md import inspect
from compose_missing import opt
from fsranges import fingerprint
from lvm import START, PE, change, group, pv
from md import UUID
from mdread import graph
import mdten
from member_disks import grant, table, OPTION
import parity
from restart import Job, compare, snapshot
from trace_files import containers
from trace_reads import complete_copy
from xfsdevices import require_lab


def checked(spec):
    return (VERIFY,) if "capture" in spec["members"][0] else ()


def evidence(report, spec):
    if checked(spec):
        assert report["capture_matches"] == proof(spec)
    else:
        assert "capture_matches" not in report


def inspect_members(exe, root, spec, *options):
    root.mkdir()
    path, plan, rep = inspect(exe, root, spec, *options, *checked(spec))
    evidence(rep, spec)
    if checked(spec):
        invalid = Job(exe, None, root/"no-check", spec, options)
        cmd = ("plan", "--work", invalid.work, "--output", invalid.out, "--storage", invalid.spec, *options)
        valid = cli(exe, *cmd, VERIFY)
        assert valid["request"]["storage"] == plan["request"]["storage"]
        cli(exe, *cmd, fail=True)
    return path, plan, rep


def composed(exe, root, spec, missing, parts):
    mdplan, accepted, md = inspect_members(exe, root/"array", spec, "--inspect-md", *((OPTION,) if parts else ()))
    base = ["compose", "--plan", mdplan, "--array", UUID.hex()]
    before = snapshot(mdplan.parent/"work")
    if missing:
        cli(exe, *base, fail=True)
    array = cli(exe, *base, *opt(missing))
    assert snapshot(mdplan.parent/"work") == before
    matches_grants(accepted, array, sorted(spec["members"], key=by_id))
    assert array["views"][-1]["kind"] == "md"
    assert len(array["views"]) == 1+(len(spec["members"]) if parts else 0)
    vgplan, vg_grant, vg = inspect_members(exe, root/"vg", array, "--inspect-lvm")
    before = snapshot(vgplan.parent/"work")
    target = select(exe, vgplan, vg["lvm"], "home")
    assert snapshot(vgplan.parent/"work") == before
    assert sorted(target["members"], key=by_id) == sorted(array["members"], key=by_id)
    # The inspection lists MD slots in array order. The binding stage
    # canonicalizes MD input names, while the inventory pins the slots.
    slots = md["md"]["arrays"][0]["members"]
    assert [i for i, name in enumerate(slots) if not name] == list(missing)
    assert array["views"][-1]["inputs"] == [name for name in slots if name]
    expected = deepcopy(array["views"])
    expected[-1]["inputs"].sort()
    assert target["views"][:-1] == vg_grant["request"]["storage"]["views"]
    assert sorted(target["views"][:-1], key=by_id) == sorted(expected, key=by_id)
    assert target["members"] == vg_grant["request"]["storage"]["members"]
    return target, [md, vg]


def by_id(m):
    return m["id"]


def unchanged(target, old):
    without = deepcopy(target)
    for m in without["members"]:
        del m["capture"]
    assert without == old


def run(exe, root, target, logical, rebuilt):
    job = Job(exe, None, root, target, ("--driver", "lucene"))
    plan = job.plan(*checked(target))
    job.call("run", plan)
    report = job.report(plan)
    assert len(report["assemblies"]) == len(report["lvm_assemblies"]) == 1
    assert job.files(plan, report) == [record()]
    mdten.compare(job.root, report, logical, [], rebuilt=rebuilt)
    evidence(report, target)
    return report


def altered(exe, root, target, md_options, logical, repaired):
    # A single byte in the MD reserved area or GPT boot code differs between two same-sized
    # physical copies. Array metadata, LV data and file content are unchanged.
    for i in (0, -1):
        changed = deepcopy(target)
        order = sorted(changed["members"], key=by_id)
        bad = order[i]
        path = Path(bad["path"])
        raw = bytearray(path.read_bytes())
        raw[bad["read"]["offset"]+173] ^= 1
        copy = root/("replacement"+str(i))
        copy.write_bytes(raw)
        copy.chmod(0o400)
        bad["path"] = str(copy)
        plain = deepcopy(changed)
        for row in plain["members"]:
            del row["capture"]
        run(exe, root/("control-"+str(i)), plain, logical, repaired)
        limits = authorized(changed)
        through = [Path(m["path"]).name for m in (order[:1] if i == 0 else order)]
        for index, (spec, args) in enumerate(((dict(members=changed["members"]), md_options),
                                             (changed, ("--driver", "lucene")))):
            job = Job(exe, None, root/("different-%d-%d" % (i, index)), spec, args)
            p = job.plan(VERIFY)
            refused(job, p, limits, through)


def sample(exe, root, level, parts, degraded):
    unit, n, dev = 4096, level-2, 4 << 20
    path = pv(root, "pv", 0, group(count=1, dev=dev), dev=dev)
    logical = (b"o"*(unit-13)+record()).ljust(3*PE, b"x")
    change(path, START, logical)
    raw = path.read_bytes()
    blocks = parity.encode(raw, level, 2, n, unit)
    missing = tuple(range(n-2)) if degraded else ()
    original = graph(root, blocks, len(raw), level=level, layout=2, unit=unit,
                     component=len(blocks[0]), absent=missing, version="1.2")
    members = original["members"][::-1]
    if parts:
        result = []
        for i, m in enumerate(members):
            disk, _ = table(512, "gpt", [Path(m["path"]).read_bytes()])
            result.append(grant(root, i, disk))
        spec = dict(members=result)
    else:
        spec, _ = containers(root, dict(members=members), {})
    before = fingerprint(spec)
    marked = recorded(spec)
    cost = sum(m["read"]["length"] for m in spec["members"])
    repaired = 0
    for at in range(START, START+len(logical), unit):
        row, col = divmod(at//unit, 2)
        if parity.positions(level, 2, n, row)[0][col] in missing:
            repaired += unit
    if degraded:
        assert repaired > 0
    for tag, source in (("plain", spec), ("checked", marked)):
        folder = root/tag
        folder.mkdir()
        target, reports = composed(exe, folder, source, missing, parts)
        reports.append(run(exe, folder/"export", target, logical, repaired))
        assert reports[2]["assemblies"][0]["inventory"]["arrays"] == reports[0]["md"]["arrays"]
        if tag == "plain":
            old, control = target, reports
        else:
            unchanged(target, old)
            for current, prior in zip(reports, control, strict=True):
                assert current["summary"]["read_bytes"] == prior["summary"]["read_bytes"]+cost
                compare(current, prior)
            opts = ("--inspect-md", OPTION) if parts else ("--inspect-md",)
            altered(exe, folder, target, opts, logical, repaired)
    assert fingerprint(spec) == before
    print("MP01h", level, "gpt" if parts else "direct", "missing", len(missing),
          "present", len(members), "rebuilt", repaired, "file", len(record()),
          "extra", 3*cost, "blocked", 4, flush=True)


def trial(exe, level, parts, degraded):
    with TemporaryDirectory() as td:
        sample(exe, Path(td), level, parts, degraded)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    for level in (5, 6):
        for parts in (False, True):
            for degraded in (False, True):
                complete_copy(lambda: trial(exe, level, parts, degraded))

"""MP01i. Prove exactly which sibling bytes an explicit capture pass touches."""
from collections import Counter
from copy import deepcopy
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from capture import authorized, proof, recorded, refused, VERIFY
from fsranges import fingerprint
from lvm import PE, START
from lvmread import graph
import lvmsnapshot
import mdten
from memberchecks import flags, verify
from restart import Job, compare
from thin_scope import image, NAMES, observed, read_counts, subtract
from trace_files import containers
from trace_reads import complete_copy, IncompleteTrace, trace
from xfsdevices import require_lab


def run_case(exe, root, paths, name, unrelated, logical, args, expected):
    root.mkdir()
    raw, windows = containers(root, graph(paths, name), {})
    stamp = fingerprint(raw)
    spec = recorded(raw)
    assert authorized(spec) == windows
    scope = deepcopy(windows)
    skipped = 0
    for i, offset, length in unrelated:
        m = spec["members"][i]
        assert m["id"] == "disk"+str(i)
        at = m["read"]["offset"]+offset
        src = Path(m["path"])
        assert any(a <= at < at+length <= b for a, b in scope[src])
        scope[src] = subtract(scope[src], at, at+length)
        skipped += length
    assert skipped > 0
    extra = sum(m["read"]["length"] for m in spec["members"])
    baseline = None
    opts = (*args, *flags("data", logical))
    for marked in (False, True):
        folder = root/("checked" if marked else "logical")
        j = Job(exe, None, folder, spec if marked else raw, opts)
        p = j.plan(*((VERIFY,) if marked else ()))
        path = folder/(p["id"]+".json")
        if marked:
            # Even for the same source graph a logical-only grant must
            # never authorize physical reads of sibling-only extents.
            denied = root/"denied"
            denied.mkdir()
            j.spec.write_text(json.dumps(raw))
            limited = j.plan()
            j.spec.write_text(json.dumps(spec))
            normalized = deepcopy(p["request"])
            assert normalized.pop("verify_capture")
            for row in normalized["storage"]["members"]:
                del row["capture"]
            assert normalized == limited["request"] and limited["id"] != p["id"]
            r = trace(exe, denied, path, limited["id"], list(windows))
            assert r.returncode == 1 and not r.stdout
            total, calls, lost = observed(denied, windows)
            if lost:
                raise IncompleteTrace
            assert total == calls == 0 and not list(j.work.iterdir()) and not list(j.out.iterdir())
        r = trace(exe, folder, path, p["id"], list(windows))
        assert r.returncode == 0, r.stderr[-211:]
        total, requests, lost = observed(folder, windows if marked else scope)
        if lost:
            raise IncompleteTrace
        rep = j.report(p)
        assert json.loads(r.stdout) == rep["summary"]
        assert requests > 0 and total == rep["summary"]["read_bytes"]
        assert rep["summary"]["status"] == "completed" and j.files(p, rep) == expected
        mdten.compare(j.root, rep, logical, [])
        verify(rep, {"data": logical})
        visits = read_counts(folder, list(windows))
        if not marked:
            assert "capture_matches" not in rep
            baseline, previous = rep, visits
            continue
        compare(rep, baseline)
        assert rep["capture_matches"] == proof(spec)
        assert total == baseline["summary"]["read_bytes"]+extra
        # Counts are the derivative of per-byte visits. Accounting for
        # the one authorized pass must restore every old multiplicity,
        # even if the system call boundaries differ.
        for src, ((start, end),) in windows.items():
            delta = Counter(previous[src])
            delta[start] += 1
            delta[end] -= 1
            assert visits[src] == {k: v for k, v in delta.items() if v}, src.name
    # On a private copy change only a byte outside the requested LV.
    # Its logical checksum must still match, the physical checksum must fail.
    i, offset, _ = unrelated[0]
    changed = deepcopy(spec)
    member = changed["members"][i]
    copy = root/"copy"
    data = bytearray(Path(member["path"]).read_bytes())
    data[member["read"]["offset"]+offset] ^= 1
    copy.write_bytes(data)
    copy.chmod(0o400)
    member["path"] = str(copy)
    control = deepcopy(changed)
    for row in control["members"]:
        del row["capture"]
    old = Job(exe, None, root/"logical-copy", control, opts)
    original = old.plan()
    old.call("run", original)
    rep = old.report(original)
    verify(rep, {"data": logical})
    assert old.files(original, rep) == expected
    mdten.compare(old.root, rep, logical, [])
    failing = Job(exe, None, root/"changed", changed, opts)
    prefix = [Path(m["path"]).name for m in changed["members"][:i+1]]
    assert [m["id"] for m in changed["members"]] == ["disk0", "disk1"]
    refused(failing, failing.plan(VERIFY), authorized(changed), prefix)
    assert fingerprint(raw) == stamp
    print("MP01i", name, "excluded", skipped, "extra", extra,
          "written", sum(map(len, expected)), "approval", 0, "swaps", 1, flush=True)
    return baseline


def classic(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        current, old, body, cow, lookup = lvmsnapshot.basecase()
        paths = lvmsnapshot.image(root, current, cow)
        unit = lvmsnapshot.UNIT
        for name, data, expected in (("base", current, []), ("prior", old, [body])):
            if name == "prior":
                skipped = [(0, START+k*unit, unit) for k in lookup]
            else:
                skipped = [(1, START+addr*unit, unit) for addr, _ in lookup.values()]
            rep = run_case(exe, root/name, paths, name, skipped, data, ("--driver", "lucene"), expected)
            asm, = rep["lvm_assemblies"]
            if name == "prior":
                assert asm["snapshot"]["exceptions"] == len(lookup)
            else:
                assert "snapshot" not in asm


def thin(exe):
    with TemporaryDirectory() as td:
        root = Path(td)
        paths, table, bodies, _, _, _, images = image(root)
        everything = {v for pages in table.values() for v in pages.values()}
        versions = set()
        for device, name in enumerate(NAMES, 1):
            excluded = everything-set(table[device].values())
            assert len(excluded) == 10
            skipped = [(1, START+i*PE, PE) for i in sorted(excluded)]
            args = ("--driver", "ext4", "--include-live", "--directory", "docs")
            rep = run_case(exe, root/name, paths, name, skipped, images[device-1], args, [bodies[device-1]])
            asm, = rep["lvm_assemblies"]
            assert asm["thin"]["device_id"] == device
            versions.add(asm["storage_version"])
            other, = (item for item in rep["candidates"] if item["disposition"] == "withheld")
            assert [item["path"] for item in other["file"]["links"]] == ["docs2/report"]
        assert len(versions) == 3


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    complete_copy(lambda: classic(exe))
    complete_copy(lambda: thin(exe))

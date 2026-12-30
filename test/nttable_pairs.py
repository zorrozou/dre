"""NT05h. Two shared MFT records with a split record map and a high stream."""
from copy import deepcopy
from hashlib import shake_256
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from classic_scope import NAMES
from fsranges import fingerprint
from index_volume import traced
from indexed import deny
from lvm import PE
from mdten import compare
from ntboot import new, num
from ntlist import job as flat_job, raw_attrs
from nttable import active, bit, independent, physical, put, run_attr
from nttable_bitmap import corroborate, large, location, root_list
from nttable_packed import evidence, shared
from ntthin_stack import issue, resident_offsets
from parity import encode
from restart import Job, compare as same
from selectfiles import Job as ImageJob
from stack import signature
from stack_support import inputs
from thin_scope import observed
from thin_stack import check_part, coverage, restrict, write_pool
from trace_reads import complete_copy, IncompleteTrace, trace
from xfsdevices import require_lab


def joined(source, external, both, reverse):
    original, m = large(source, outside=external)
    out = bytearray(original)
    c, r = m["c"], m["r"]
    # Return the standalone extension to its unused state. No leftover
    # record from the fixture can supply this part of the allocation map.
    spare = location(m, m["idx"]+1)
    empty = bytearray(original[spare:spare+r])
    assert not num(empty, 22, 2) & 1 and active(out, m["second"], m["idx"]-4096)
    put(empty, 44, m["idx"], 4)
    out[m["pos"]:m["pos"]+r] = empty
    bit(out, m["second"], m["idx"]-4096, 0)
    _, head, attrs = raw_attrs(original, 0)
    kind = {num(a, 0, 4): a for _, a in attrs}
    payload = original[m["start"]:m["start"]+m["list_size"]] if external else kind[32][24:]
    assert num(payload, len(payload)-32, 4) == 176
    later = run_attr(kind[176], 1, m["second"]//c, 1, 1)
    i = int(reverse)
    payload = payload[:-32]
    if both:
        payload = payload[:-32]+shared(out, m, head, kind, i, kind.pop(176))
        m["first_slot"] = m["slots"][i]
    payload += shared(out, m, head, kind, 1-i, later)
    idx = m["slots"][1-i]
    m.update(idx=idx, pos=location(m, idx), pairs=1+int(both))
    root_list(out, m, head, kind, payload)
    assert len(out) == len(source)
    return bytes(out), m


def offsets(raw, m, truth):
    # Account for resident values relocated during sector fixup. Use the
    # generated placement, independently of the driver's virtual MFT map.
    c, r = m["c"], m["r"]
    header = bytearray(raw[:c])
    put(header, 48, 1, 8)
    result = []
    for name, pos, data in (("", m["user"], truth[0]), ("notes", m["named"], truth[1])):
        record = raw[pos:pos+r]
        x = resident_offsets(bytes(header)+record, {name: data}, {name: 0}, {})
        result.append([pos+i-c for i in x[name]])
    pos = location(m, 65)
    _, _, attrs = raw_attrs(bytes(header)+raw[pos:pos+r], 0)
    other, = [a for _, a in attrs if num(a, 0, 4) == 128]
    lcn, length = physical(other)
    assert len(truth[2]) <= c*length
    result.append(list(range(lcn*c, lcn*c+len(truth[2]))))
    for data, coords in zip(truth, result, strict=True):
        assert data == bytes(raw[i] for i in coords)
    return result


def check(report, m):
    pairs = m["pairs"]
    evidence(report, 2, pairs, segments=2, links=pairs)
    assert all(obj["file"]["key"]["object"] not in ("16", "40", "4104", "4139")
               for obj in report["candidates"])


def flat(exe, before, source, truth):
    for external in (False, True):
        for both in (False, True):
            for reverse in (False, True):
                raw, m = joined(source, external, both, reverse)
                independent(raw, truth)
                corroborate(raw, m)
                offsets(raw, m, truth)
                with TemporaryDirectory() as tmp:
                    root = Path(tmp)
                    (root/"new").mkdir()
                    job = ImageJob(exe, root/"new", "ntfs", raw)
                    report, parts = job.run("--include-live", "--save-index")
                    check(report, m)
                    assert sorted(parts) == sorted(truth)
                    obj, = [x for x in report["candidates"] if x["file"]["key"].get("stream") == "notes"]
                    chosen, out = job.run("--include-live", "--from-index", report["summary"]["index_id"],
                                          "--candidate", obj["id"])
                    assert out == [truth[1]]
                    assert (job.root/"source").read_bytes() == raw
                    if before:
                        (root/"old").mkdir()
                        deny(ImageJob(before, root/"old", "ntfs", raw), "--include-live")
                print("NT05h flat", int(external), int(both), int(reverse), m["idx"],
                      len(parts), sum(map(len, parts)), flush=True)


def prepare(root, source, truth, shift, sparse):
    raw, m = joined(source, True, True, sparse)
    coords = offsets(raw, m, truth)
    images, cases = [], {}
    for name in NAMES:
        item = bytearray(raw)
        known = list(truth)
        known[1] = shake_256(name.encode()).digest(len(known[1]))
        for off, val in zip(coords[1], known[1], strict=True):
            item[off] = val
        raw_copy = bytes(item)
        independent(raw_copy, known)
        corroborate(raw_copy, m)
        images.append(b"H"*shift+raw_copy+b"T"*(PE-shift))
        cases[name] = raw_copy, known
    assert len({v[1][1] for v in cases.values()}) == 3
    return m, coords, cases, write_pool(root, images, sparse)


def verify(job, plan, report, wanted, coords, m, context, shift):
    check(report, m)
    parts = job.files(plan, report)
    assert sorted(parts) == sorted(wanted)
    assert len(report["candidates"]) == len(wanted)
    methods = set()
    for item in report["candidates"]:
        key = item["file"]["key"]
        i = 1 if key.get("stream") == "notes" else {"64": 0, "65": 2}[key["object"]]
        assert item["storage_version"] == report["lvm_assemblies"][0]["storage_version"]
        at = 0
        for x in item["content"]:
            assert x["offset"] == at and x["state"] in ("data", "rebuilt")
            start = coords[i][at]
            assert coords[i][at:at+x["length"]] == list(range(start, start+x["length"]))
            methods.update(check_part(x, shift+start-at, *context))
            at += x["length"]
        assert at == len(coords[i])
    return parts, methods


def choose(exe, root, spec, limits, options, report, known, name, level):
    worker = os.getenv("DRE_RESTART_TEST")
    args = ("--driver", "ntfs")
    src = Job(exe, None, root/"select", spec, args)
    review = src.plan(*options, "--save-index", "--list-only")
    key = src.call("run", review)["index_id"]
    saved = src.preserve(review)
    item, = [v for v in report["candidates"] if v["file"]["key"].get("stream") == "notes"]
    selection = (*options, "--from-index", key, "--candidate", item["id"])
    approved = src.plan(*selection)
    result = src.call("run", approved)
    chosen = src.report(approved)
    assert result["reused_index"] == key and src.files(approved, chosen) == [known[1]]
    for other in sorted(set(NAMES)-{name}):
        changed = deepcopy(spec)
        changed["views"][0]["lvm"]["lv"] = other
        src.spec.write_text(json.dumps(changed))
        plan = src.plan(*selection)
        assert plan["id"] != approved["id"]
        code, summary, calls = traced(src, plan, root/other, limits)
        assert code == 1 and summary["status"] == "blocked" and summary["stop_phase"] == "index_scope", summary
        assert summary["stop_code"] == "identity_mismatch" and summary["read_bytes"] == calls == 0
        assert not summary["written"] and not summary["delivered"] and not src.output(plan).exists()
        assert traced(src, plan, root/(other+"-resume"), limits, "resume") == (code, summary, calls)
    assert src.preserve(review) == saved
    print("NT05h selected", level, name, len(known[1]), 2, flush=True)
    if not worker or name != "later":
        return
    stops = ("index-loaded", "validated", "published", "receipt", "done")
    for stage in stops:
        j = Job(exe, worker, root/stage, spec, args)
        p = j.plan(*options, "--save-index", "--list-only")
        key = j.call("run", p)["index_id"]
        stamp = j.preserve(p)
        chosen_plan = j.plan(*options, "--from-index", key, "--candidate", item["id"])
        j.stop(chosen_plan, stage)
        for _ in range(2):
            summary = j.call("resume", chosen_plan)
            assert summary["reused_index"] == key and j.preserve(p) == stamp
            actual = j.report(chosen_plan)
            same(actual, chosen)
            assert j.files(chosen_plan, actual) == [known[1]]
    print("NT05h resumed", level, len(stops), len(stops)*2, flush=True)


def exercise(exe, root, stack, blocks, name, mode, shift, level, layout, chunk):
    m, coords, cases, (tables, roots, positions, disk) = stack
    image, known = cases[name]
    device = NAMES.index(name)+1
    table, sibling = tables[device], tables[5-device]
    spot = {"pair": m["pos"]+25, "bit": m["second"]+5, "record": m["named"]+17}
    first = spot.get(mode, coords[1][0])
    chosen = shift+first
    if mode == "other":
        assert table[chosen//PE] != sibling[chosen//PE]
    absent, faults, n = issue(mode, chosen, table, sibling, level, layout, chunk)
    spec, limits = inputs(root, blocks, len(disk), name, len(image)+PE, level, layout, chunk, absent, faults)
    before = fingerprint(spec)
    dropped = restrict(spec, limits, tables, table)
    options = ("--include-live", "--read", f"{shift}:{len(image)}")
    job = Job(exe, None, root/"job", spec, ("--driver", "ntfs"))
    plan = job.plan(*options)
    seen = trace(exe, root, job.root/(plan["id"]+".json"), plan["id"], list(limits))
    total, calls, detached = observed(root, limits)
    if detached:
        raise IncompleteTrace
    assert fingerprint(spec) == before and total and calls and dropped
    losses, rebuilt, zero = coverage(shift, len(image), table, level, layout, chunk, absent, faults)
    assert losses == ([] if mode in ("whole", "other") else [(first, first+n)])
    assert rebuilt and bool(zero) == (len(table)*PE < len(image)+PE)
    if mode == "pair":
        assert seen.returncode == 1 and not job.output(plan).exists()
        state = job.report(plan)
        assert not state.get("receipts") and not state.get("candidates")
        assert state["summary"]["read_bytes"] == total and not state["summary"]["written"]
        print("NT05h denied", level, name, n, flush=True)
        return
    assert seen.returncode == 0, seen.stderr[:180]
    report = job.report(plan)
    assert json.loads(seen.stdout) == report["summary"]
    assert report["summary"]["read_bytes"] == total
    layer, = report["lvm_assemblies"]
    info = layer["thin"]
    assert layer["lv"] == name and info["device_id"] == device and info["origin"] == "base"
    assert info["device_root"] == roots[device] and info["chunk"] == PE
    assert info["declared_mappings"] == info["observed_mappings"] == len(table)
    assert info["unknown_logical_blocks"] == info["unverified_allocations"] == 0
    assert len(report["assemblies"]) == 1
    compare(job.root, report, image, losses, rebuilt=rebuilt, zero=zero, read_offset=shift)
    damage = [v for a, b in losses for v in ("--gap", f"{a+shift}:{b-a}")]
    full = b"H"*shift+image+b"T"*(PE-shift)
    flat_report, bodies = flat_job(exe, full, *options, *damage, live=False)
    assert signature(report) == signature(flat_report)
    context = spec, table, positions[device], level, layout, chunk, absent, faults
    wanted = known[::2] if losses else known
    parts, methods = verify(job, plan, report, wanted, coords, m, context, shift)
    assert parts == bodies
    if losses:
        assert report["summary"]["status"] == "partial"
    if mode == "whole":
        choose(exe, root, spec, limits, options, report, known, name, level)
    assert fingerprint(spec) == before
    print("NT05h stack", level, name, mode, len(parts), sum(map(len, parts)),
          ",".join(sorted(methods)), flush=True)


def stacks(exe, source, truth):
    for shift, level, layout, chunk in ((79, 5, 3, 4096), (513, 6, 2, 16384)):
        with TemporaryDirectory() as td:
            root = Path(td)
            stack = prepare(root, source, truth, shift, level == 5)
            blocks = encode(stack[-1][-1], level, layout, level-2, chunk)
            for name in NAMES[1:]:
                for mode in ("whole", "bit", "record", "pair", "other"):
                    def attempt():
                        with TemporaryDirectory(dir=root) as tmp:
                            exercise(exe, Path(tmp), stack, blocks, name, mode, shift, level, layout, chunk)
                    complete_copy(attempt)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv) > 2 else None
    source, truth = new(512, 512)
    flat(exe, prior, source, truth)
    stacks(exe, source, truth)

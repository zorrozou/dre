"""IT03b. Mixed NTFS streams on two thin snapshots over a degraded MD array."""
import argparse
from hashlib import shake_256
import json
import os
import struct
from pathlib import Path
from tempfile import TemporaryDirectory

from classic_scope import NAMES
from fsranges import fingerprint
from lvm import PE
from mdten import compare
from ntboot import erased
from ntfs import layout as geometry
from ntlist import raw_attrs, oracle, job as flat_job
from ntmixed import make, positions, verify
from parity import encode
from restart import Job, compare as same_report
from stack import signature
from stack_support import inputs, placement
from thin_stack import DATA, address, check_part, restrict, write_pool
from thin_scope import observed
from trace_reads import complete_copy, trace, IncompleteTrace
from xfsdevices import require_lab


def resident_offsets(raw, truth, refs, mapped):
    # ntfs-3g enumerates non-resident runs. Reconstruct the source of
    # each resident byte separately, including sector-end replacements.
    offsets = {}
    for name in truth.keys()-mapped.keys():
        pos, fixed, attrs = raw_attrs(raw, refs[name])
        usa, slots = struct.unpack_from("<HH", fixed, 4)
        stride = len(fixed)//(slots-1)
        identified = []
        for off, attr in attrs:
            if attr[:4] != b"\x80\0\0\0" or attr[8]:
                continue
            first = struct.unpack_from("<H", attr, 10)[0]
            if attr[first:first+2*attr[9]].decode("utf-16-le") == name:
                length, value = struct.unpack_from("<IH", attr, 16)
                assert attr[value:value+length] == truth[name]
                identified.append(off+value)
        start, = identified
        sources = []
        for i in range(start, start+len(truth[name])):
            sector, at = divmod(i, stride)
            place = i if at < stride-2 else usa+2*(sector+1)+at-(stride-2)
            sources.append(pos+place)
        assert bytes(raw[p] for p in sources) == truth[name]
        offsets[name] = sources
    assert offsets
    return offsets


def fixture(root, cluster, shift, sparse):
    original, truth, listing, mapping = make(cluster)
    offsets, refs, mixed, named = positions(original, truth, listing, mapping, all_runs=True)
    residents = resident_offsets(original, truth, refs, mixed)
    mft, _, record = geometry(original)
    assert refs["s08"] == named and refs["s16"] != named
    where = dict(literal=mixed["s16"][32]+89, compressed=mixed["s16"][0]+9,
                 record=mft+named*record+17, listing=offsets[-1]+2)
    cases, images = {}, []
    for name in NAMES:
        # Change only the literal bytes of one named stream, leaving its
        # compression units, attributes, identifiers and pathname untouched.
        known = dict(truth)
        altered = bytearray(original)
        tag = shake_256(name.encode()).digest(197)
        start = mixed["s16"][32]
        altered[start:start+len(tag)] = tag
        base = cluster*32
        old = known["s16"]
        known["s16"] = old[:base]+tag+old[base+len(tag):]
        path = root/("intact-"+name)
        path.write_bytes(altered)
        oracle(path, known)
        image = erased(bytes(altered), 4)
        cases[name] = image, known
        images.append(b"P"*shift+image+b"T"*(PE-shift))
    pool = write_pool(root, images, sparse)
    return cases, where, refs, mixed, named, residents, pool


def issue(mode, first, table, other, level, layout, chunk):
    physical = address(other if mode == "other" else table, first)
    _, slot, p, q, off, _ = placement(level, layout, chunk, physical)
    absent = (slot,) if level == 5 else (slot, p)
    parity = p if level == 5 else q
    n = 73 if mode in ("literal", "other") else 1
    assert physical%chunk+n <= chunk
    missing = {} if mode == "whole" else {f"leaf{parity}": [(off, n)]}
    return absent, missing, n



def coverage(start, length, table, level, layout, chunk, absent, faults):
    # Count just the read window, not the padding in the first/last PE.
    assert PE % (2*chunk) == 0
    losses = []
    rebuilt = zero = 0
    pos = start
    while pos < start+length:
        block, inner = divmod(pos, PE)
        n = min(start+length-pos, chunk-pos%chunk)
        if block not in table:
            zero += n
        else:
            physical = DATA + table[block]*PE + inner
            _, slot, _, _, at, _ = placement(level, layout, chunk, physical)
            if slot in absent:
                rebuilt += n
                for ranges in faults.values():
                    for off, size in ranges:
                        lo, hi = max(at, off), min(at+n, off+size)
                        if lo < hi:
                            a = pos-start+lo-at
                            losses.append((a, a+hi-lo))
                            rebuilt -= hi-lo
        pos += n
    return losses, rebuilt, zero


def expected(known, refs, named, mode, cluster):
    visible = dict(known)
    faults = {}
    size = len(known["s16"])
    unit = 16*cluster
    if mode == "literal":
        pos = 2*unit+89
        faults["s16"] = ([(pos, 73)], [(0, pos), (pos+73, size-pos-73)])
    if mode == "compressed":
        faults["s16"] = ([(0, unit)], [(unit, size-unit)])
    if mode == "record":
        visible = {k: v for k, v in known.items() if refs[k] != named}
        assert len(visible) == 13
    if mode == "listing":
        visible = {}
    return visible, faults


def check_map(objects, mixed, residents, shift, cluster, context):
    methods = set()
    decoded = 0
    unit = 16*cluster
    for key, candidate in objects.items():
        evidence = {(item["check"], item["result"]) for item in candidate["evidence"]}
        assert {("NTFS backup boot", "corroborated"), ("bootstrap", "mirror")} <= evidence
        for part in candidate["content"]:
            state = part["state"]
            pos = part["offset"]
            if state == "known_zero":
                assert key in mixed and pos == unit and part["length"] == unit
                continue
            if state == "decoded":
                decoder = part["decoding"]
                assert decoder["codec"] == "lznt1" and pos in (0, 3*unit)
                at = 0
                for x in decoder["inputs"]:
                    assert x["offset"] == at
                    base = shift+mixed[key][pos//cluster+at//cluster]+at%cluster
                    methods.update(check_part(x, base-at, *context))
                    at += x["length"]
                assert at == cluster
                decoded += 1
                continue
            if key in mixed:
                if pos == 0:
                    assert state == "missing" and part["length"] == unit
                    continue
                assert 2*unit <= pos < 3*unit
                base = shift+mixed[key][pos//cluster]+pos%cluster
                methods.update(check_part(part, base-pos, *context))
            else:
                assert state in ("data", "rebuilt"), (key, state, part.keys())
                start = residents[key][pos]
                assert residents[key][pos:pos+part["length"]] == list(range(start, start+part["length"]))
                methods.update(check_part(part, shift+start-pos, *context))
    return methods, decoded


def check_selection(exe, root, spec, options, target, body, holes):
    job = Job(exe, None, root/"scope", spec, ("--driver", "ntfs"))
    src = job.plan(*options[:-3], "--list-only", "--save-index")
    index = job.call("run", src)["index_id"]
    preserved = job.preserve(src)
    for allow in (False, True):
        flags = options[:-2] if allow else tuple(x for x in options[:-3] if x != "--allow-partial")
        plan = job.plan(*flags, "--from-index", index, "--candidate", target["id"])
        result = job.call("run", plan)
        assert result["reused_index"] == index
        report = job.report(plan)
        pieces = job.files(plan, report)
        damage = holes if allow else {"s16": (holes["s16"][0], [])}
        selected = verify(report, pieces, {"s16": body}, damage)
        assert selected["s16"]["id"] == target["id"] and job.preserve(src) == preserved
        print("IT03b selected", int(allow), len(pieces), sum(map(len, pieces)), flush=True)


def resume(exe, root, spec, options, control, parts):
    worker = os.getenv("DRE_RESTART_TEST")
    if not worker:
        return
    stages = ("created", "index-loaded", "validated", "published", "receipt", "done")
    for stage in stages:
        job = Job(exe, worker, root/stage, spec, ("--driver", "ntfs"))
        src = job.plan(*options[:-3], "--list-only", "--save-index")
        index = job.call("run", src)["index_id"]
        saved = job.preserve(src)
        plan = job.plan(*options[:-2], "--from-index", index)
        job.stop(plan, stage)
        for _ in range(2):
            result = job.call("resume", plan)
            assert result["reused_index"] == index
            report = job.report(plan)
            same_report(report, control)
            assert job.files(plan, report) == parts and job.preserve(src) == saved
    print("IT03b exits", len(stages), len(parts), sum(map(len, parts)), flush=True)


def exercise(exe, root, source, cells, cluster, shift, level, layout, chunk, name, mode):
    cases, where, refs, mixed, named, residents, (tables, roots, positions, disk) = source
    image, known = cases[name]
    device = NAMES.index(name)+1
    table = tables[device]
    sibling = tables[5-device]
    chosen = where["literal" if mode in ("whole", "other") else mode]+shift
    if mode == "other":
        assert table[chosen//PE] != sibling[chosen//PE]
    absent, faults, n = issue(mode, chosen, table, sibling, level, layout, chunk)
    spec, limits = inputs(root, cells, len(disk), name, len(image)+PE, level, layout, chunk, absent, faults)
    before = fingerprint(spec)
    options = ("--method", "backup-boot", "--include-live", "--allow-partial", "--read",
               f"{shift}:{len(image)}", "--join-fragments", "--jobs", "4")
    dropped = restrict(spec, limits, tables, table)
    job = Job(exe, None, root/"job", spec, ("--driver", "ntfs"))
    plan = job.plan(*options)
    result = trace(exe, root, job.root/(plan["id"]+".json"), plan["id"], list(limits))
    assert result.returncode == 0, result.stderr[:200]
    total, calls, detached = observed(root, limits)
    if detached:
        raise IncompleteTrace
    report = job.report(plan)
    parts = job.files(plan, report)
    summary = report["summary"]
    assert summary == json.loads(result.stdout)
    assert summary["status"] == "partial" and total == summary["read_bytes"] and calls
    proof, = report["lvm_assemblies"]
    info = proof["thin"]
    assert proof["lv"] == name and info["origin"] == "base" and info["device_id"] == device
    assert info["device_root"] == roots[device] and info["chunk"] == PE
    assert info["declared_mappings"] == info["observed_mappings"] == len(table)
    assert info["unknown_logical_blocks"] == info["unverified_allocations"] == 0
    assert len(report["assemblies"]) == 1
    losses, rebuilt, zero = coverage(shift, len(image), table, level, layout, chunk, absent, faults)
    assert losses == ([] if mode in ("whole", "other") else [(chosen-shift, chosen-shift+n)])
    assert rebuilt and bool(zero) == (len(table)*PE < len(image)+PE)
    assert report["coverage"]["offset"] == shift and report["coverage"]["length"] == len(image)
    compare(job.root, report, image, losses, rebuilt=rebuilt, zero=zero, read_offset=shift)

    # Same logical image, gaps and policy, with the entire storage stack removed.
    damage = [v for a, b in losses for v in ("--gap", f"{a+shift}:{b-a}")]
    raw = b"P"*shift+image+b"T"*(PE-shift)
    flat, payloads = flat_job(exe, raw, *options, *damage, live=False)
    assert payloads == parts
    visible, holes = expected(known, refs, named, mode, cluster)
    methods, units = set(), 0
    if visible:
        assert signature(report) == signature(flat)
        objects = verify(report, parts, visible, holes, has_name=mode != "record")
        verify(flat, payloads, visible, holes, has_name=mode != "record")
        context = spec, table, positions[device], level, layout, chunk, absent, faults
        methods, units = check_map(objects, mixed, residents, shift, cluster, context)
        count = sum(1+int(32 in mixed[key]) for key in set(mixed) & visible.keys())
        assert units == count-int(mode == "compressed")
        assert ("parity-unavailable" in methods) == (mode == "literal")
    else:
        for r in (report, flat):
            assert not parts and not r.get("candidates") and not r.get("receipts")
            assert any("attribute list" in item["reason"] for item in r["filesystems"][0]["issues"])
    if mode in ("literal", "compressed") and name == "prior":
        check_selection(exe, root, spec, options, objects["s16"], visible["s16"], holes)
    if mode == "literal" and name == "later" and cluster == 1024:
        resume(exe, root, spec, options, report, parts)
    assert fingerprint(spec) == before
    print("IT03b complete", cluster, level, layout, name, mode, len(visible), len(parts),
          summary["written"], units, rebuilt, zero, sum(b-a for a, b in losses),
          dropped, total, calls, ",".join(sorted(methods)) or "-", flush=True)


CASES = ((4096, 513, 6, 2, 16384), (512, 79, 5, 3, 4096),
         (1024, 127, 6, 18, 8192), (2048, 301, 6, 10, 4096))


def main(exe):
    for cluster, shift, level, layout, chunk in CASES:
        with TemporaryDirectory() as td:
            root = Path(td)
            source = fixture(root, cluster, shift, cluster < 2048)
            cells = encode(source[-1][-1], level, layout, level-2, chunk)
            for name in NAMES[1:]:
                for mode in ("whole", "literal", "compressed", "record", "listing", "other"):
                    def run():
                        with TemporaryDirectory(dir=root) as folder:
                            exercise(exe, Path(folder), source, cells, cluster, shift, level, layout, chunk, name, mode)
                    complete_copy(run)


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    main(parser.parse_args().exe.resolve(strict=True))

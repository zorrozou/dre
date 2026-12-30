"""XF03k. Split retirement with the middle of one extent still live."""
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from restart import Job, snapshot
from xfsattrleaf import edit
from xfsblockaliases import record
from xfsdevices import CURRENT_XFS, require_lab, seal_xlog, write_at
from xfsthin_stack import OPTIONS, SHARED, UNIT, geometry, resume, timeline


def spec(src, gap=None):
    item = dict(id="volume", path=str(src))
    if gap is not None:
        item["gaps"] = [dict(offset=gap, length=1)]
    return dict(members=[item], target=item["id"])


def task(exe, root, doc):
    return Job(exe, None, root, doc, ("--driver", "xfs"))


def read(job, *args):
    p = job.plan(*args)
    result = job.call("run", p)
    report = job.report(p)
    assert report["summary"] == result
    return report, job.files(p, report)


def verify(report, bodies, layout, previous=False):
    truth, main, shared, retained = layout
    by_id = {c["file"]["key"]["object"]: c for c in report["candidates"]}
    before = {retained} if truth[main][2] else {main, retained}
    assert set(by_id) == (before if previous else set(truth)), set(by_id)
    assert len(report["candidates"]) == len(by_id)
    for obj, c in by_id.items():
        pos, original, deleted, names = truth[obj]
        items = [(r["logical"]["offset"], b)
                 for r, b in zip(report["receipts"], bodies, strict=True)
                 if r["candidate_id"] == c["id"]]
        assert c["file"]["status"] == ("deleted" if deleted else "live")
        assert {s["path"] for s in c["file"]["links"]} == names
        assert all(bool(s.get("proven")) != deleted for s in c["file"]["links"])
        if obj == main and deleted:
            assert any(x["check"] == "XFS linked core retirement" for x in c["file"]["evidence"])
        if obj != shared:
            assert items == [(0, original)]
            continue
        assert items == [(0, SHARED[:UNIT]), (2*UNIT, SHARED[2*UNIT:])]
        assert c["readable"] == 2*UNIT and c["grade"] == "partial"
        assert [(p["state"], p["offset"], p["length"]) for p in c["content"]] == [
            ("data", 0, UNIT), ("missing", UNIT, UNIT), ("data", 2*UNIT, UNIT)]
        mid = c["content"][1]
        assert not any(mid.get(k) for k in ("source_id", "mapping", "derivation", "physical"))
        witness, = [x for x in c["file"]["evidence"] if x["check"] == "XFS shared retirement"]
        assert witness["result"] == "corroborated" and "inode "+retained in witness["reason"]
    return by_id


def upgrade(exe, previous, root, doc, layout):
    job = task(previous, root, doc)
    report, data = read(job, *OPTIONS)
    verify(report, data, layout, previous=True)
    old = job.plan("--list-only", "--save-index", *OPTIONS[:2])
    key = job.call("run", old)["index_id"]
    saved = job.preserve(old)
    job.exe = exe
    assert old["filesystems"] == [dict(name="xfs", version="38")]
    new = job.plan("--list-only", "--save-index", *OPTIONS[:2])
    assert new["filesystems"] == [dict(name="xfs", version=CURRENT_XFS)]
    job.call("resume", old, fail=True)
    stale = job.plan("--from-index", key, *OPTIONS[:3])
    job.call("run", stale, fail=True)
    assert not snapshot(job.output(stale))
    job.exe = previous
    assert job.preserve(old) == saved
    job.call("run", new, fail=True)
    print("old XFS", len(report["candidates"]), len(data), sum(map(len, data)), flush=True)


def check(exe, previous, root, name, views, refs):
    image = views[name]
    layout = geometry(views, refs, name)
    truth, main, shared, retained = layout
    src = root/"image"
    src.write_bytes(image)
    src.chmod(0o400)
    doc = spec(src)
    if previous:
        upgrade(exe, previous, root/"upgrade", doc, layout)
    job = task(exe, root/"task", doc)
    report, bodies = read(job, *OPTIONS)
    ids = verify(report, bodies, layout)
    listed = job.plan("--list-only", "--save-index", *OPTIONS[:2])
    key = job.call("run", listed)["index_id"]
    saved = job.preserve(listed)
    args = ("--from-index", key, *OPTIONS[:3])
    reused, same = read(job, *args)
    assert reused["summary"]["reused_index"] == key and same == bodies
    assert ids == verify(reused, same, layout)
    for flag, value in (("--object", shared), ("--candidate", ids[shared]["id"])):
        _, selected = read(job, *args, flag, value)
        assert selected == [SHARED[:UNIT], SHARED[2*UNIT:]]
    _, denied = read(job, *args, "--object", shared, "--directory", "project")
    assert not denied
    _, standard = read(job, "--object", shared)
    assert not standard
    assert job.preserve(listed) == saved
    print("XF03k held", name, len(ids), len(bodies), sum(map(len, bodies)), 2*UNIT, UNIT, flush=True)
    if name == "later":
        resume(exe, root, doc, report, bodies, tag="XF03k")
        faults(exe, root, src, image, layout, ids[shared])
        alias_faults(exe, root, src, image, layout, ids)
    assert src.read_bytes() == image


def faults(exe, root, src, image, layout, candidate):
    truth, main, shared, retained = layout
    checked = 0

    def deny(doc):
        nonlocal checked
        job = task(exe, root/("change-"+str(checked)), doc)
        report, data = read(job, *OPTIONS)
        names = {c["file"]["key"]["object"] for c in report.get("candidates") or []}
        assert main in names and shared not in names, (checked, names)
        assert truth[main][1] in data and SHARED[:UNIT] not in data and SHARED[2*UNIT:] not in data
        checked += 1

    for obj, fields in ((shared, (95, 119, 151, 178, 190, 208)), (retained, (95, 119, 151, 190))):
        at = int(obj)*512
        before = image[at:at+512]
        assert before[:2] == b"IN" and int.from_bytes(before[152:160], "big") == int(obj)
        deny(spec(src, at+177))
        with edit(src, at, before, 100, 1, False, checksum=100):
            deny(spec(src))
        for pos in fields:
            with edit(src, at, before, pos, checksum=100):
                deny(spec(src))
    link, = candidate["file"]["links"]
    core_faults(src, int(shared), link["name_change"], 0, lambda: deny(spec(src)))
    print("XF03k isolated", checked, flush=True)


def core_faults(src, number, event, expected, deny):
    # Recompute CRC with the sector cycle words in place.
    at, raw, decoded, physical = record(src, int(event["changed"]))
    token = number.to_bytes(8, "little")
    starts = [i for i in range(512, len(raw)-56)
              if decoded[i:i+2] == b"\x3b\x12" and decoded[i+16:i+24] == token]
    first, = starts
    core = first+56+12
    assert decoded[core:core+2] == b"NI" and decoded[core+152:core+160] == token
    assert int.from_bytes(decoded[core+16:core+20], "little") == expected
    seal = seal_xlog(raw)
    for point, mask in ((first+4, 1), (core+16, 1), (core+16, 2), (core+56, 1), (core+92, 1), (core+144, 1)):
        changed = bytearray(raw)
        changed[physical(point)] ^= mask
        seal(changed)
        try:
            write_at(src, at, changed)
            deny()
        finally:
            write_at(src, at, raw)


def alias_faults(exe, root, src, image, layout, original):
    truth, main, shared, retained = layout
    target = original[main]["file"]
    total = 0

    def deny():
        nonlocal total
        job = task(exe, root/("alias-change-"+str(total)), spec(src))
        report, data = read(job, *OPTIONS)
        names = {c["file"]["key"]["object"] for c in report["candidates"]}
        assert names == {shared, retained}, (total, names)
        assert sorted(data) == sorted([SHARED[:UNIT], SHARED[UNIT:2*UNIT], SHARED[2*UNIT:]])
        total += 1

    number = int(main)
    offset = number*512
    slot = image[offset:offset+512]
    for at in (95, 119, 151, 178, 190, 208):
        with edit(src, offset, slot, at, checksum=100):
            deny()
    links = {l["path"]: l["name_change"] for l in target["links"]}
    assert set(links) == truth[main][3]
    # These changes preserve the log CRC including the sector cycle
    # words. Every other inode and the other two pieces stay readable.
    for name, event in links.items():
        expected = {"project/report": 3, "project/alias": 2, "project/copy": 1, "project/renamed": 0}
        core_faults(src, number, event, expected[name], deny)
    print("XF03k aliases", total, flush=True)


if __name__ == "__main__":
    require_lab()
    binary = Path(sys.argv[1]).resolve(strict=True)
    older = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
    with timeline("XF03k",held=True) as (samples, metadata):
        for phase in ("later", "base"):
            with TemporaryDirectory() as folder:
                check(binary, older, Path(folder), phase, samples, metadata)

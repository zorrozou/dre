"""XF06m. A delayed chunk completion paired with a separate pending free."""
import argparse
from pathlib import Path
import struct

from xfsdatareleased import check_content, originals, upgrade
from xfsdeferred import Frame
from xfsdevices import create, listing, require_lab, retained_case, spec, trial, write_at
from xfsfragmented import JOIN
from xfslogspan import num, records
from xfsreleased import historical, numbers, restart
from xfsreservations import BOTH


def append(row, kind, key, block, count):
    # These are fixture identifiers. The parser must never use one as an
    # object number or as an identity across unrelated transactions.
    item = struct.pack("<HHIQQII", kind, 1, 1, key, block, count, 0)
    at = row.last
    assert at+56 <= len(row.data)
    row.data[at+44:at+56] = row.data[at:at+12]
    struct.pack_into(">IIBBH", row.data, at, row.ops[0][0], 32, 0x69, 0, 0)
    row.data[at+12:at+44] = item
    initial, = struct.unpack_from("<I", row.data, 36)
    struct.pack_into("<I", row.data, 36, initial+1)
    row.last += 44
    row.added += 1
    row.free.append((at+12, item))


def choose(root, truth, absent):
    # Look for three independent commits before invoking either binary.
    # Use a real file extent released by commit three for the second pair.
    full = sorted(runs[0][1]//4096 for runs, _ in truth.values() if len(runs) == 1)
    rows = []
    chosen = None
    for entry in records(root):
        row = Frame(entry)
        for _, item in row.free:
            if len(item) == 32:
                block, length = struct.unpack_from("<QI", item, 16)
                if length == 8 and block*8 in absent:
                    return None
        if chosen:
            continue
        rows = rows[-2:]+[row]
        if len(rows) != 3 or not all(f.space() for f in rows):
            continue
        first, middle, last = rows
        if (num(last.raw, 36) != middle.sector or num(middle.raw, 36) != first.sector
                or middle.last+100 > len(middle.data)):
            continue
        if not (first.cancel and middle.ranges() and last.ranges()):
            continue
        free = lambda f, p, n: any(a <= p and p+n <= a+m for a, m in f.ranges())
        other = next((p for p in full if free(last, p, 18)
                      and not any(p < a+n and a < p+18 for a, n in middle.ranges())), None)
        if other is None:
            continue
        for number in sorted(first.cancel):
            group = set(range(number, number+64))
            home = number//8
            if number%64 or number+32 not in first.cancel or not group <= absent:
                continue
            if not all(free(f, home, 8) for f in rows) or not first.hold(home):
                continue
            append(first, 0x1236, 71, home, 8)
            append(middle, 0x1237, 71, home, 8)
            append(middle, 0x1236, 82, other, 18)
            append(last, 0x1237, 82, other, 18)
            chosen = rows, group
            break
    return chosen


def exercise(exe, previous, root, truth, indexed, rows, group):
    image = root/"image"
    doc = spec(root, None)
    absent = set(truth)-indexed
    for frame in rows:
        write_at(image, frame.pos, frame.packed())
    r, bodies = trial(exe, root, doc, *JOIN)
    check_content(r, bodies, absent, truth)
    by_id = historical(r, bodies, "main")
    stamps = [f"{(1<<32)+f.sector:016x}" for f in rows]
    seen = set()
    for obj in r["candidates"]:
        notes = {e["check"]: e for e in obj["evidence"]}
        if "XFS shared completion" not in notes:
            continue
        for check, times in (("XFS deferred chunk release", stamps[:2]),
                             ("XFS shared completion", stamps[1:])):
            note = notes[check]
            assert note["result"] == "corroborated" and all(t in note["reason"] for t in times)
        seen.add(int(obj["file"]["key"]["object"]))
    assert seen == group
    full, parts = trial(exe, root, doc, *BOTH)
    check_content(full, parts, set(truth), truth)
    print("XF06m complete", len(indexed), len(absent), len(parts), sum(map(len, parts)), len(group), flush=True)
    if previous:
        old, data = trial(previous, root, doc, *BOTH)
        check_content(old, data, set(truth)-group, truth)
        print("XF06m prior", len(data), sum(map(len, data)), flush=True)
        upgrade(exe, previous, root, doc, truth, set(truth)-group, old="33", tag="XF06m")
    selected = next(n for n in sorted(group) if len(truth[n][0]) > 1)
    restart(exe, root, doc, r, by_id, "main", options=JOIN, tag="XF06m", selected=selected)
    conflicts(exe, root, rows, absent-group)
    restored, data = trial(exe, root, doc, *JOIN)
    check_content(restored, data, absent, truth)
    print("XF06m restored", len(data), sum(map(len, data)), flush=True)


def conflicts(exe, root, rows, untouched):
    image = root/"image"
    doc = spec(root, None)

    def refuse():
        report = listing(exe, root, doc, "--method", "released")
        assert numbers(report) == untouched, (len(numbers(report)), len(untouched))

    changes = 0
    for frame in rows:
        for at, _ in frame.free:
            for edit in (0, 4, 8, 16, 24, 28):
                try:
                    offset = at-frame.free[0][0]+edit
                    write_at(image, frame.pos, frame.packed(offset))
                    refuse()
                    changes += 1
                finally:
                    write_at(image, frame.pos, frame.packed())
    # Matching but wrong second intent and completion. Point both at the
    # home, at the superblock, or reuse the original pair's identifier.
    _, middle, last = rows
    home, = struct.unpack_from("<Q", middle.free[0][1], 16)
    other, = struct.unpack_from("<Q", last.free[0][1], 16)
    first_id, = struct.unpack_from("<Q", middle.free[0][1], 8)
    next_id, = struct.unpack_from("<Q", last.free[0][1], 8)
    for key, block, length in ((next_id, home, 8), (next_id, home-1, 3),
                               (first_id, other, 18), (next_id, 0, 1)):
        try:
            for frame in (middle, last):
                at, _ = frame.free[-1]
                struct.pack_into("<QQI", frame.data, at+8, key, block, length)
                write_at(image, frame.pos, frame.packed())
            refuse()
            changes += 1
        finally:
            for frame in (middle, last):
                at, item = frame.free[-1]
                frame.data[at:at+32] = item
                write_at(image, frame.pos, frame.packed())
    assert changes == 28
    print("XF06m inconsistent", changes, len(untouched), flush=True)


def main(exe, previous):
    for attempt in range(1, 7):
        with retained_case("xdeferred") as tmp:
            root = Path(tmp)
            create(root, "xdeferred")
            truth, indexed = originals(root, True)
            assert len(indexed) == 59 and len(truth) == 240
            choice = choose(root, truth, set(truth)-indexed)
            if choice:
                print("qualified three commits", attempt, flush=True)
                exercise(exe, previous, root, truth, indexed, *choice)
                return
    raise AssertionError("no adjacent space images with room for all four items")


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    args = parser.parse_args()
    main(args.exe.resolve(strict=True), args.previous)

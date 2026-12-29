"""XF06k. Split inode chunk retirement on disposable, unmounted lab inputs."""
import argparse
from pathlib import Path
import struct

from xfsdatareleased import check_content, originals, upgrade
from xfsdevices import create, listing, require_lab, retained_case, seal_xlog, spec, trial, write_at
from xfsfragmented import JOIN
from xfslogspan import num, records
from xfsreleased import historical, numbers, restart
from xfsreservations import BOTH


class Frame:
    """An independent, single-frame transaction in the test generator."""
    def __init__(self, entry):
        self.pos, self.sector, self.raw, self.ops = entry
        self.data = bytearray(self.raw[512:])
        for i in range(0, len(self.data), 512):
            self.data[i:i+4] = self.raw[44+i//128:48+i//128]
        self.valid = (len(self.ops) >= 3 and self.ops[0][1] == 1
                      and self.ops[-1][1] == 2 and not any(o[1] for o in self.ops[1:-1])
                      and self.data[24:28] == b"NART")
        self.added = 0
        self.cancel = set()
        self.free = []
        self.buffers = {}
        if not self.valid:
            return
        i = 2
        while i < len(self.ops)-1:
            at, h = self.region(i)
            kind, count = struct.unpack_from("<HH", h)
            assert count > 0 and i+count < len(self.ops)
            if kind in (0x1236, 0x1237):
                self.free.append((at, h))
            if kind == 0x123c and h[4:8] == b"\x02\0\x20\0":
                self.cancel.add(int.from_bytes(h[8:16], "little"))
            elif kind == 0x123c and count == 2:
                address, page = self.region(i+1)
                magic = bytes(page[:4])
                if magic in (b"AB3B", b"AB3C", b"XAGF"):
                    self.buffers[magic] = (address, len(page))
            i += count
        self.last = self.ops[-1][2]

    def region(self, i):
        off = self.ops[i][2]
        return off+12, self.data[off+12:off+12+num(self.data, off+4)]

    def space(self):
        if not self.valid or self.free or self.last+12+44 > len(self.data):
            return False
        return set(self.buffers) == {b"AB3B", b"AB3C", b"XAGF"}

    def ranges(self):
        start, size = self.buffers[b"AB3B"]
        count = num(self.data, start+6, 2)
        if 56+count*8 > size:
            return []
        return [struct.unpack_from(">II", self.data, start+56+i*8) for i in range(count)]

    def hold(self, block):
        # Keep these eight blocks in use in just this commit. The following
        # commit already has the entire range free. Do not edit the file data.
        spans = []
        for start, length in self.ranges():
            end = start+length
            if start <= block and block+8 <= end:
                if start < block:
                    spans.append((start, block-start))
                if block+8 < end:
                    spans.append((block+8, end-block-8))
            else:
                spans.append((start, length))
        assert spans and sum(n for _, n in spans)+8 == sum(n for _, n in self.ranges())
        for name in (b"AB3B", b"AB3C"):
            start, size = self.buffers[name]
            if size < 56+len(spans)*8:
                return False
            ordered = spans if name == b"AB3B" else sorted(spans, key=lambda x: (x[1], x[0]))
            struct.pack_into(">H", self.data, start+6, len(spans))
            for k, row in enumerate(ordered):
                struct.pack_into(">II", self.data, start+56+k*8, *row)
        start, _ = self.buffers[b"XAGF"]
        struct.pack_into(">II", self.data, start+52, sum(n for _, n in spans), max(n for _, n in spans))
        return True

    def add(self, kind, block):
        assert self.space()
        item = struct.pack("<HHIQQII", kind, 1, 1, 71, block, 8, 0)
        at = self.last
        self.data[at+44:at+56] = self.data[at:at+12]
        struct.pack_into(">IIBBH", self.data, at, self.ops[0][0], 32, 0x69, 0, 0)
        self.data[at+12:at+44] = item
        struct.pack_into("<I", self.data, 36, len(self.ops)-2)
        self.added += 1
        self.free = [(at+12, item)]

    def packed(self, edit=None):
        out = bytearray(self.raw)
        body = bytearray(self.data)
        if edit is not None:
            off, _ = self.free[0]
            body[off+edit] ^= 1
        struct.pack_into(">I", out, 40, len(self.ops)+self.added)
        for i in range(0, len(body), 512):
            out[44+i//128:48+i//128] = body[i:i+4]
            body[i:i+4] = self.raw[512+i:516+i]
        out[512:] = body
        seal_xlog(self.raw)(out)
        return out


def choose(root, absent):
    # Only shape a pair if both transactions have their own checked space
    # images, a complete framing envelope and sufficient unused padding.
    before = shaped = None
    for entry in records(root):
        row = Frame(entry)
        # Keep the controlled trial to exactly one delayed group. Natural
        # occurrences are also covered by the separate unedited xreserve test.
        for _, item in row.free:
            if len(item) == 32:
                block, length = struct.unpack_from("<QI", item, 16)
                if length == 8 and block*8 in absent:
                    return None
        if shaped is None and before and row.space() and before.space() and num(row.raw, 36) == before.sector:
            for number in sorted(before.cancel):
                group = set(range(number, number+64))
                block = number//8
                if number%64 or number+32 not in before.cancel or not group <= absent:
                    continue
                if not all(any(a <= block and block+8 <= a+n for a, n in f.ranges())
                           for f in (before, row)):
                    continue
                if not before.hold(block):
                    break
                before.add(0x1236, block)
                row.add(0x1237, block)
                shaped = (before, row, group)
                break
        before = row
    return shaped


def positive(exe, previous, root, truth, indexed, group):
    doc = spec(root, None)
    absent = set(truth)-indexed
    r, bodies = trial(exe, root, doc, *JOIN)
    check_content(r, bodies, absent, truth)
    by_id = historical(r, bodies, "main")
    evidence = {}
    for obj in r["candidates"]:
        n = int(obj["file"]["key"]["object"])
        notes = [e for e in obj["evidence"] if e["check"] == "XFS deferred chunk release"]
        if notes:
            note, = notes
            assert note["result"] == "corroborated" and "matching completion" in note["reason"]
            evidence[n] = note["reason"]
    assert group == set(evidence) and len({evidence[n] for n in group}) == 1
    full, parts = trial(exe, root, doc, *BOTH)
    check_content(full, parts, set(truth), truth)
    print("XF06k complete", len(indexed), len(absent), len(parts), sum(map(len, parts)), len(group), flush=True)
    if previous:
        old, data = trial(previous, root, doc, *BOTH)
        was = numbers(old)
        check_content(old, data, was, truth)
        assert was == set(truth)-set(evidence)
        print("XF06k prior", len(was), len(set(evidence)), flush=True)
        upgrade(exe, previous, root, doc, truth, was, old="31", tag="XF06k")
    selected = next(n for n in sorted(group) if len(truth[n][0]) > 1)
    restart(exe, root, doc, r, by_id, "main", options=JOIN, tag="XF06k", selected=selected)
    return evidence


def exercise(exe, previous, root, truth, indexed, frames):
    first, second, group = frames
    image = root/"image"
    untouched = set(truth)-indexed-group
    for item in (first, second):
        write_at(image, item.pos, item.packed())
    evidence = positive(exe, previous, root, truth, indexed, group)
    for stamp in (first.sector, second.sector):
        assert f"{(1<<32)+stamp:016x}" in evidence[min(group)]
    for frame in (first, second):
        for edit in (0, 4, 8, 16, 24, 28):
            try:
                write_at(image, frame.pos, frame.packed(edit))
                report = listing(exe, root, spec(root, None), "--method", "released")
                assert numbers(report) == untouched, (edit, len(numbers(report)), len(untouched))
            finally:
                write_at(image, frame.pos, frame.packed())
    print("XF06k inconsistent", 12, len(untouched), flush=True)
    restored, data = trial(exe, root, spec(root, None), *JOIN)
    check_content(restored, data, set(truth)-indexed, truth)
    print("XF06k restored", len(data), sum(map(len, data)), flush=True)


def main(exe, previous):
    # Find usable frame padding before starting the test. Never retry a
    # failed recovery, negative case or byte comparison.
    for attempt in range(1,5):
        with retained_case("xdeferred") as tmp:
            root = Path(tmp)
            create(root, "xdeferred")
            truth, indexed = originals(root, True)
            assert len(indexed) == 59 and len(truth) == 240
            frames = choose(root, set(truth)-indexed)
            if frames is not None:
                print("XF06k qualified",attempt,flush=True)
                exercise(exe, previous, root, truth, indexed, frames)
                return
    raise AssertionError("no adjacent independent space images with room for a paired free")


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--previous", type=Path)
    args = parser.parse_args()
    main(args.exe.resolve(strict=True), args.previous)

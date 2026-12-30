"""XF07p. Bound log mutation targets to the operations a record declares."""
from pathlib import Path
import re
from struct import pack_into
import sys

from xfsaliases import PAYLOADS, check_report, references
from xfsblockaliases import operations, record
from xfsdevices import create, retained_case, require_lab, seal_xlog, spec, trial, write_at
from xfsleafnames import header


def synthetic():
    # The same signature can occur at a real operation, inside a
    # different operation's payload, or within sector padding.
    for index in (False, True):
        ref = bytearray(64)
        if index:
            ref[8:10] = b"\x3d\xf1"
        else:
            ref[:4] = b"XDD3"
        pack_into(">Q", ref, 48 if index else 40, 131)
        buf = bytearray(1024)
        pack_into(">I", buf, 0, 0xfeedbabe)
        pack_into(">I", buf, 40, 3)
        pos = 512
        ranges = []
        for value in (bytes(80)+ref, ref, b""):
            pack_into(">IIB", buf, pos, 713, len(value), 0x69)
            pos += 12
            ranges.append((pos, pos+len(value)))
            buf[pos:pos+len(value)] = value
            pos += len(value)
        buf[-80:-16] = ref
        assert operations(buf) == ranges
        assert header(buf, 131, index=index) == ranges[1]
        assert header(buf[:pos], 131, index=index) == ranges[1]
        assert buf.count(ref) == 3

        def rejected(data):
            try:
                header(data, 131, index=index)
            except (AssertionError, ValueError):
                return
            raise AssertionError("accepted ambiguous or invalid operation bounds")

        rejected(buf[:pos-1])
        for at in (40, 512, 516, 520, ranges[0][1]+8, ranges[-1][0]-8):
            copy = bytearray(buf)
            copy[at] ^= 128
            rejected(copy)
        for at in (ranges[0][0], ranges[1][0]):
            copy = bytearray(buf)
            copy[at:at+64] = ref if at == ranges[0][0] else bytes(64)
            rejected(copy)
    print("XF07p bounds", 2, 18, flush=True)


def padding(exe, root):
    image = root/"image"
    doc, ids = spec(root, None), references(root)
    def actual():
        r, bodies = trial(exe, root, doc, "--include-live")
        return check_report(r, bodies, ids, PAYLOADS, leaf=True)
    got = actual()
    witness, = [e for e in got["raw"]["file"]["evidence"]
                if e["check"] == "XFS linked versions" and "leaf1 directory observations" in e["reason"]]
    parent, = {int(link["parent"]) for link in got["raw"]["file"]["links"]}
    times = re.findall(r"(?:observations at|rename|unlink) ([0-9a-f]{16})", witness["reason"])
    for stamp in times[-3:]:
        at, body, buf, word = record(image, int(stamp, 16))
        if len(body)-len(buf) >= 64:
            break
    else:
        raise AssertionError("no room for a decoy in any of the three records")
    # Inject two different false headers only in spare bytes. Recompute
    # the record checksum on the private copy and restore it each time.
    for index in (False, True):
        start, end = header(buf, parent, index=index)
        assert end-start >= 64
        raw = bytearray(body)
        for i, byte in enumerate(buf[start:start+64], len(body)-64):
            raw[word(i)] = byte
        seal_xlog(body)(raw)
        try:
            write_at(image, at, raw)
            _, reread, active, _ = record(image, int(stamp, 16))
            assert reread == raw and active[512:] == buf[512:]
            assert header(active, parent, index=index) == (start, end)
            assert actual() == got
        finally:
            write_at(image, at, body)
        assert record(image, int(stamp, 16))[1] == body
    assert actual() == got
    print("XF07p padding", 2, len(got), sum(v["readable"] for v in got.values()), flush=True)


if __name__ == "__main__":
    require_lab()
    synthetic()
    with retained_case("xaliasleafheld") as work:
        create(work, "xaliasleafheld")
        padding(Path(sys.argv[1]).resolve(strict=True), work)

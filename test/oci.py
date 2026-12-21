"""OCI tar changesets created using a library independent of DRE."""
from pathlib import Path
import hashlib
import io
import os
import sys
import tarfile
import tempfile

from acceptance import digest
from overlay import check, merged_job


def archive(entries, fmt=tarfile.PAX_FORMAT):
    output = io.BytesIO()
    with tarfile.open(fileobj=output, mode="w:", format=fmt) as tf:
        for name, value in entries:
            h = tarfile.TarInfo(name)
            if isinstance(value, bytes):
                h.size = len(value)
                tf.addfile(h, io.BytesIO(value))
            else:
                kind, target = value
                h.type, h.linkname = kind, target
                tf.addfile(h)
    return output.getvalue()


def diff(exe, parts, *extra, omit=False, bad=-1, gap=None):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        layers, members, ports = [], [], []
        for i, blob in enumerate(parts):
            name = f"layer{i}"
            leg = f"file{i}"
            layer = dict(id=f"view{i}", member=name, root=".")
            spec = dict(id=leg, role="oci-tar")
            if blob is None:
                spec["missing_bytes"] = 10240
            else:
                p = root / leg
                p.write_bytes(blob)
                p.chmod(0o400)
                spec["path"] = str(p)
                if not omit:
                    layer["diff_id"] = "sha256:" + ("0"*64 if i == bad else digest(blob))
                if gap is not None and i == gap[0]:
                    spec["gaps"] = [dict(offset=gap[1], length=gap[2])]
            members.append(spec)
            layers.append(layer)
            ports.append(dict(id=name, view=leg, role="oci-tar"))
        order = dict(format="dre-overlay/1", mode="oci", layers=layers)
        return merged_job(exe, order, members, ports, *extra)


def main(exe):
    if os.environ.get("DRE_REMOTE_LAB") != "1" or os.getuid() == 0:
        raise SystemExit("Requires isolated non-root remote lab")
    body = hashlib.shake_256(b"payload").digest(11923)
    old = [("etc/unchanged", body), ("etc/target", b"before"), ("etc/lost", b"removed"),
           ("tree/private", b"down"), ("protected", b"covered by symlink"),
           ("other/a", b"deleted by replacement dir"), ("keep", b"only in lower"),
           ("empty", b"")]
    base = archive(old, tarfile.USTAR_FORMAT)
    long_path = "docs/"+"n"*130
    fresh = [("./etc/.wh.lost", b""), ("etc/target", b"after"),
             ("etc/hard", (tarfile.LNKTYPE, "etc/target")),
             ("tree/new", b"local"), ("tree/.wh..wh..opq", b""),
             ("other/b", b"newchild"), (".wh.other", b""), ("etc/.wh.target", b""),
             ("protected", (tarfile.SYMTYPE, "../../unreadable-target")),
             (long_path, b"long"), ("emptydir/", (tarfile.DIRTYPE, ""))]
    top = archive(fresh)
    wanted = {k:digest(v) for k,v in {
        "etc/unchanged":body, "etc/target":b"after", "etc/hard":b"after",
        "tree/new":b"local","other/b":b"newchild","keep":b"only in lower",
        "empty":b"",long_path:b"long"}.items()}
    for part in (top, archive(fresh[::-1]), archive(fresh, tarfile.GNU_FORMAT)):
        r, outputs = diff(exe, [part, base])
        paths = check(r, outputs, wanted)
        assert len(outputs) == 7
        assert paths["etc/target"]["id"] == paths["etc/hard"]["id"]
        for candidate in paths.values():
            assert any(x["check"] == "OCI DiffID" and x["result"] == "passed"
                       for x in candidate["evidence"])
        physical = paths["etc/unchanged"]["content"][0]
        assert physical["source_id"] == "file1" and physical["physical"] == base.index(body)
    check(*diff(exe, [top, base], "--directory", "tree"), {"tree/new":digest(b"local")})
    check(*diff(exe, [base]), {k:digest(v) for k,v in old})
    # Header damage fails the whole higher inventory. A payload gap without
    # a declared digest permits exact fragments, never the hidden old name.
    changed = bytearray(top)
    changed[1] ^= 1
    for data, opts in [
        (top, dict(bad=0)), (None, {}), (bytes(changed), dict(omit=True)),
        (top, dict(gap=(0, top.index(b"after")+2, 1))),
        (top, dict(omit=True, gap=(0, 34, 1))),
    ]:
        r, out = diff(exe, [data, base], "--allow-partial", **opts)
        assert not out and r["filesystems"][0]["status"] == "partial"
    r, out = diff(exe, [top, base], "--allow-partial", omit=True,
                  gap=(1, base.index(body)+3100, 13))
    damaged, = [x for x in r["candidates"] if x["grade"] == "partial"]
    assert damaged["readable"] == len(body)-13
    assert sorted(zip([p["logical"]["offset"] for p in r["receipts"]
                       if p["candidate_id"] == damaged["id"]],
                      [out[j] for j,p in enumerate(r["receipts"])
                       if p["candidate_id"] == damaged["id"]])) == [(0, body[:3100]), (3113, body[3113:])]
    assert b"before" not in out and b"removed" not in out
    for bad in [
        [("../out", b"x")], [("/abs", b"x")], [("a", b"a"), ("./a", b"b")],
        [("a", (tarfile.LNKTYPE, "a"))], [("bad", (tarfile.LNKTYPE, "keep"))],
        [("a", (tarfile.SYMTYPE, "dest")), ("a/file", b"escape")],
        [(".wh.", b"")], [(".wh.important", b"invalid")],
        [("a", (tarfile.LNKTYPE, "b")), ("b", (tarfile.LNKTYPE, "a"))],
    ]:
        r, out = diff(exe, [archive(bad), base])
        assert not out and r["filesystems"][0]["status"] == "partial", bad
    print("OCI uncompressed USTAR, PAX, GNU, 8 names 7 bodies, optional DiffID, "
          "hole of 13 bytes, header loss and 9 unsafe inputs passed", flush=True)


if __name__ == "__main__":
    main(sys.argv[1])

"""Exercise ET08w diagnostics using only freshly generated ext4 test data."""
from copy import deepcopy
from hashlib import sha256
import gzip
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from unittest.mock import patch

from directory_file_history import FILES, HISTORY, check_names, exercise, make
from xfsdevices import require_lab


def rejected(data, truth, report):
    try:
        check_names(2048, data, truth, report)
    except AssertionError as exc:
        assert str(exc).startswith("ext4 file history ")
        return json.loads(str(exc).removeprefix("ext4 file history ")), exc.__notes__
    raise AssertionError("the inconsistent sample was accepted")


def run(exe, root):
    data, truth = make(2048, "removed-files")
    good, _ = exercise(exe, data, HISTORY, FILES, live=False)
    with patch.dict(os.environ, DRE_EXT4_EVIDENCE=str(root)):
        check_names(2048, data, truth, good)
        assert not list(root.iterdir())
        for defect in ("missing", "duplicates", "extra", "status"):
            report = deepcopy(good)
            rows = report["entries"]
            if defect == "missing":
                rows.pop()
            if defect == "duplicates":
                rows.append(rows[0])
            if defect == "extra":
                rows.append(dict(rows[0], name_hex=b"unrelated".hex()))
            if defect == "status":
                report["status"] = "partial"
            fields, notes = rejected(data, truth, report)
            assert all(fields[k] == int(k == defect) for k in ("missing", "extra", "duplicates"))
            assert fields["status"] == report["status"] and fields["expected"] == 145
            assert fields["entries"] == len(rows) and len(fields["commits"]) >= 2
            note, = notes
            assert note.startswith("Saved synthetic evidence in ext4-names-2048-")
            folder = root/note.split()[-1]
            assert not folder.is_symlink() and folder.stat().st_mode & 0o077 == 0
            summary = json.loads((folder/"summary.json").read_bytes())
            hashes = summary.pop("sha256")
            assert fields == summary
            values = {}
            for name in ("image", "truth.json", "report.json"):
                with gzip.open(folder/(name+".gz")) as f:
                    raw = f.read()
                assert sha256(raw).hexdigest() == hashes[name]
                if name == "image":
                    assert raw == data
                else:
                    values[name] = json.loads(raw)
            assert values["report.json"] == report
            assert {(i, p, bytes.fromhex(n)) for i, p, n in values["truth.json"]} == truth
        assert len(list(root.iterdir())) == 4
        public, alias = root/"public", root/"link"
        public.mkdir()
        public.chmod(0o755)
        alias.symlink_to(root)
        for bad in (public, alias, Path(".")):
            with patch.dict(os.environ, DRE_EXT4_EVIDENCE=str(bad)):
                fields, notes = rejected(data, truth, report)
                assert fields["status"] == "partial"
                assert notes == ["Synthetic evidence not saved: ValueError"]
        assert len(list(root.iterdir())) == 6 and not list(public.iterdir())
        print("ET08x evidence 4 3 145", flush=True)


if __name__ == "__main__":
    require_lab()
    with TemporaryDirectory() as tmp:
        run(Path(sys.argv[1]).resolve(strict=True), Path(tmp))

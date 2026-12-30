"""GA01b. Check independently created archives and a known local host copy."""
from io import BytesIO
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
import zipfile

from build_matrix import TARGETS, content, output_name, smoke, verify
from lab_bundles import (MANIFEST, NOTE, archive_name, checked, command, create, digest,
                         encode, notice_key, read_file)


def main(batch):
    # This test owns a fresh local batch. Received packages only go
    # through the read-only check, which never invokes their programs.
    pin = content(batch/MANIFEST)
    obj = verify(batch, pin)
    host = obj["host"]
    script = Path(__file__).with_name("lab_bundles.py").resolve()
    with TemporaryDirectory() as td:
        root = Path(td)
        a, b = root/"first copy", root/"second copy"
        cmd = [sys.executable, script, "make", batch, pin, a]
        lines = subprocess.check_output(cmd, timeout=120).decode().splitlines()
        actual = create(batch, pin, b)
        assert lines == ["GA01b archive "+t+" "+archive_name(t)+" "+actual[t] for t in TARGETS]
        assert len(set(actual.values())) == len(TARGETS)
        rejected = 0

        def reject(call, *args):
            nonlocal rejected
            try:
                call(*args)
            except (AssertionError, ValueError, KeyError, OSError, zipfile.BadZipFile):
                rejected += 1
                return
            raise AssertionError("unexpected package acceptance")

        reject(create, batch, pin, a)
        reject(create, batch, "0"*64, root/"bad")
        assert not (root/"bad").exists()
        link = root/"symlink"
        link.symlink_to(a/archive_name(host))
        reject(read_file, link)
        protected = root/"keep"
        protected.write_bytes(b"preserved")
        for target in TARGETS:
            first = a/archive_name(target)
            raw = read_file(first)
            assert raw == read_file(b/archive_name(target))
            valid, exe = checked(raw, target, pin, actual[target])
            assert valid == obj and exe == read_file(batch/output_name(target))
            result = subprocess.check_output([sys.executable, script, "check", first, target, pin, actual[target]],
                                             cwd=root, timeout=60).decode().split()
            assert result == ["GA01b", "verified", target, str(len(exe)), digest(exe), str(len(obj["notice_files"]))]
            other = TARGETS[(TARGETS.index(target)+1) % len(TARGETS)]
            reject(checked, raw, target, pin, actual[other])
            reject(checked, raw, target, "0"*64, actual[target])
            reject(checked, raw, other, pin, actual[target])
            reject(checked, raw[:-1], target, pin, actual[target])
            reject(checked, raw+b"suffix", target, pin, digest(raw+b"suffix"))
            with zipfile.ZipFile(BytesIO(raw)) as archive:
                parts = {row.filename: archive.read(row) for row in archive.infolist()}
            # Even when given the modified archive digest, the independent
            # inventory pin and canonical representation must still hold.
            def reject_layout(items):
                damaged = encode(items, target)
                reject(checked, damaged, target, pin, digest(damaged))

            for key in (MANIFEST, NOTE, command(target), notice_key(next(iter(obj["notice_files"])))):
                copy = dict(parts)
                original = copy.pop(key)
                reject_layout(copy)
                copy[key] = bytes([original[0] ^ 1])+original[1:]
                reject_layout(copy)
            for name in ("other", "../keep", command(target).upper()):
                reject_layout({**parts, name: b"extra"})
            # Permission changes on an otherwise untouched executable.
            modified = bytearray(raw)
            with zipfile.ZipFile(BytesIO(raw)) as archive:
                offset = archive.start_dir
                for item in archive.infolist():
                    assert raw[offset:offset+4] == b"PK\x01\x02"
                    if item.filename == command(target):
                        modified[offset+40] ^= 1
                        break
                    offset += 46+len(item.filename.encode())
                else:
                    raise AssertionError("program missing")
            reject(checked, modified, target, pin, digest(modified))
            assert protected.read_bytes() == b"preserved"
            if target == host:
                installed = root/"host program"
                with installed.open("xb") as out:
                    out.write(exe)
                installed.chmod(0o500)
                assert content(installed) == content(batch/output_name(host))
                assert smoke(installed, root) == obj["host_registry"]
        for folder in a, b:
            assert {path.name for path in folder.iterdir()} == set(map(archive_name, TARGETS))
            assert all(content(folder/archive_name(t)) == actual[t] for t in TARGETS)
        assert verify(batch, pin) == obj and rejected == 3+len(TARGETS)*17
        print("GA01b copies", len(TARGETS), rejected, len(obj["notice_files"]), host, 2, flush=True)


if __name__ == "__main__":
    if not __debug__ or os.geteuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("run with a private, newly built lab batch")
    main(Path(sys.argv[1]).absolute())

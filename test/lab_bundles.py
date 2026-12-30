"""GA01b. Reproducible single-target lab bundles. No installer or release."""
import argparse
from hashlib import sha256
from io import BytesIO
import os
from pathlib import Path
import stat
import zipfile

from build_matrix import TARGETS, manifest_data, notices, output_name, run, verify


if not __debug__:
    raise RuntimeError("the lab verifier requires assertions")

LIMIT = 128 << 20
MANIFEST = "builds.json"
NOTE = "LAB.txt"


def digest(data):
    return sha256(data).hexdigest()


def read_file(path, limit=LIMIT):
    # The builder works on a private snapshot. Read the same descriptor
    # throughout, refuse non-regular inputs and bound the bytes returned.
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, "rb") as stream:
        entry = os.fstat(stream.fileno())
        assert stat.S_ISREG(entry.st_mode) and 0 < entry.st_size <= limit
        data = stream.read(entry.st_size+1)
        assert len(data) == entry.st_size
    return data


def command(target):
    assert target in TARGETS
    return "dre.exe" if target.startswith("windows/") else "dre"


def archive_name(target):
    return output_name(target).removesuffix(".exe")+"-lab.zip"


def label(target, pin):
    exe = command(target)
    return (
        f"DRE laboratory build for {target}\n"
        f"Build inventory SHA-256 {pin}\n"
        "Use the recorded build and archive hashes from an independent source.\n"
        "This bundle contains one target. The inventory covers its whole batch.\n"
        "The native execution field applies only to the recorded build host.\n"
        "Do not distribute this test build. License and release review are pending.\n"
        "After checking the program, run these in a private lab workspace.\n"
        f"  {exe} capabilities --details\n"
        f"  {exe} selftest\n"
        f"  {exe} selftest --work <separate-write-directory>\n"
        "Keep every source read-only. Preserve previous binaries and jobs separately.\n"
        "Recreate incompatible plans and indexes before starting a new job.\n"
    ).encode()


def notice_key(name):
    assert name.isascii() and name.startswith(("go/", "package/", "project/"))
    for part in name.split("/"):
        assert part not in ("", ".", "..") and not part.endswith((".", " "))
        assert all(c.isalnum() or c in "._-+" for c in part)
    return "notices/"+name


def notice_contents(obj):
    root = Path.cwd()
    go = Path(run("go", "env", "GOROOT").decode().strip())
    assert notices(go, obj["toolchain"], root) == obj["notice_files"]
    files = {}
    for name, expected in obj["notice_files"].items():
        key = notice_key(name)
        purpose, relative = name.split("/", 1)
        directory = {"go": go, "package": Path("/usr/share/doc"), "project": root}[purpose]
        # Some distributions install GOROOT/src under a separate share.
        # Use only the two vendor trees already inventoried by GA01a.
        if purpose == "go" and relative.startswith("src/"):
            base, = [v for v in ("src/vendor", "src/cmd/vendor") if relative.startswith(v+"/")]
            directory, relative = go/base, relative[len(base)+1:]
        path = directory/relative
        assert path.resolve().is_relative_to(directory.resolve())
        data = read_file(path, 4 << 20)
        assert digest(data) == expected
        files[key] = data
    return files


def encode(parts, target):
    assert len(parts) <= 256 and sum(map(len, parts.values())) <= LIMIT
    content = BytesIO()
    with zipfile.ZipFile(content, "w", allowZip64=False) as archive:
        for name, data in sorted(parts.items()):
            info = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            info.create_system = 3
            mode = 0o755 if name == command(target) else 0o644
            info.external_attr = (stat.S_IFREG | mode) << 16
            archive.writestr(info, data, compress_type=zipfile.ZIP_STORED)
    raw = content.getvalue()
    assert len(raw) <= LIMIT
    return raw


def checked(raw, target, pin, archive_pin):
    """Only inspect bytes after validating the independently held digest."""
    assert 0 < len(raw) <= LIMIT and digest(raw) == archive_pin
    with zipfile.ZipFile(BytesIO(raw)) as archive:
        rows = archive.infolist()
        assert 3 <= len(rows) <= 256 and sum(r.file_size for r in rows) <= LIMIT
        assert len(rows) == len({r.filename.casefold() for r in rows})
        for row in rows:
            assert row.compress_type == zipfile.ZIP_STORED and row.file_size == row.compress_size
            assert stat.S_ISREG(row.external_attr >> 16) and row.file_size > 0
        assert archive.getinfo(MANIFEST).file_size <= 4 << 20
        obj = manifest_data(archive.read(MANIFEST), pin)
        names = {MANIFEST, NOTE, command(target), *map(notice_key, obj["notice_files"])}
        assert names == set(archive.namelist())
        parts = {row.filename: archive.read(row) for row in rows}
    assert parts[NOTE] == label(target, pin)
    for name, expected in obj["notice_files"].items():
        assert digest(parts[notice_key(name)]) == expected
    exe = parts[command(target)]
    item = obj["artifacts"][TARGETS.index(target)]
    assert len(exe) == item["bytes"] and digest(exe) == item["sha256"]
    # Also compare headers, executable bits, entry order and exact end.
    assert encode(parts, target) == raw
    return obj, exe


def create(batch, pin, output):
    obj = verify(batch, pin)
    inventory = read_file(batch/MANIFEST, 4 << 20)
    assert manifest_data(inventory, pin) == obj
    common = {MANIFEST: inventory, **notice_contents(obj)}
    output.mkdir(mode=0o700)
    records = {}
    for target in TARGETS:
        parts = {**common, NOTE: label(target, pin), command(target): read_file(batch/output_name(target))}
        raw = encode(parts, target)
        archive_pin = digest(raw)
        checked(raw, target, pin, archive_pin)
        path = output/archive_name(target)
        with path.open("xb") as stream:
            stream.write(raw)
        assert read_file(path) == raw
        records[target] = archive_pin
    assert verify(batch, pin) == obj
    return records


def main():
    if os.geteuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("use the unprivileged build lab")
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    sub = parser.add_subparsers(dest="operation", required=True)
    build = sub.add_parser("make", help="use a verified build batch and a new output directory")
    build.add_argument("batch", type=Path)
    build.add_argument("pin", help="trusted inventory digest")
    build.add_argument("output", type=Path)
    check = sub.add_parser("check", help="verify a copy without unpacking or running it")
    check.add_argument("archive", type=Path)
    check.add_argument("target", choices=TARGETS)
    check.add_argument("pin", help="trusted inventory digest")
    check.add_argument("archive_pin", help="trusted digest of this target's archive")
    args = parser.parse_args()
    if args.operation == "make":
        records = create(args.batch, args.pin, args.output)
        for target, value in records.items():
            print("GA01b archive", target, archive_name(target), value)
    else:
        obj, data = checked(read_file(args.archive), args.target, args.pin, args.archive_pin)
        print("GA01b verified", args.target, len(data), digest(data), len(obj["notice_files"]))


if __name__ == "__main__":
    main()

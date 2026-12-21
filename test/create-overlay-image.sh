#!/bin/bash
# No external arguments, real backing devices or existing directories.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 0
lab=$(mktemp -d /tmp/dre-overlay.XXXXXXXXXX)
src="$lab/back"
view="$lab/view"
mkdir "$src" "$view"
cleanup(){
    if mountpoint -q "$view"; then umount "$view" || return 1; fi
    if mountpoint -q "$src"; then umount "$src" || return 1; fi
    rm -f -- "$lab/back.img"
    rmdir "$view" "$src" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 64M "$lab/back.img"
test -f "$lab/back.img" && test ! -L "$lab/back.img"
mkfs.ext4 -F -q -b 4096 -I 256 -E lazy_itable_init=0,lazy_journal_init=0 "$lab/back.img" >&2
mount -t ext4 -o loop,nosuid,nodev,noexec,nodiscard,noatime "$lab/back.img" "$src"
mountpoint -q "$src"
mkdir "$src/base" "$src/upper" "$src/work"
python3 -I - "$src/base" >&2 <<'PY'
from pathlib import Path
import hashlib
import os
import sys
base = Path(sys.argv[1])
for path, body in {
    "cfg/remove": b"gone",
    "cfg/replace": b"old",
    "cfg/mode": hashlib.shake_256(b"keep-base").digest(32771),
    "cfg/unchanged": b"immutable",
    "cfg/linked": b"two names",
    "tree/old": b"hidden by opaque directory",
    ".wh.literal": b"native",
    "mask": b"masked by a symlink",
    "keep": b"another name",
}.items():
    p = base / path
    p.parent.mkdir(exist_ok=True)
    p.write_bytes(body)
os.link(base / "cfg/linked", base / "cfg/alias")
os.setxattr(base / "cfg/mode","user.large",b"x"*1024)
PY
mount -t overlay overlay -o "lowerdir=$src/base,upperdir=$src/upper,workdir=$src/work,index=off,metacopy=on,redirect_dir=on,nosuid,nodev,noexec" "$view"
mountpoint -q "$view"
python3 -I - "$view" "$src/upper" >&2 <<'PY'
from pathlib import Path
import hashlib
import json
import os
import stat
import sys
view, upper = map(Path, sys.argv[1:])
(view / "cfg/remove").unlink()
(view / "cfg/replace").write_bytes(b"new")
(view / "cfg/mode").chmod(0o640)
(view / "mask").unlink()
(view / "mask").symlink_to("keep")
(view / "tree/old").unlink()
(view / "tree").rmdir()
(view / "tree").mkdir()
(view / "tree/new").write_bytes(b"created")
(view / "cfg/new").write_bytes(b"entirely new")
files = {}
for p in sorted(view.rglob("*")):
    if stat.S_ISREG(p.lstat().st_mode):
        files[p.relative_to(view).as_posix()] = hashlib.sha256(p.read_bytes()).hexdigest()
print("DRE-MERGED",json.dumps(files,sort_keys=True),flush=True)
markers = {}
for p in sorted(upper.rglob("*")):
    attrs = {k:len(os.getxattr(p,k,follow_symlinks=False)) for k in
             os.listxattr(p,follow_symlinks=False) if k.startswith("trusted.overlay.")}
    if attrs:
        markers[p.relative_to(upper).as_posix()] = attrs
print("DRE-MARKERS",json.dumps(markers,sort_keys=True),flush=True)
w = (upper / "cfg/remove").lstat()
assert stat.S_ISCHR(w.st_mode) and w.st_rdev == 0
assert os.getxattr(upper / "tree","trusted.overlay.opaque") == b"y"
assert os.getxattr(upper / "cfg/mode","trusted.overlay.metacopy") == b""
assert (upper / "cfg/mode").stat().st_blocks < (view / "cfg/mode").stat().st_size//512
PY
umount "$view"
umount "$src"
cat "$lab/back.img"

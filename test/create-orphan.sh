#!/bin/bash
# Create snapshots of newly created disposable files in a private namespace.
# This script has no disk, directory or device arguments.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
case "$1" in
  file) flags=orphan_file ;;
  chain) flags=^orphan_file ;;
  inline) flags=orphan_file,inline_data ;;
  indirect) flags=^orphan_file,^extent,^64bit ;;
  *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-orphan.XXXXXXXXXX)
mkdir "$lab/m"
cleanup() {
  if mountpoint -q "$lab/m"; then
    fsfreeze --unfreeze "$lab/m" 2>/dev/null || :
    umount "$lab/m" || return 1
  fi
  rm -f -- "$lab/disk.img" "$lab/copy"
  rmdir "$lab/m" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 64M "$lab/disk.img"
test -f "$lab/disk.img" && test ! -L "$lab/disk.img"
mkfs.ext4 -Fq -b 4096 -O "$flags" -E lazy_itable_init=0,lazy_journal_init=0 "$lab/disk.img" >&2
mount -t ext4 -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
mountpoint -q "$lab/m"
test "$(findmnt -n -o FSTYPE --mountpoint "$lab/m")" = ext4
leased=$(findmnt -n -o SOURCE --mountpoint "$lab/m")
case "$leased" in /dev/loop[0-9]*) ;; *) exit 3 ;; esac
test "$(losetup -j "$lab/disk.img" | cut -d: -f1)" = "$leased"
python3 -I - "$lab/m" >&2 <<'PY'
import ctypes
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
root = Path(sys.argv[1])
fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY)
lib = ctypes.CDLL(None, use_errno=True)
def commit():
    if lib.syncfs(fd):
        raise OSError(ctypes.get_errno(), "syncfs")
held = []
for name, n in [("stable", 5237), ("large", 161201), ("short", 65), ("empty", 0), ("closed", 3431)]:
    p = root/name
    p.write_bytes(hashlib.shake_256(name.encode()).digest(n))
    if name not in {"stable", "closed"}:
        held.append(p.open("rb"))
    print(name, p.stat().st_ino)
commit()
(root/"closed").unlink()
commit()
for stream in held:
    Path(stream.name).unlink()
    commit()
    assert os.fstat(stream.fileno()).st_nlink == 0
subprocess.run(["fsfreeze", "--freeze", root], check=True)
try:
    shutil.copyfile(root.parent/"disk.img", root.parent/"copy")
finally:
    subprocess.run(["fsfreeze", "--unfreeze", root], check=True)
for stream in held:
    stream.close()
os.close(fd)
PY
umount "$lab/m"
cat "$lab/copy"

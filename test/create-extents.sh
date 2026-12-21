#!/bin/bash
# Create snapshots of newly created disposable files in a private namespace.
# This script has no disk, directory or device arguments.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
extra=()
block=4096
first=7
case "$1" in
  small) count=17 ;;
  multi) count=383 ;;
  indirect) count=53; extra=(-O ^extent,^64bit) ;;
  double) count=555; extra=(-O ^extent,^64bit) ;;
  triple) count=23; extra=(-O ^extent,^64bit); block=1024; first=65811 ;;
  *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-extents.XXXXXXXXXX)
mkdir "$lab/m"
cleanup() {
  if mountpoint -q "$lab/m"; then
    umount "$lab/m" || return 1
  fi
  rm -f -- "$lab/disk.img" "$lab/copy"
  rmdir "$lab/m" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 64M "$lab/disk.img"
test -f "$lab/disk.img" && test ! -L "$lab/disk.img"
mkfs.ext4 -Fq -b "$block" "${extra[@]}" -E lazy_itable_init=0,lazy_journal_init=0 "$lab/disk.img" >&2
mount -t ext4 -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
mountpoint -q "$lab/m"
test "$(findmnt -n -o FSTYPE --mountpoint "$lab/m")" = ext4
leased=$(findmnt -n -o SOURCE --mountpoint "$lab/m")
case "$leased" in /dev/loop[0-9]*) ;; *) exit 3 ;; esac
test "$(losetup -j "$lab/disk.img" | cut -d: -f1)" = "$leased"
python3 -I - "$lab/m" "$count" "$block" "$first" >&2 <<'PY'
import ctypes
import hashlib
import os
from pathlib import Path
import sys
root = Path(sys.argv[1])
fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY)
lib = ctypes.CDLL(None, use_errno=True)
def commit():
    if lib.syncfs(fd):
        raise OSError(ctypes.get_errno(), "syncfs")
count,block,first=map(int,sys.argv[2:])
for name in ("live","former"):
    path=root/name
    with path.open("xb") as stream:
        for i in range(count):
            stream.seek((2*i+first)*block)
            n=block if i!=count-1 else block//2+133
            stream.write(hashlib.shake_256(f"{name}-{i}".encode()).digest(n))
    commit()
    print(name,path.stat().st_ino,path.stat().st_size)
(root/"former").unlink()
commit()
os.close(fd)
PY
umount "$lab/m"
cat "$lab/disk.img"

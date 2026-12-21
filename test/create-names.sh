#!/bin/bash
# Only new, private files. Never accept a target path, source or device.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
fs=$1
opts=loop,nosuid,nodev,noexec,noatime
case "$1" in
  ext4) size=48M; opts+=,nodiscard ;;
  xfs) size=384M; opts+=,nodiscard ;;
  btrfs) size=160M; opts+=,nodiscard ;;
  fat) size=96M; fs=vfat; opts+=,utf8=1 ;;
  exfat) size=64M; opts+=,iocharset=utf8 ;;
  ntfs) size=64M; fs=ntfs3 ;;
  *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-names.XXXXXXXXXX)
mkdir "$lab/m"
cleanup(){
    if mountpoint -q "$lab/m"; then umount "$lab/m" || return 1; fi
    rm -f -- "$lab/volume.img"
    rmdir "$lab/m" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
img=$lab/volume.img
truncate -s "$size" "$img"
test -f "$img" && test ! -L "$img"
case "$1" in
    ext4) mkfs.ext4 -F -q -b 4096 -E lazy_itable_init=0,lazy_journal_init=0 "$img" >&2 ;;
    xfs) mkfs.xfs -f -q -b size=4096 -m crc=1,reflink=1 -d agcount=4 "$img" >&2 ;;
    btrfs) mkfs.btrfs -q -f -n 16384 -s 4096 -m dup -d single "$img" >&2 ;;
    fat) mkfs.fat -F 32 -s 1 -S 512 -f 2 -n DRE "$img" >&2 ;;
    exfat) mkfs.exfat -q -K -c 4096 -s 512 -L DRE "$img" >&2 ;;
    ntfs) mkntfs -Q -F -s 512 -c 4096 -p 0 -H 255 -S 63 -L DRE "$img" >&2 ;;
esac
mount -t "$fs" -o "$opts" "$img" "$lab/m"
mountpoint -q "$lab/m"
python3 -I - "$lab/m" "$1" >&2 <<'PY'
import hashlib
import os
import sys
root = os.fsencode(sys.argv[1])
def put(folder, name, data):
    dest = root + b"/" + folder
    os.makedirs(dest, exist_ok=True)
    with open(dest+b"/"+name, "xb") as out:
        out.write(data)
for i, name in enumerate(["\ufffd-real.txt", "e\u0301.txt", "\u00e9.txt", "\u4e2d\U0001f4be.txt"]):
    put(b"project", name.encode(), b"ordinary-"+str(i).encode())
if sys.argv[2] in ("ext4","xfs","btrfs"):
    raw=b"old-\xff"
    label=b"~dre-"+hashlib.sha256(raw).hexdigest()[:24].encode()
    put(raw, b"child.bin", b"untrusted parent")
    put(label, b"child.bin", b"literal parent")
    put(b"project", b"\xfe.dat", b"untrusted leaf")
    put(b"project", b"a:b", b"colon")
    put(b"project", b"a\\b", b"backslash")
    put(b"project", b"x\nx", b"line")
    put(b"project", b"\xff"*255, b"max")
    put(raw+b"/lev", b"\xe0", b"two substitutions")
    os.link(root+b"/"+label+b"/child.bin",root+b"/"+raw+b"/alias.bin")
PY
umount "$lab/m"
cat "$img"

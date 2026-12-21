#!/bin/bash
# Private-namespace fixtures only. No path or device argument is accepted.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
fs=vfat
case "$1" in
    12) size=1440K; sectors=1 ;;
    16) size=32M; sectors=2 ;;
    32) size=96M; sectors=1 ;;
    exfat) size=64M; fs=exfat; sector=512 ;;
    exfat4k) size=64M; fs=exfat; sector=4096 ;;
    *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-fat.XXXXXXXXXX)
mkdir "$lab/m"
cleanup(){
    if mountpoint -q "$lab/m"; then umount "$lab/m" || return 1; fi
    rm -f -- "$lab/volume.img"
    rmdir "$lab/m" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s "$size" "$lab/volume.img"
test -f "$lab/volume.img" && test ! -L "$lab/volume.img"
if [ "$fs" = exfat ]; then
    mkfs.exfat -q -K -c 4096 -s "$sector" -L DRELABEL "$lab/volume.img" >&2
    options=iocharset=utf8
else
    mkfs.fat -F "$1" -s "$sectors" -S 512 -f 2 -n DRELABEL "$lab/volume.img" >&2
    options=utf8=1
fi
mount -t "$fs" -o "loop,nosuid,nodev,noexec,noatime,$options" "$lab/volume.img" "$lab/m"
mountpoint -q "$lab/m"
python3 -I - "$lab/m" >&2 <<'PY'
from pathlib import Path
import hashlib
import os
import sys
root=Path(sys.argv[1])
sub=root/"project"
sub.mkdir()
(root/"README.TXT").write_bytes(b"root entry")
(sub/"empty").touch()
(sub/"\u539f\u4ef6-\u6570\u636e-\U0001f4be.txt").write_bytes(b"utf"*131)
(sub/"a long name with spaces and capitals.BIN").write_bytes(b"named"*219)
big=hashlib.shake_256(b"long-lived").digest(33179)
with (sub/"pieces.dat").open("wb") as stream:
    stream.write(big[:8192])
    stream.flush()
    os.fsync(stream.fileno())
    (sub/"occupied").write_bytes(b"other"*1452)
    stream.write(big[8192:])
assert (sub/"pieces.dat").read_bytes()==big
for i in range(21):
    (sub/("n%02d" % i)).write_bytes(bytes([i+1])*(90+i))
(sub/"OLD.TXT").write_bytes(b"old"*73)
(sub/"deleted document long.bin").write_bytes(b"gone"*71)
(sub/"deleted segmented.bin").write_bytes(hashlib.shake_256(b"gone").digest(13319))
PY
sync -f "$lab/m"
rm -- "$lab/m/project/OLD.TXT" "$lab/m/project/deleted document long.bin" "$lab/m/project/deleted segmented.bin"
sync -f "$lab/m"
umount "$lab/m"
cat "$lab/volume.img"

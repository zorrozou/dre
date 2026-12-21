#!/bin/bash
# Isolated remote fixtures. Every operation is on our own newly made file.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
test "$#" = 1
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
case "$1" in
    plus) extra=() ;;
    binary) extra=(-s) ;;
    small) extra=() ;;
    *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-hfsplus.XXXXXXXX)
mp="$lab/m"
img="$lab/image"
dev=
mkdir "$mp"
owned(){
    [[ "$dev" =~ ^/dev/loop[0-9]+$ ]] && test -b "$dev" &&
        test "$(losetup -n -O BACK-FILE "$dev")" = "$img"
}
ours(){
    owned && awk -v path="$mp" -v dev="$dev" '
        $5==path {
            for (i=7; i<=NF; i++) if ($i=="-" && $(i+1)=="hfsplus" && $(i+2)==dev) n++
        }
        END {exit n!=1}' /proc/self/mountinfo
}
release(){
    if mountpoint -q "$mp"; then ours && umount -i -c "$mp" || return 1; fi
    if [ -n "$dev" ]; then owned && losetup -d "$dev" || return 1; dev=; fi
}
cleanup(){
    release || return 1
    rm -f -- "$img"
    rmdir "$mp" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
test ! -e "$img"
truncate -s 64M "$img"
test -f "$img" && test ! -L "$img"
block=4096
if [ "$1" = small ]; then block=1024; fi
mkfs.hfsplus "${extra[@]}" -v DRE -c d=1,r=1 -b "$block" -n c=4096,e=4096,a=4096 "$img" >&2
dev=$(losetup --find --show --nooverlap "$img")
owned
mount -t hfsplus -o nosuid,nodev,noexec,noatime "$dev" "$mp"
ours
python3 -I - "$mp" "$1" >&2 <<'PY'
from pathlib import Path
import os,sys,hashlib
base=Path(sys.argv[1])
d=base/"Box"
d.mkdir()
d=(d/"Folder")
d.mkdir()
(d/"empty").touch()
(d/"Cafe\u0301").write_bytes(b"accent")
(d/"\u6587\u4ef6-\u6570\u636e").write_bytes(b"archive"*2052)
(d/"single").write_bytes(b"sample"*81)
(d/"twin").write_bytes(b"sample"*81)
(d/"donor").write_bytes(hashlib.shake_256(b"resource").digest(4129))
(d/"Upper").write_bytes(b"UPPER")
if sys.argv[2]=="binary":
    (d/"upper").write_bytes(b"lower")
    (d/"Cafz").write_bytes(b"distinct")
(d/"symlink").symlink_to("single")
with (d/"A").open("wb",buffering=0) as a,(d/"B").open("wb",buffering=0) as b:
    for j in range(37):
        for out, prefix in [(a, b"a"), (b, b"b")]:
            size=4096 if j<36 else 783
            out.write(hashlib.shake_256(prefix+bytes([j])).digest(size))
            os.fsync(out.fileno())
for j in range(76):
    (d/("part%03d"%j)).write_bytes(bytes([j+1])*(j+11))
print("HFS",sys.argv[2],len(list(d.iterdir())))
PY
sync -f "$mp"
release
fsck.hfsplus -fn "$img" >&2
cat "$img"

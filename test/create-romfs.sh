#!/bin/bash
# Generate only a new private specimen. Never mount an input supplied by a caller.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
test "$#" = 2
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
case "$1" in 16|64|256|1024|4096) align="$1";; *) exit 2;; esac
case "$2" in system|package) ;; *) exit 2;; esac
lab=$(mktemp -d /tmp/dre-romfs.XXXXXXXX)
mp="$lab/m"
img="$lab/image"
src="$lab/source"
dev=
mkdir "$mp" "$src"
owned(){
    [[ "$dev" =~ ^/dev/loop[0-9]+$ ]] && test -b "$dev" &&
        test "$(losetup -n -O BACK-FILE "$dev")" = "$img" &&
        test "$(blockdev --getro "$dev")" = 1
}
ours(){
    owned && awk -v path="$mp" -v dev="$dev" '
        $5==path && $6 ~ /^ro,/ {
            for (i=7; i<=NF; i++) if ($i=="-" && $(i+1)=="romfs" && $(i+2)==dev) n++
        }
        END {exit n!=1}' /proc/self/mountinfo
}
release(){
    if mountpoint -q "$mp"; then ours && umount -i -c "$mp" || return 1; fi
    if [ -n "$dev" ]; then owned && losetup -d "$dev" || return 1; dev=; fi
}
cleanup(){
    release || return 1
    rm -f -- "$img" "$lab/writer" "$lab/tool.deb"
    python3 -I -c 'import shutil, sys; shutil.rmtree(sys.argv[1])' "$src"
    rmdir "$mp" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
writer=/usr/bin/genromfs
if [ "$2" = package ]; then
    cd "$lab"
    expected=$(apt-cache --no-all-versions show genromfs | awk '/^SHA256: / {print $2}')
    [[ "$expected" =~ ^[a-f0-9]{64}$ ]]
    dd bs=1M count=1 iflag=fullblock of=tool.deb status=none
    printf '%s  tool.deb\n' "$expected" | sha256sum -c --status -
    dpkg-deb --fsys-tarfile tool.deb | tar -xOf - ./usr/bin/genromfs >writer
    chmod 700 writer
    writer="$lab/writer"
    cd /
fi
test ! -e "$img"
python3 -I - "$src" >&2 <<'PY'
from pathlib import Path
import hashlib
import os
import sys
root=Path(sys.argv[1])
(root/"tree"/"deep").mkdir(parents=True)
(root/"tree"/"emptydir").mkdir()
(root/"tree"/"empty").touch()
(root/"tree"/"deep"/"payload").write_bytes(hashlib.shake_256(b"ROMFS").digest(98417))
(root/"tree"/"资料").write_bytes(b"abc"*15)
(root/"tree"/("a"*95)).write_bytes(b"align")
(root/"tree"/"program").write_bytes(b"not an executable")
(root/"tree"/"program").chmod(0o755)
(root/"alias").hardlink_to(root/"tree"/"deep"/"payload")
(root/"symlink").symlink_to("tree/empty")
os.mkfifo(root/"pipe")
(root/"rows").mkdir()
for i in range(67):
    (root/"rows"/f"file{i:02}").write_bytes(hashlib.shake_256(bytes([i])).digest(13*i+1))
PY
"$writer" -f "$img" -V "dre-romfs-listing" -a "$align" -d "$src" >&2
test -f "$img" && test ! -L "$img"
test "$(stat -Lc %s "$img")" -lt 1048576
dev=$(losetup --find --show --read-only --nooverlap "$img")
owned
mount -i -t romfs -o ro,nosuid,nodev,noexec "$dev" "$mp"
ours
python3 -I - "$src" "$mp" >&2 <<'PY'
from pathlib import Path
import sys, stat, os
def files(root):
    return {p.relative_to(root):p.read_bytes() for p in root.rglob("*") if stat.S_ISREG(p.lstat().st_mode)}
src,m=map(Path,sys.argv[1:])
expected=files(src)
assert files(m)==expected and len(expected)==73
assert os.path.samefile(m/"alias",m/"tree/deep/payload")
assert (m/"symlink").is_symlink() and stat.S_ISFIFO((m/"pipe").lstat().st_mode)
PY
ours
release
cat -- "$img"

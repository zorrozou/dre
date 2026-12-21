#!/bin/bash
# Run in a new private mount namespace on the dedicated test machine.
# Only a new regular file can become a device. No paths or devices as input.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
test "$#" = 4
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
case "$1" in 512|1024|2048|4096) block="$1";; *) exit 2;; esac
case "$2" in 1.02|1.50|2.00|2.01) rev="$2";; *) exit 2;; esac
case "$3" in
    short) mode=shortad,noadinicb ;;
    long) mode=longad,noadinicb ;;
    inline) mode=longad,adinicb ;;
    *) exit 2 ;;
esac
case "$4" in system|package) ;; *) exit 2;; esac
lab=$(mktemp -d /tmp/dre-udf.XXXXXXXX)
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
            for (i=7; i<=NF; i++) if ($i=="-" && $(i+1)=="udf" && $(i+2)==dev) n++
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
    rmdir "$mp" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
writer=/usr/sbin/mkudffs
if [ "$4" = package ]; then
    # Do not install the packet-writing service. The optional package must
    # exactly match this host's APT metadata before we extract the writer.
    cd "$lab"
    expected=$(apt-cache --no-all-versions show udftools | awk '/^SHA256: / {print $2}')
    [[ "$expected" =~ ^[a-f0-9]{64}$ ]]
    dd bs=1M count=1 iflag=fullblock of=tool.deb status=none
    printf '%s  tool.deb\n' "$expected" | sha256sum -c --status -
    dpkg-deb --fsys-tarfile tool.deb | tar -xOf - ./usr/sbin/mkudffs >writer
    chmod 700 writer
    writer="$lab/writer"
    cd /
fi
test ! -e "$img"
"$writer" --new-file --blocksize="$block" --media-type=hd --udfrev="$rev" "$img" "$((16*1024*1024/block))" >&2
test -f "$img" && test ! -L "$img"
test "$(stat -Lc %s "$img")" = 16777216
dev=$(losetup --find --show --nooverlap "$img")
owned
mount -i -t udf -o "nosuid,nodev,noexec,bs=$block,$mode" "$dev" "$mp"
ours
python3 -I - "$mp" "$block" >&2 <<'PY'
from pathlib import Path
import hashlib
import os
import sys

root, page = Path(sys.argv[1]), int(sys.argv[2])
p = root / "docs"
p.mkdir()
(p / "small").write_bytes(b"inline bytes")
(p / "empty").touch()
(p / "report").write_bytes(hashlib.shake_256(b"source").digest(70031))
os.link(p / "report", root / "other")
(p / "树").write_bytes(b"tree"*193)
(root / "skip-link").symlink_to("docs/small")
with (p / "sparse").open("wb") as f:
    f.write(b"first")
    f.seek(page*21)
    f.write(b"last")
(p / "deleted").write_bytes(b"obsolete")
(p / "deleted").unlink()
q = root / "wide"
q.mkdir()
for i in range(65):
    (q / ("entry%03d"%i)).write_bytes(hashlib.shake_256(bytes([i])).digest(i+1))
PY
ours
sync -f "$mp"
release
cat -- "$img"

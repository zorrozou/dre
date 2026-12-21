#!/bin/bash
# Remote lab only, on a freshly created temporary regular file. No device or
# user-selected path is accepted. Emit the image after a clean unmount.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
case "$1" in
    plain|deep) features=() ;;
    checksummed) features=(-O extra_attr,inode_checksum,sb_checksum,flexible_inline_xattr) ;;
    *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-f2fs.XXXXXXXXXX)
mp="$lab/m"
mkdir "$mp"
cleanup(){
    if mountpoint -q "$mp"; then umount "$mp" || return 1; fi
    rm -f -- "$lab/volume.img"
    rmdir "$mp" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 128M "$lab/volume.img"
test -f "$lab/volume.img" && test ! -L "$lab/volume.img"
mkfs.f2fs -q -f "${features[@]}" "$lab/volume.img" >&2
mount -t f2fs -o loop,nosuid,nodev,noexec,nodiscard,noatime "$lab/volume.img" "$mp"
mountpoint -q "$mp"
python3 -I - "$mp" "$1" >&2 <<'PY'
import os,sys,hashlib
from pathlib import Path
root=Path(sys.argv[1])
if sys.argv[2] == 'deep':
    with (root/'deep').open('wb') as f:
        for off in [0, 5<<20, 6<<30, 9<<30]:
            f.seek(off)
            f.write(hashlib.shake_256(str(off).encode()).digest(257))
    sys.exit(0)
sub=root/"archive"
sub.mkdir()
(root/"empty").touch()
(root/"item").write_bytes(b"inline"*42)
(root/"link").symlink_to("item")
(sub/"\u539f\u4ef6-\U0001f4be").write_bytes(hashlib.shake_256(b"old").digest(8245))
os.link(root/"item",sub/"alias")
(sub/"big").write_bytes(hashlib.shake_256(b"big").digest(12940079))
with (sub/"sparse").open("wb") as file:
    file.write(b"hello")
    file.seek(4132864)
    file.write(b"end!")
for i in range(32):
    (sub/("name%03d"%i)).write_bytes(bytes([i+1])*37)
PY
sync -f "$mp"
if [ "$1" != deep ]; then
python3 -I - "$mp" >&2 <<'PY'
import sys,hashlib
from pathlib import Path
root=Path(sys.argv[1])
sub=root/"archive"
(sub/"\u539f\u4ef6-\U0001f4be").write_bytes(hashlib.shake_256(b"new").digest(10318))
(sub/"name017").unlink()
PY
sync -f "$mp"
fi
umount "$mp"
fsck.f2fs -f --dry-run "$lab/volume.img" >&2
cat "$lab/volume.img"

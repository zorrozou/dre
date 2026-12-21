#!/bin/bash
# Runs only in a fresh private mount namespace on the dedicated test host.
# The caller selects a profile and cannot supply any paths or device names.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
profile="$1"
options=""
mkfsopts=()
metadata=raid1
members=2
case "$1" in
    raid1|raid0) ;;
    single0) members=1; metadata=dup; profile=raid0 ;;
    double10) profile=raid10 ;;
    raid1c3) members=3; metadata=raid1c3 ;;
    raid1c4) members=4; metadata=raid1c4 ;;
    raid10) members=4; metadata=raid1c4 ;;
    xxhash) profile=raid1; mkfsopts=(--csum xxhash) ;;
    zlib|zstd|lzo) profile=raid1; options=",compress-force=$1" ;;
    *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-btrfs.XXXXXXXXXX)
mp="$lab/m"
mkdir "$mp"
declare -a loops=() images=()
owned() {
    [[ "$1" =~ ^/dev/loop[0-9]+$ ]] &&
    test "$(cat "/sys/class/block/$(basename "$1")/loop/backing_file")" = "$2"
}
cleanup() {
    if mountpoint -q "$mp"; then umount "$mp" || return 1; fi
    for i in "${!loops[@]}"; do
        dev="${loops[i]}"
        owned "$dev" "$lab/img-$i" || return 1
        # No scan without an explicit, owned loop path.
        btrfs device scan --forget "$dev" >&2 || true
        losetup --detach "$dev" || return 1
    done
    if (( ${#images[@]} )); then rm -f -- "${images[@]}"; fi
    rmdir "$mp" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
for ((i=0; i<members; i++)); do
    images[i]="$lab/img-$i"
    truncate -s 192M "$lab/img-$i"
    test -f "$lab/img-$i" && test ! -L "$lab/img-$i"
done
mkfs.btrfs -q -f -s 4096 -n 16384 -m "$metadata" -d "$profile" "${mkfsopts[@]}" "${images[@]}" >&2
for i in "${!images[@]}"; do
    loops[i]=$(losetup --find --show --nooverlap "$lab/img-$i")
    owned "${loops[i]}" "$lab/img-$i"
done
for ((i=1; i<members; i++)); do options+=",device=${loops[i]}"; done
mount -t btrfs -o "nosuid,nodev,noexec,noatime,nodiscard${options}" "${loops[0]}" "$mp"
mountpoint -q "$mp"
for i in "${!images[@]}"; do owned "${loops[i]}" "${images[i]}"; done
awk -v mp="$mp" -v sources="${loops[*]}" '
  BEGIN {count=split(sources,devices," "); for(i=1;i<=count;i++) valid[devices[i]]=1}
  $5 == mp {for (i=7;i<=NF;i++) if ($i=="-" && $(i+1)=="btrfs" && ($(i+2) in valid)) seen++}
  END {exit seen!=1}
' /proc/self/mountinfo
btrfs subvolume create "$mp/home" >&2
touch "$mp/raw"
chattr +C "$mp/raw"
python3 -I - "$mp" "$1" >&2 <<'PY'
from pathlib import Path
import hashlib
import os
import sys

root = Path(sys.argv[1])
p = root / "home"
(root / "raw").write_bytes(hashlib.shake_256(b"no-sum").digest(16384))
data = hashlib.shake_256(b"first").digest(292011)
if sys.argv[2] in ("zlib","zstd"):
    data = (data[:4096] * 72)[:292011]
elif sys.argv[2] == "lzo":
    data = (data[:384] * 800)[:292011]
(p / "report").write_bytes(data)
os.link(p / "report", p / "other")
(p / "deleted").write_bytes(hashlib.shake_256(b"previous").digest(9123))
with (p / "sparse").open("wb") as out:
    out.write(b"A" * 4096)
    out.seek(256 * 1024)
    out.write(b"last")
with (p / "reserved").open("wb") as out:
    os.posix_fallocate(out.fileno(), 0, 192 * 1024)
(p / "short").write_bytes(b"inline" * 9)
for i in range(160):
    sub = p / ("dir%03d" % i)
    sub.mkdir()
    if i % 50 == 0:
        (sub / "value").write_bytes(bytes([i+1]) * 23)
PY
sync -f "$mp/home"
btrfs subvolume snapshot -r "$mp/home" "$mp/before" >&2
python3 -I - "$mp" >&2 <<'PY'
from pathlib import Path
import hashlib
import sys
p = Path(sys.argv[1]) / "home"
(p / "deleted").unlink()
with (p / "report").open("r+b") as out:
    out.seek(65536)
    out.write(hashlib.shake_256(b"new").digest(12288))
(p / "short").write_bytes(b"changed")
PY
sync -f "$mp/home"
btrfs subvolume list -p -u -q "$mp" >&2
umount "$mp"
cat -- "${images[@]}"

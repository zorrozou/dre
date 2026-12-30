#!/bin/bash
# Disposable fixtures only. No user-provided paths or existing devices.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
case "$1" in
    1024|2048|4096) bs=$1 ;;
    pending-1024|pending-2048|pending-4096) bs=${1#pending-} ;;
    pending-zero-1024|pending-zero-2048|pending-zero-4096) bs=${1#pending-zero-} ;;
    names) bs=1024 ;;
    epochs|remount) bs=4096 ;;
    *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-extlog.XXXXXXXXXX)
mp="$lab/m"
data="$lab/data.img"
log="$lab/log.img"
dev=
mkdir "$mp"
owned() {
    [[ "$dev" =~ ^/dev/loop[0-9]+$ ]] &&
        test -b "$dev" &&
        test "$(losetup -n -O BACK-FILE "$dev")" = "$log"
}
cleanup() {
    if mountpoint -q "$mp"; then umount "$mp" || return 1; fi
    if [ -n "$dev" ]; then
        owned && losetup -d "$dev" || return 1
    fi
    rm -f -- "$data" "$log"
    rmdir "$mp" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 64M "$data"
truncate -s 16M "$log"
for image in "$data" "$log"; do
    test -f "$image" && test ! -L "$image"
done
# Only the disposable journal needs to be presented as a loop device to
# the format tool. Both format commands target fresh regular files.
mkfs.ext4 -q -F -b "$bs" -O journal_dev "$log" >&2
dev=$(losetup --find --show --nooverlap "$log")
owned
mkfs.ext4 -q -F -b "$bs" -I 512 -O inline_data,^orphan_file -E lazy_itable_init=0 -J "device=$dev" "$data" >&2
owned
opts=loop,nosuid,nodev,noexec,nodiscard,noatime,journal_checksum
case "$1" in pending-*) opts=$opts,data=journal ;; esac
mount -t ext4 -o "$opts" "$data" "$mp"
mountpoint -q "$mp"
python3 -I - "$mp" >&2 <<'PY'
import hashlib
from pathlib import Path
import sys
p=Path(sys.argv[1])/"logs"
p.mkdir()
for name,n in [("alpha",15099),("brief",93),("live",4111)]:
    (p/name).write_bytes(hashlib.shake_256(name.encode()).digest(n))
with (p/"sparse").open("wb") as stream:
    stream.write(b"anchor")
    stream.seek(32768)
    stream.write(b"finish")
PY
case "$1" in pending-zero-*) : > "$mp/logs/blank" ;; esac
sync -f "$mp"
case "$1" in
    pending-*)
        owned
        cat "$data" "$log"
        case "$1" in
            pending-zero-*)
                rm -- "$mp/logs/blank"
                sync -f "$mp"
                for name in brief alpha; do
                    : > "$mp/logs/$name"
                    sync -f "$mp"
                done
                rm -- "$mp/logs/sparse"
                sync -f "$mp"
                chmod 0640 "$mp/logs/live"
                sync -f "$mp"
                ;;
            *)
                for name in alpha brief sparse; do
                    rm -- "$mp/logs/$name"
                    sync -f "$mp"
                done
                ;;
        esac
        owned
        cat "$data" "$log"
        umount "$mp"
        owned
        exit 0
        ;;
esac
if [ "$1" = epochs ] || [ "$1" = remount ]; then
    umount "$mp"
    owned
    cat "$data" "$log"
    mount -t ext4 -o loop,nosuid,nodev,noexec,nodiscard,noatime,journal_checksum "$data" "$mp"
    mountpoint -q "$mp"
    if [ "$1" = epochs ]; then
        chmod 0640 "$mp/logs/alpha" "$mp/logs/brief" "$mp/logs/sparse"
        sync -f "$mp"
    fi
fi
if [ "$1" = names ]; then
    mv "$mp/logs/alpha" "$mp/logs/renamed-after-sync"
    ln "$mp/logs/renamed-after-sync" "$mp/logs/second-link-to-alpha"
    sync -f "$mp"
    chmod 0640 "$mp/logs/renamed-after-sync"
    sync -f "$mp"
    rm -- "$mp/logs/renamed-after-sync" "$mp/logs/second-link-to-alpha"
else
    rm -- "$mp/logs/alpha"
fi
rm -- "$mp/logs/brief" "$mp/logs/sparse"
sync -f "$mp"
umount "$mp"
owned
losetup -d "$dev"
dev=
cat "$data" "$log"

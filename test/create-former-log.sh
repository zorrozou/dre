#!/bin/bash
# Only the freshly created regular file below is made into a filesystem.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
case "$#" in 1|2) ;; *) exit 2;; esac
mode=${2:-inline}
case "$mode" in inline|extent|remount|events|shrink-all) ;; *) exit 2;; esac
case "$1" in 1024|2048|4096) ;; *) exit 2;; esac
root=$(mktemp -d /tmp/dre-log-history.XXXXXXXX)
img="$root/old"
mkdir "$root/view"
cleanup() {
    if mountpoint -q "$root/view"; then umount "$root/view" || return 1; fi
    rm -f -- "$img" "$root/before"
    rmdir "$root/view" "$root"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 64M "$img"
test -f "$img" && test ! -L "$img"
mkfs.ext4 -q -F -b "$1" -g 1024 -I 256 -O inline_data,metadata_csum,^metadata_csum_seed,^sparse_super2 \
    -E lazy_itable_init=0,lazy_journal_init=0,nodiscard "$img" >&2
opts=loop,nosuid,nodev,noexec,noatime,nodiscard
if [ "$mode" != inline ]; then opts=$opts,data=journal; fi
open_image() {
test -f "$img" && test ! -L "$img"
mount -t ext4 -o "$opts" "$img" "$root/view"
dev=$(findmnt -nro SOURCE --mountpoint "$root/view")
[[ $dev =~ ^/dev/loop[0-9]+$ ]]
test "$(losetup -n -O BACK-FILE "$dev")" = "$img"
awk -v m="$root/view" -v dev="$dev" '$5 == m && $(NF-1)==dev {ok=1} END {exit !ok}' /proc/self/mountinfo
}

open_image
python3 -I - "$root/view" "$mode" "$1" >&2 <<'PY'
import ctypes
import json
import os
from pathlib import Path
import sys

root = Path(sys.argv[1])
fd = os.open(root,os.O_RDONLY|os.O_DIRECTORY)
libc = ctypes.CDLL(None,use_errno=True)
def sync():
    if libc.syncfs(fd)!=0:
        raise OSError(ctypes.get_errno(),"syncfs")
def put(name,length,seed):
    path = root/name
    body = bytes((i*47+seed)%256 for i in range(length))
    with path.open("wb") as out:
        out.write(body)
        out.flush()
        os.fsync(out.fileno())
    sync()
    assert path.read_bytes()==body
    return path.stat().st_ino

records = {}
if sys.argv[2]=="events":
    folder = root/"former"
    folder.mkdir()
    records["parent"] = folder.stat().st_ino
    for name,size in (("shrink",4257),("blank",0),("stable",0)):
        records[name] = put(name,size,67)
    for i in range(24):
        (folder/("entry-%02d-long-test-filename" % i)).write_bytes(bytes([i+1])*(i+1))
    sync()
    print("DRE-FORMER",json.dumps(records))
    os.close(fd)
    sys.exit(0)
if sys.argv[2]!="inline":
    bs = int(sys.argv[3])
    for key,n in (("stream",bs*9+7),("escape",bs*3+27),("empty-tail",bs*3+39),("unused",bs*2+3)):
        body = bytearray((43*i+131+17*len(records))%251+1 for i in range(n))
        if key=="escape":
            body[0:4] = body[bs:bs+4] = bytes.fromhex("c03b3998")
            body[3*bs:3*bs+4] = bytes.fromhex("c03b3998")
        if key=="empty-tail":
            body[bs:] = bytes(len(body)-bs)
        with (root/key).open("xb") as out:
            out.write(body[:bs] if key=="empty-tail" else body)
            out.truncate(n)
            out.flush()
            os.fsync(out.fileno())
        sync()
        assert (root/key).read_bytes()==body
        records[key]=(root/key).stat().st_ino
    assert len(set(records.values()))==4
    print("DRE-FORMER",json.dumps(records))
    os.close(fd)
    sys.exit(0)
for i,n in enumerate((1,37,60,61,92)):
    records["small"+str(n)] = put("small"+str(n),n,83+i)
records["alias"] = put("alias",79,34)
os.link(root/"alias",root/"kept")
sync()
records["change"] = put("change",91,143)
records["grow"] = put("grow",73,88)
records["truncated"] = put("truncated",80,119)
assert put("change",79,80)==records["change"]
assert put("grow",8195,54)==records["grow"]
assert put("truncated",0,0)==records["truncated"]
for name in records:
    if name!="truncated":
        (root/name).unlink()
        sync()
assert (root/"kept").stat().st_nlink==1
print("DRE-FORMER",json.dumps(records))
os.close(fd)
PY
if [ "$mode" != inline ]; then
    # Preserve a test oracle after syncfs without forcing a journal
    # discontinuity in the positive case. Never mount this copy.
    sync -f "$root/view"
    cp --sparse=always -- "$img" "$root/before"
    if [ "$mode" = remount ]; then
        umount "$root/view"
        test -z "$(losetup -j "$img")"
        open_image
    fi
    if [ "$mode" = shrink-all ]; then
        for item in stream escape empty-tail; do
            truncate -s 0 "$root/view/$item"
            sync -f "$root/view"
        done
        chmod 0640 "$root/view/unused"
        sync -f "$root/view"
    elif [ "$mode" = events ]; then
        rm -- "$root/view/blank" "$root/view/former"/entry-*-long-test-filename
        rmdir -- "$root/view/former"
        truncate -s 0 "$root/view/shrink"
        sync -f "$root/view"
    else
        for item in stream escape empty-tail; do
            rm -- "$root/view/$item"
            sync -f "$root/view"
        done
    fi
fi
umount "$root/view"
test -f "$img" && test ! -L "$img"
test -z "$(losetup -j "$img")"
if [ "$mode" != inline ]; then
    cat "$root/before"
fi
cat "$img"

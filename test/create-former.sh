#!/bin/bash
# Only create and reformat this script's own new file in a private namespace.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
case "$1" in ext4|xfs|fat|exfat|ntfs) ;; *) exit 2 ;; esac
lab=$(mktemp -d /tmp/dre-two-views.XXXXXXXXXX)
image="$lab/disk.img"
mkdir "$lab/m"
cleanup(){
    if mountpoint -q "$lab/m"; then umount "$lab/m" || return 1; fi
    rm -f -- "$image" "$lab/former-map"
    rmdir "$lab/m" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 384M "$image"
test -f "$image" && test ! -L "$image"
mkfs.ext4 -q -F -b 4096 -g 8192 -U 01234567-89ab-cdef-1234-000000000123 \
  -E lazy_itable_init=0,lazy_journal_init=0,nodiscard "$image" >&2
mount -t ext4 -o loop,noexec,nodev,nosuid,noatime,nodiscard "$image" "$lab/m"
mountpoint -q "$lab/m"
python3 -I - "$lab/m" >&2 <<'PY'
import fcntl
import json
import os
from pathlib import Path
import struct
import sys
root=Path(sys.argv[1])
path=root/"original"
with path.open("xb") as stream:
    for _ in range(324):
        stream.write(b"A"*(1<<20))
    stream.flush()
    os.fsync(stream.fileno())
length=path.stat().st_size
buf=bytearray(32+256*56)
struct.pack_into("=QQIIII",buf,0,0,length,1,0,256,0)
with path.open("rb") as stream:
    fcntl.ioctl(stream.fileno(),0xc020660b,buf,True)
    for _ in range(324):
        assert stream.read(1<<20)==b"A"*(1<<20)
count=struct.unpack_from("=I",buf,20)[0]
assert 0<count<256
runs=[]
for i in range(count):
    at=32+56*i
    logical,physical,size=struct.unpack_from("=QQQ",buf,at)
    flags=struct.unpack_from("=I",buf,at+40)[0]
    assert not flags & ~1
    runs.append([logical,physical,min(size,length-logical)])
assert flags&1 and sum(r[2] for r in runs)==length
(root.parent/"former-map").write_text(json.dumps(runs))
print("DRE-OBJECT",path.stat().st_ino)
print("DRE-MAP original",json.dumps(runs))
PY
sync -f "$lab/m"
umount "$lab/m"
test -f "$image" && test ! -L "$image"
if mountpoint -q "$lab/m" || [ -n "$(losetup -j "$image")" ]; then exit 3; fi
kind=$1
options=noatime
case "$1" in
    ext4)
        mkfs.ext4 -q -F -b 1024 -E nodiscard,lazy_itable_init=0,lazy_journal_init=0 "$image" >&2
        options=noatime,nodiscard ;;
    xfs)
        mkfs.xfs -f -q -K -b size=4096 -m crc=1,reflink=1 -d agcount=4 "$image" >&2
        options=noatime,nodiscard ;;
    fat)
        mkfs.fat -F 32 -s 8 -S 512 -f 2 -n TEST "$image" >&2
        kind=vfat ;;
    exfat)
        mkfs.exfat -q -K -c 4096 -s 512 -L TEST "$image" >&2 ;;
    ntfs)
        mkntfs -Q -F -s 512 -c 4096 -p 0 -H 255 -S 63 -L TEST "$image" >&2
        kind=ntfs3 ;;
esac
mount -t "$kind" -o "loop,noexec,nosuid,nodev,$options" "$image" "$lab/m"
mountpoint -q "$lab/m"
python3 -I - "$lab/m" "$1" >&2 <<'PY'
import ctypes
import fcntl
import hashlib
import json
import struct
import os
from pathlib import Path
import sys
root=Path(sys.argv[1])
fs=sys.argv[2]
lib=ctypes.CDLL(None,use_errno=True)
fd=os.open(root,os.O_RDONLY|os.O_DIRECTORY)
def durable():
    if lib.syncfs(fd)!=0:
        raise OSError(ctypes.get_errno(),"syncfs")
with (root/"prepare").open("xb") as stream:
    for _ in range(36):
        stream.write(b"Q"*(1<<20))
durable()
a=root/"active.bin"
b=root/"past.bin"
a.write_bytes(hashlib.shake_256(b"active").digest(3297))
durable()
n=2951 if fs=="fat" else 11417
marker=hashlib.shake_256(b"past").digest(n)
if fs in ("ext4","xfs"):
    old=json.loads((root.parent/"former-map").read_text())
    def target():
        length=b.stat().st_size
        buf=bytearray(32+256*56)
        struct.pack_into("=QQIIII",buf,0,0,length,1,0,256,0)
        with b.open("rb") as stream:
            fcntl.ioctl(stream.fileno(),0xc020660b,buf,True)
        count=struct.unpack_from("=I",buf,20)[0]
        assert 0<count<256
        for i in range(count):
            at=32+56*i
            logical,physical,size=struct.unpack_from("=QQQ",buf,at)
            assert not struct.unpack_from("=I",buf,at+40)[0] & ~1
            for _,lo,sz in old:
                begin=max(physical,lo)
                end=min(physical+size,lo+sz,physical+length-logical)
                if end-begin>=n:
                    return logical+begin-physical
    # The kernel may put a small file wholly outside the former file.
    # Reserve a larger range if needed and choose the test address by
    # FIEMAP before writing the marker. Never use recovery output to choose.
    b.write_bytes(b"p"*n)
    durable()
    offset=target()
    if offset is None:
        with b.open("ab") as stream:
            for _ in range(32):
                stream.write(b"p"*(1<<20))
        durable()
        offset=target()
    assert offset is not None
    with b.open("r+b") as stream:
        stream.seek(offset)
        stream.write(marker)
    durable()
    assert target()==offset
    print("DRE-TARGET", offset, b.stat().st_size)
else:
    b.write_bytes(marker)
durable()
b.unlink()
durable()
os.close(fd)
PY
umount "$lab/m"
cat "$image"

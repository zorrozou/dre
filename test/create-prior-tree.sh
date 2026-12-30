#!/bin/bash
# Create an image and return two cold copies plus the kernel's file map.
# Only for the isolated amd64 remote lab. No input path or device.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
mode=sparse
if [ "$#" != 0 ]; then
    test "$#" = 1
    case "$1" in dense|gzip|zip) mode=$1 ;; *) exit 2 ;; esac
fi
test "$(id -u)" = 0
test "$(uname -m)" = x86_64
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
lab=$(mktemp -d /tmp/dre-extents.XXXXXXXX)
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
            for (i=7; i<=NF; i++) if ($i=="-" && $(i+1)=="ext4" && $(i+2)==dev) n++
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
mkfs.ext4 -q -F -b 4096 -E lazy_itable_init=0 "$img" >&2
attach(){
    dev=$(losetup --find --show --nooverlap "$img")
    owned
    mount -i -c -t ext4 -o nosuid,nodev,noexec,noatime,nodiscard "$dev" "$mp"
    ours
}
attach
python3 -I - "$mp" "$mode" <<'PY'
from pathlib import Path
import ctypes, fcntl, hashlib, json, os, struct, sys, zlib

path = Path(sys.argv[1])/"lost"
n, count = 4096, 1536
name = b"BlockTreeTermsDict"
stride = 1 if sys.argv[2] in ("dense", "gzip", "zip") else 2
data = bytearray(((count-1)*stride+1)*n-101)
for i in range(count):
    start = stride*i*n
    size = min(n,len(data)-start)
    data[start:start+size] = hashlib.shake_256(struct.pack(">I",i)).digest(size)
data[:27] = struct.pack(">IB18si",0x3fd76c17,len(name),name,9)
data[-16:-8] = struct.pack(">II",0xc02893e8,0)
data[-8:] = struct.pack(">Q",zlib.crc32(data[:-8]))
if sys.argv[2]=="gzip":
    import gzip
    raw = b"inventory check\n"*10000 + hashlib.shake_256(b"generated archive").digest(n*count-3400)
    data = gzip.compress(raw, compresslevel=6, mtime=0)
    assert n*(count-1)<len(data)<=n*count
    assert gzip.decompress(data)==raw
if sys.argv[2]=="zip":
    import io, zipfile
    # Preserve both the local and central records. The end marker
    # crosses a physical discontinuity between the final two extents.
    def pack(blob):
        output = io.BytesIO()
        with zipfile.ZipFile(output, "w") as z:
            for name,body,method in [
                ("tables/items.xml", b"<line>123</line>\n"*20000, zipfile.ZIP_DEFLATED),
                ("evidence/raw.bin", blob, zipfile.ZIP_STORED),
                ("version.txt", b"version 2\n", zipfile.ZIP_STORED)
            ]:
                z.writestr(zipfile.ZipInfo(name, (2024, 5, 3, 0, 0, 0)), body, compress_type=method)
            z.comment = b"Verified inventory on a synthetic volume"
        return output.getvalue()
    at = n*(count-1)-2
    size = at - pack(b"").rindex(b"PK\x05\x06")
    data = pack(hashlib.shake_256(b"synthetic inventory bytes").digest(size))
    assert data.rindex(b"PK\x05\x06") == at and n*(count-1)<len(data)<=n*count
    with zipfile.ZipFile(io.BytesIO(data)) as z:
        assert z.testzip() is None
with path.open("xb") as target:
    for i in range(count):
        start = stride*i*n
        target.seek(2*i*n)
        target.write(data[start:start+n])
        if stride==1 and i+1<count:
            target.write(b"T"*n)
    target.flush()
    os.fsync(target.fileno())
    if stride==1:
        # Remove separator ranges from the new file, preserving the data
        # extents in place. The kernel map below independently checks this.
        collapse=ctypes.CDLL(None,use_errno=True).fallocate
        collapse.argtypes=[ctypes.c_int,ctypes.c_int,ctypes.c_int64,ctypes.c_int64]
        collapse.restype=ctypes.c_int
        for i in reversed(range(count-1)):
            if collapse(target.fileno(),0x08,(2*i+1)*n,n)!=0:
                raise OSError(ctypes.get_errno(),"collapse temporary file")
        os.fsync(target.fileno())
assert path.read_bytes()==data
buf=bytearray(32+2048*56)
struct.pack_into("=QQIIII",buf,0,0,len(data),1,0,2048,0)
with path.open("rb") as target:
    fcntl.ioctl(target.fileno(),0xc020660b,buf,True)
assert struct.unpack_from("=I",buf,20)==(count,)
locations=[]
for i in range(count):
    at=32+i*56
    logical,physical,length=struct.unpack_from("=QQQ",buf,at)
    flags=struct.unpack_from("=I",buf,at+40)[0]
    assert flags==int(i==count-1) and logical==stride*i*n and length==n
    assert physical%n==0 and physical+n<=64<<20
    locations.append(physical)
assert len(set(locations))==count
print(json.dumps(dict(locations=locations,sha256=hashlib.sha256(data).hexdigest(),length=len(data))),flush=True)
PY
ours
sync -f "$mp"
release
cat "$img"
attach
test -f "$mp/lost" && test ! -L "$mp/lost"
ours
rm -- "$mp/lost"
sync -f "$mp"
release
cat "$img"

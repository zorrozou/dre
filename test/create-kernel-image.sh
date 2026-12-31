#!/bin/bash
# Feed to a private Linux mount namespace from the lab runner.
# All operations target a newly created regular image. Never accept a path.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
case "$1" in
  ext4|ext4-payload|ext4-reuse|ext4-sparse1|ext4-sparse2|ext4-sparse4|ext4-all|ext4-ends|ext4-seed|ext4-narrow) size=48M ;;
  ntfs-names-root-512|ntfs-names-root-1024|ntfs-names-root-2048|ntfs-names-root-4096|ntfs-names-512|ntfs-names-1024|ntfs-names-2048|ntfs-names-4096) size=64M ;;
  ntfs-mixed-512|ntfs-mixed-1024|ntfs-mixed-2048|ntfs-mixed-4096) size=48M ;;
  ntfs|ntfs-history|ntfs-lz|ntfs-list|ntfs-list-deleted|ntfs-copy-8192|ntfs-copy-16384|ntfs-copy-32768|ntfs-copy-65536) size=64M ;;
  xfs-empty-control|xfs-empty-held|xfs-empty-reset|xfs-timeline|xfs-timeline-held|xfs-timeline-empty|xfs|xfs-payload|xfs-payload-gone|xfs-tree|xfs-join|xfs-reuse|xfs-groups|xfs-groups-v4) size=384M ;;
  xfs-small|xfs-large|xfs-groups-small|xfs-groups-large|xfs-groups-v4-small|xfs-groups-v4-large|xfs-groups-v4-tree-small|xfs-groups-v4-ranges-small|xfs-groups-v4-tree-large|xfs-groups-v4-tree-mid|xfs-groups-v4-block-small|xfs-groups-v4-block-large|xfs-groups-v4-block-mid|xfs-groups-v4-leaf-small|xfs-groups-v4-leaf-large|xfs-groups-v4-leaf-mid|xfs-groups-v4-leaf-holes|xfs-groups-v4-mapleaf-small|xfs-groups-v4-mapleaf-large|xfs-groups-v4-mapleaf-mid|xfs-groups-v4-node-small|xfs-groups-v4-node-mid|xfs-groups-v4-node-large|xfs-groups-v4-depth-mid|xfs-groups-v4-links-mid|xfs-groups-v4-links-large|xfs-groups-v4-links-small|xfs-groups-v4-links-2k|xfs-groups-v4-links-tables|xfs-groups-v4-links-sparse|xfs-groups-v4-links-twoholes|xfs-groups-v4-links-split|xfs-groups-dense|xfs-groups-ranges-small|xfs-groups-zeros-small) size=387M ;;
  *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-lab.XXXXXXXXXX)
mkdir "$lab/m"
cleanup() {
  if mountpoint -q "$lab/m"; then umount "$lab/m" || return 1; fi
  rm -f -- "$lab/disk.img" "$lab/payload"
  rmdir "$lab/m" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s "$size" "$lab/disk.img"
test -f "$lab/disk.img" && test ! -L "$lab/disk.img"
verify_fixture_mount() {
    local source
    source=$(findmnt -nro SOURCE --mountpoint "$lab/m")
    [[ $source =~ ^/dev/loop[0-9]+$ ]]
    test "$(losetup -n -O BACK-FILE "$source")" = "$lab/disk.img"
    awk -v m="$lab/m" -v dev="$source" '$5 == m && $(NF-1)==dev {ok=1} END {exit !ok}' /proc/self/mountinfo
}
case "$1" in
  ext4-sparse1|ext4-sparse2|ext4-sparse4|ext4-all|ext4-ends|ext4-seed|ext4-narrow)
    block=4096
    features=metadata_csum,^metadata_csum_seed,^sparse_super2
    case "$1" in
      ext4-sparse1) block=1024 ;;
      ext4-sparse2) block=2048 ;;
      ext4-narrow) features=metadata_csum,^64bit,^metadata_csum_seed,^sparse_super2 ;;
      ext4-ends) features=metadata_csum,sparse_super2 ;;
      ext4-seed) features=metadata_csum,metadata_csum_seed ;;
      ext4-all) features=metadata_csum,^resize_inode,^sparse_super,^sparse_super2 ;;
    esac
    mkfs.ext4 -q -F -b "$block" -g 1024 -O "$features" -E lazy_itable_init=0,lazy_journal_init=0 "$lab/disk.img" >&2
    mount -t ext4 -o loop,nosuid,nodev,noexec,nodiscard,noatime "$lab/disk.img" "$lab/m"
    verify_fixture_mount ;;
  ext4|ext4-payload|ext4-reuse)
    mkfs.ext4 -F -q -U 01234567-89ab-cdef-1234-56789abcde01 -b 4096 \
        -E lazy_itable_init=0,lazy_journal_init=0 "$lab/disk.img" >&2
    mount -t ext4 -o loop,nosuid,nodev,noexec,nodiscard,noatime "$lab/disk.img" "$lab/m" ;;
  xfs-empty-control|xfs-empty-held|xfs-empty-reset)
    mkfs.xfs -f -q -b size=4096 -m crc=1,reflink=1 -d agcount=4 "$lab/disk.img" >&2
    mount -t xfs -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
    verify_fixture_mount
    python3 -I - "$lab/m" "$1" >&2 <<'PY'
from pathlib import Path
import os, sys, subprocess, json
d=Path(sys.argv[1])/"controls"
d.mkdir()
def flush():
    subprocess.run(["sync","-f",d],check=True)
for prefix in ("live","gone"):
    for name,size in (("empty",0),("sparse",1),("holes",65577),("cut",0),("changed",131095),("mixed",12837)):
        path=d/(prefix+"-"+name)
        with path.open("xb") as f:
            if name in ("cut","changed"):
                f.write(b"before"*2048)
                f.flush()
                os.fsync(f.fileno())
                flush()
                os.ftruncate(f.fileno(),0)
                os.fsync(f.fileno())
                flush()
            os.ftruncate(f.fileno(),size)
            if name=="mixed":
                assert os.pwrite(f.fileno(),b"current",8192)==7
            os.fsync(f.fileno())
        flush()
        value=path.read_bytes()
        assert value==(bytes(8192)+b"current"+bytes(size-8199) if name=="mixed" else bytes(size))
        if name!="mixed":
            assert path.stat().st_blocks==0
        print("DRE-MAP",path.name,json.dumps(path.stat().st_ino),flush=True)
for path in sorted(d.glob("gone-*")):
    if sys.argv[2]=="xfs-empty-control":
        path.unlink()
        flush()
        continue
    with path.open("r+b") as stream:
        path.unlink()
        flush()
        if sys.argv[2]=="xfs-empty-reset":
            os.ftruncate(stream.fileno(),0)
            os.fsync(stream.fileno())
            flush()
    flush()
PY
    umount "$lab/m"
    cat "$lab/disk.img"
    exit 0 ;;
  xfs-timeline|xfs-timeline-held|xfs-timeline-empty)
    mkfs.xfs -f -q -b size=4096 -m crc=1,reflink=1 -d agcount=4 "$lab/disk.img" >&2
    for stage in prior later base; do
      mount -t xfs -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
      verify_fixture_mount
      python3 -I - "$lab/m" "$stage" "$1" >&2 <<'PY'
import ctypes
from hashlib import shake_256
import json
import os
from pathlib import Path
import subprocess
import sys

root, stage = Path(sys.argv[1])/"project", sys.argv[2]
fd = os.open(root.parent, os.O_RDONLY|os.O_DIRECTORY)
syncfs = ctypes.CDLL(None,use_errno=True).syncfs


def commit():
    if syncfs(fd) != 0:
        raise OSError(ctypes.get_errno(), "syncfs")


def payload(name):
    return shake_256(name.encode()).digest(2*65536+6117)


def report(key, value):
    print("DRE-MAP", stage+"-"+key, json.dumps(value), flush=True)


primary = root/"report"
alias = root/"alias"
copy = root/"copy"
shared = root/"shared"
clone = root/"retained"
unit = 131072
if stage == "prior":
    root.mkdir()
    primary.write_bytes(payload(stage))
    os.link(primary, alias)
    os.link(primary, copy)
    shared.write_bytes(shake_256(b"shared").digest(3*unit))
    commit()
    subprocess.run(["xfs_io", "-f", "-c", f"reflink {shared} {unit} 0 {unit}", str(clone)], check=True)
    commit()
    assert clone.read_bytes() == shared.read_bytes()[unit:2*unit]
    report("shared", shared.stat().st_ino)
    report("retained", clone.stat().st_ino)
elif stage == "later":
    assert primary.read_bytes() == payload("prior") and primary.stat().st_nlink == 3
    with primary.open("r+b") as stream:
        assert os.pwrite(stream.fileno(), payload(stage), 0) == len(payload(stage))
        os.fsync(stream.fileno())
    commit()
    assert copy.read_bytes() == payload(stage)
    primary.rename(root/"renamed")
    commit()
    primary = root/"renamed"
    alias.unlink()
    commit()
    copy.unlink()
    commit()
elif stage == "base":
    assert not primary.exists() and not (root/"renamed").exists()
    primary.write_bytes(payload(stage))
else:
    raise ValueError(stage)
commit()
report("report", primary.stat().st_ino)
if stage == "later":
    if sys.argv[3] in ("xfs-timeline-held","xfs-timeline-empty"):
        with primary.open("r+b") as old:
            primary.unlink()
            commit()
            os.ftruncate(old.fileno(), 0)
            os.fsync(old.fileno())
            commit()
            if sys.argv[3]=="xfs-timeline-empty":
                # Deliberately create a second metadata-only checkpoint
                # while the unlinked file is still open and empty.
                os.utime(old.fileno(),ns=(1900000000123456789,1900000000123456789))
                os.fsync(old.fileno())
                commit()
        # Force separate unlink, clear and retirement transactions.
        # Keep the middle clone openable and unchanged in every view.
        commit()
        with shared.open("r+b") as held:
            shared.unlink()
            commit()
            os.ftruncate(held.fileno(), 0)
            os.fsync(held.fileno())
            commit()
            if sys.argv[3]=="xfs-timeline-empty":
                # Deliberately create a second metadata-only checkpoint
                # while the unlinked file is still open and empty.
                os.utime(held.fileno(),ns=(1900000000123456789,1900000000123456789))
                os.fsync(held.fileno())
                commit()
    else:
        primary.unlink()
        shared.unlink()
    commit()
commit()
os.close(fd)
PY
      umount "$lab/m"
      cat "$lab/disk.img"
    done
    exit 0 ;;
  xfs|xfs-payload|xfs-payload-gone|xfs-tree|xfs-join|xfs-reuse|xfs-groups)
    mkfs.xfs -f -q -b size=4096 -m crc=1,reflink=1 -d agcount=4 "$lab/disk.img" >&2
    mount -t xfs -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
    verify_fixture_mount ;;
  xfs-small|xfs-large|xfs-groups-small|xfs-groups-large|xfs-groups-ranges-small|xfs-groups-zeros-small)
    if [[ $1 = *-small ]]; then block=1024 sector=512 groups=5
    else block=4096 sector=4096 groups=4; fi
    mkfs.xfs -f -q -b "size=$block" -s "size=$sector" -m crc=1,reflink=1 -d "agcount=$groups" "$lab/disk.img" >&2
    mount -t xfs -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
    verify_fixture_mount ;;
  xfs-groups-dense)
    mkfs.xfs -f -q -b size=1024 -s size=512 -m crc=1,reflink=1 -i size=512,sparse=0 -d agcount=5 "$lab/disk.img" >&2
    mount -t xfs -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
    verify_fixture_mount ;;
  xfs-groups-v4|xfs-groups-v4-small|xfs-groups-v4-large|xfs-groups-v4-tree-small|xfs-groups-v4-ranges-small|xfs-groups-v4-tree-large|xfs-groups-v4-tree-mid|xfs-groups-v4-block-small|xfs-groups-v4-block-large|xfs-groups-v4-block-mid|xfs-groups-v4-leaf-small|xfs-groups-v4-leaf-large|xfs-groups-v4-leaf-mid|xfs-groups-v4-leaf-holes|xfs-groups-v4-mapleaf-small|xfs-groups-v4-mapleaf-large|xfs-groups-v4-mapleaf-mid|xfs-groups-v4-node-small|xfs-groups-v4-node-mid|xfs-groups-v4-node-large|xfs-groups-v4-depth-mid|xfs-groups-v4-links-mid|xfs-groups-v4-links-large|xfs-groups-v4-links-small|xfs-groups-v4-links-2k|xfs-groups-v4-links-tables|xfs-groups-v4-links-sparse|xfs-groups-v4-links-twoholes|xfs-groups-v4-links-split)
    block=4096 sector=512 groups=4 inode=256 type=1
    if [[ $1 = *-small ]]; then block=1024 groups=5 type=0
    elif [[ $1 = xfs-groups-v4-links-2k ]]; then block=2048 groups=5
    elif [[ $1 = *-large ]]; then sector=4096 inode=512; fi
    mkfs.xfs -f -q -b "size=$block" -s "size=$sector" -m crc=0,finobt=0 \
        -n "ftype=$type" -i "size=$inode" -d "agcount=$groups" "$lab/disk.img" >&2
    mount -t xfs -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
    verify_fixture_mount ;;
  ntfs-names-*)
    cluster=${1##*-}
    mkntfs -Q -F -s 512 -c "$cluster" -p 0 -H 255 -S 63 -L DRE "$lab/disk.img" >&2
    mount -t ntfs3 -o loop,nosuid,nodev,noexec,noatime "$lab/disk.img" "$lab/m"
    verify_fixture_mount
    python3 -I - "$lab/m" "$1" >&2 <<'PY'
from hashlib import shake_256
import json
import os
from pathlib import Path
import sys

root = Path(sys.argv[1])
def mark(key, path):
    print("DRE-MAP", key, json.dumps(path.stat().st_ino))

groups = (("small", 3), ("wide", 144))
if sys.argv[2].startswith("ntfs-names-root-"):
    groups = (("small", 3), ("root", 144))
for group, count in groups:
    p = root if group == "root" else root/group
    if p != root:
        p.mkdir()
    mark(group, p)
    for i in range(count):
        label = ("analysis", "r\u00e9sum\u00e9", "\u6587\u4ef6")[i] if i < 3 else f"entry-{i:03}-"+"z"*13
        item = p/label
        key = f"{group}-{i}"
        item.write_bytes(shake_256(key.encode()).digest(12447 if i == 0 else 97+i))
        mark(key, item)
        if i == 0:
            os.link(item, p/"copy")
            assert item.stat().st_nlink == 2
PY
    umount "$lab/m"
    cat "$lab/disk.img"
    exit 0 ;;
  ntfs-mixed-*)
    cluster=${1#ntfs-mixed-}
    mkntfs -Q -C -F -s 512 -c "$cluster" -p 0 -H 255 -S 63 -L DRE "$lab/disk.img" >&2
    python3 -I - "$lab" "$cluster" >&2 <<'PY'
import hashlib
from pathlib import Path
import subprocess
import sys
root=Path(sys.argv[1])
image=root/"disk.img"
n=int(sys.argv[2])*16
payload=root/"payload"
for i in range(-1,18):
    name=f"s{i:02}" if i>=0 else ""
    seed=name.encode() or b"default"
    if i<0 or i%4==0:
        data=(seed*n)[:n]+bytes(n)+hashlib.shake_256(seed).digest(n)+b"last"*511
    else:
        data=hashlib.shake_256(seed).digest(100+i)
    payload.write_bytes(data)
    args=("-N",name) if name else ()
    subprocess.run(["ntfscp","-q",*args,image,payload,"/report"],check=True)
PY
    cat "$lab/disk.img"
    mount -t ntfs3 -o loop,nosuid,nodev,noexec,noatime "$lab/disk.img" "$lab/m"
    verify_fixture_mount
    test -f "$lab/m/report" && test ! -L "$lab/m/report"
    rm -- "$lab/m/report"
    umount "$lab/m"
    cat "$lab/disk.img"
    exit 0 ;;
  ntfs-lz)
    mkntfs -Q -C -F -s 512 -c 4096 -p 0 -H 255 -S 63 -L DRE "$lab/disk.img" >&2
    python3 -I - "$lab/payload" <<'PY'
import hashlib
import sys
from pathlib import Path
data = b"after unlink, " * 4681 + b"ab"
assert len(data) == 65536
data += (hashlib.shake_256(b"entropy").digest(512)*8 + bytes(4096))*8
data += b"last" * 1961
Path(sys.argv[1]).write_bytes(data)
PY
    ntfscp -q "$lab/disk.img" "$lab/payload" /prior >&2
    ntfscat "$lab/disk.img" /prior | cmp - "$lab/payload"
    ntfscluster -F /prior "$lab/disk.img" >&2
    mount -t ntfs3 -o loop,nosuid,nodev,noexec,noatime "$lab/disk.img" "$lab/m" ;;
  ntfs|ntfs-history|ntfs-list|ntfs-list-deleted|ntfs-copy-*)
    cluster=4096
    if [[ $1 == ntfs-copy-* ]]; then cluster=${1#ntfs-copy-}; fi
    mkntfs -Q -F -s 512 -c "$cluster" -p 0 -H 255 -S 63 -L DRE "$lab/disk.img" >&2
    mount -t ntfs3 -o loop,nosuid,nodev,noexec,noatime "$lab/disk.img" "$lab/m" ;;
esac
mountpoint -q "$lab/m"
if [[ $1 == ntfs-history ]]; then
    # Emit six detached views from a single temporary filesystem, only
    # after each clean unmount. Record IDs before deletion independently.
    for stage in 0 1 2 3 4 5; do
        if (( stage > 0 )); then
            mount -t ntfs3 -o loop,nosuid,nodev,noexec,noatime "$lab/disk.img" "$lab/m"
        fi
        verify_fixture_mount
        python3 -I - "$lab/m" "$stage" >&2 <<'PY'
import hashlib
import json
import os
from pathlib import Path
import sys
root=Path(sys.argv[1])
stage=int(sys.argv[2])
folder=root/"project"
path=folder/"report"
def payload(n):
    return hashlib.shake_256(("NT03-history-"+str(n)).encode()).digest(8*4096+77 if n==2 else 32*4096+11)
if stage==0:
    folder.mkdir()
    path.write_bytes(payload(0))
    os.link(path,folder/"alias")
    (folder/"empty").touch()
    (folder/"small").write_bytes(b"abc")
    (root/"remain").write_bytes(b"stable")
elif stage==1:
    for name in ("report","alias","small","empty"):
        (folder/name).unlink()
elif stage==2:
    path.write_bytes(payload(stage))
    os.link(path,folder/"second")
elif stage==3:
    for name in ("report","second"):
        (folder/name).unlink()
    folder.rmdir()
    folder.mkdir()
    path.write_bytes(payload(stage))
    (folder/"small").write_bytes(b"xyz")
elif stage==4:
    for name in ("small","report"):
        (folder/name).unlink()
    folder.rmdir()
    folder.mkdir()
    path.write_bytes(payload(stage))
    (folder/"small").write_bytes(b"xyz2")
else:
    path.unlink()
assert (root/"remain").read_bytes()==b"stable"
if stage not in (1,5):assert path.read_bytes()==payload(stage)
items={str(p.relative_to(root)):p.stat().st_ino for p in (root/"remain",folder,*folder.iterdir())}
print("DRE-MAP",stage,json.dumps(items),flush=True)
PY
        sync -f "$lab/m"
        umount "$lab/m"
        cat "$lab/disk.img"
    done
    exit 0
fi
python3 -I - "$lab/m" "$1" >&2 <<'PY'
from pathlib import Path
import ctypes
import os
import sys
root = Path(sys.argv[1])
fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY)
libc = ctypes.CDLL(None, use_errno=True)
def commit():
    if libc.syncfs(fd) != 0:
        raise OSError(ctypes.get_errno(), "syncfs")

if sys.argv[2] in ("ext4-payload","xfs-payload","xfs-payload-gone"):
    import json
    import fcntl
    import struct
    mib=1<<20
    path=root/"sparse"
    with path.open("xb") as f:
        for at,body in [(0,b"A"*4096),(mib,bytes(4096)),(2*mib,b"C"*mib),(4*mib,b"D"*4096)]:
            assert os.pwrite(f.fileno(),body,at)==len(body)
        os.posix_fallocate(f.fileno(),3*mib+131072,4096)
        os.ftruncate(f.fileno(),5*mib+37)
        os.fsync(f.fileno())
        b=bytearray(32+64*56)
        struct.pack_into("=QQIIII",b,0,0,5*mib+37,1,0,64,0)
        fcntl.ioctl(f.fileno(),0xc020660b,b,True)
        n=struct.unpack_from("=I",b,20)[0]
        assert 0<n<64
        runs=[]
        for i in range(n):
            here=32+i*56
            a,p,size=struct.unpack_from("=QQQ",b,here)
            flags=struct.unpack_from("=I",b,here+40)[0]
            assert not flags&~0x801
            runs.append([a,p,size,bool(flags&0x800)])
        assert flags&1
        print("DRE-MAP sparse",json.dumps(runs),flush=True)
    commit()
    if sys.argv[2].endswith("-gone"):
        path.unlink()
        commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2] in ("ntfs-list", "ntfs-list-deleted"):
    import hashlib
    import struct
    path = root / "report"
    with path.open("xb") as out:
        os.setxattr(out.fileno(), "system.ntfs_attrib", struct.pack("<I", 0x200))
        for i in range(416):
            out.seek(i*8192)
            out.write(hashlib.shake_256(str(i).encode()).digest(4096))
    commit()
    inode = path.stat().st_ino
    assert path.stat().st_size == 831*4096
    # NTFS3 can report the logical size in st_blocks. The offline oracle
    # verifies all 416 written clusters and 415 sparse holes separately.
    assert int.from_bytes(os.getxattr(path, "system.ntfs_attrib"), "little") & 0x200
    print("DRE-NTLIST", inode)
    if sys.argv[2] == "ntfs-list-deleted":
        path.unlink()
        commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2] == "ntfs-lz":
    prior = root / "prior"
    assert prior.read_bytes() == (root.parent / "payload").read_bytes()
    prior.unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2] in ("ext4-reuse", "xfs-reuse"):
    import struct
    import fcntl
    import json
    def capture(path):
        # Linux FS_IOC_FIEMAP on the dedicated amd64 fixture host only.
        buf = bytearray(32 + 256*56)
        length = path.stat().st_size
        struct.pack_into("=QQIIII", buf, 0, 0, length, 1, 0, 256, 0)
        with path.open("rb") as stream:
            fcntl.ioctl(stream.fileno(), 0xc020660b, buf, True)
        count = struct.unpack_from("=I", buf, 20)[0]
        assert 0 < count < 256
        runs = []
        for i in range(count):
            at = 32 + i*56
            logical, physical, size = struct.unpack_from("=QQQ", buf, at)
            flags = struct.unpack_from("=I", buf, at+40)[0]
            assert not flags & ~1
            runs.append([logical, physical, min(size, length-logical)])
        assert flags & 1 and sum(r[2] for r in runs) == length
        print("DRE-MAP", path.name, json.dumps(runs), flush=True)
    large = sys.argv[2] == "xfs-reuse"
    blocks = 6144 if large else 1024
    margin = 1536 if large else 320
    # Two distinct inodes. Force a second owner to reuse part of a file's
    # released range, commit the change and then release that owner too.
    folder = root / "reuse"
    folder.mkdir()
    original = folder / "original"
    successor = folder / "successor"
    original.write_bytes(b"A" * (blocks * 4096))
    successor.touch()
    commit()
    with (folder / "space").open("xb") as filler:
        free = os.statvfs(folder).f_bfree
        os.posix_fallocate(filler.fileno(), 0, (free-margin)*4096)
    commit()
    capture(original)
    original.unlink()
    commit()
    successor.write_bytes(b"B" * (blocks//2 * 4096))
    commit()
    capture(successor)
    successor.unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2] == "xfs-join":
    # Independent structural Lucene envelope matching the unprivileged
    # oracle. No fixture path or caller-controlled data reaches this script.
    import struct
    import zlib
    payload = bytearray.fromhex("3fd76c1714") + b"Lucene90CompoundData"
    payload += bytes(4) + bytes(range(16)) + bytes(1)
    payload += bytes((3+7*j) % 251 for j in range(4256-len(payload)))
    payload += bytearray.fromhex("c02893e800000000")
    payload += struct.pack(">Q", zlib.crc32(payload))
    folder = root / "project"
    folder.mkdir()
    victim = folder / "index.cfs"
    victim.write_bytes(payload)
    commit()
    victim.unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2] == "xfs-tree":
    # Distinct block and multi-block directories. Alternating sparse data
    # requires more extent records than a v3 inode's literal area can hold.
    target = root / "sparse"
    with target.open("xb") as stream:
        for index in range(41):
            stream.seek(index * 8192)
            stream.write(bytes([65 + index]) * 4096)
        stream.flush()
        os.fsync(stream.fileno())
    commit()
    for folder_name, count in (("medium", 20), ("wide", 151)):
        folder = root / folder_name
        folder.mkdir()
        for i in range(count):
            os.link(target, folder / (str(i).zfill(4) + "-" + "n" * 47))
            if i % 20 == 19:
                commit()
        commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2]=="xfs-groups-v4-links-split":
    import json
    parent=root/"catalog"
    parent.mkdir()
    children=[parent/"north",parent/"south"]
    for child in children:
        child.mkdir()
    commit()
    ordinary=[]
    invoices=[]
    for child in children:
        ids=[]
        for i in range(17500):
            path=child/f"live-{i:05d}"
            path.touch(exist_ok=False)
            ids.append(path.stat().st_ino)
        ordinary.append(ids)
        rows=[]
        for i in range(24):
            path=child/f"invoice-{i:03d}.csv"
            path.touch(exist_ok=False)
            rows.append(path.stat().st_ino)
        invoices.append(rows)
    commit()
    print("DRE-MAP","roots",json.dumps([p.stat().st_ino for p in (root,parent,*children)]),flush=True)
    print("DRE-MAP","ordinary",json.dumps(ordinary),flush=True)
    print("DRE-MAP","invoices",json.dumps(invoices),flush=True)
    for child in children:
        for i in (7,16):
            (child/f"invoice-{i:03d}.csv").unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2].startswith("xfs-groups-v4-links-"):
    import json
    folder=root/"catalog"
    folder.mkdir()
    commit()
    ids=[]
    children=[]
    holes=sys.argv[2].endswith(("-sparse","-twoholes"))
    suffix="x"*210 if sys.argv[2].endswith(("-tables","-twoholes")) else ""
    remove=[]
    for i in range(36026 if holes else 35002):
        if i in (37,35700 if holes else 34600):
            child=folder/("north" if i==37 else "south")
            child.mkdir()
            children.append(child)
        else:
            p=folder/f"live-{i:05d}{suffix}"
            p.touch(exist_ok=False)
            if holes and (500<=i<1012 or 34720<=i<35232):
                remove.append(p)
            else:
                ids.append(p.stat().st_ino)
    commit()
    if remove:
        print("DRE-MAP","removed",json.dumps([p.stat().st_ino for p in remove]),flush=True)
    for p in remove:
        p.unlink()
    if remove:
        commit()
    print("DRE-MAP","roots",json.dumps([p.stat().st_ino for p in (root,folder,*children)]),flush=True)
    print("DRE-MAP","entries",json.dumps(ids),flush=True)
    reports=[]
    for child in children:
        group=[]
        for j in range(24):
            path=child/f"invoice-{j:03d}.csv"
            path.touch(exist_ok=False)
            group.append(path)
        reports.append(group)
    commit()
    print("DRE-MAP","invoices",json.dumps([[p.stat().st_ino for p in group] for group in reports]),flush=True)
    for group in reports:
        for j in (7,16):
            group[j].unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2]=="xfs-groups-v4-depth-mid":
    import hashlib,json
    folder=root/"catalog"
    folder.mkdir()
    commit()
    print("DRE-MAP","roots",json.dumps([root.stat().st_ino,folder.stat().st_ino]),flush=True)
    paths=[]
    for i in range(208000):
        name=hashlib.shake_256(str(i).encode()).hexdigest(5)
        path=folder/name
        path.touch(exist_ok=False)
        paths.append(path)
    commit()
    print("DRE-MAP","entries",json.dumps([p.stat().st_ino for p in paths]),flush=True)
    for i in (7,111,129,540,668,841,1056,1237,1544,1648,2422,3098,4019,4795,5502,5815,6224,7488,8172,8804,9165,9641,21868,73711,136086,92246,101010,137777,166666,185123,201199,207989):
        paths[i].unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2].startswith("xfs-groups-v4-node-"):
    import hashlib,json
    folder=root/"catalog"
    folder.mkdir()
    commit()
    print("DRE-MAP","roots",json.dumps([root.stat().st_ino,folder.stat().st_ino]),flush=True)
    paths=[]
    for i in range(1312):
        name="tree-%04d-"%i+hashlib.shake_256(str(i).encode()).hexdigest(115)+".bin"
        path=folder/name
        with path.open("xb") as f:
            os.posix_fallocate(f.fileno(),0,4096)
        paths.append(path)
    commit()
    print("DRE-MAP","entries",json.dumps([p.stat().st_ino for p in paths]),flush=True)
    for i in (7,8,9,76,114,149,150,183,251,370,446,600,771,909,1032,1169,1297):
        paths[i].unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2].startswith("xfs-groups-v4-mapleaf-"):
    import hashlib,json
    folder=root/"catalog"
    folder.mkdir()
    commit()
    print("DRE-MAP","roots",json.dumps([root.stat().st_ino,folder.stat().st_ino]),flush=True)
    paths=[]
    for i in range(472):
        name="deep-%03d-"%i+hashlib.shake_256(str(i).encode()).hexdigest(115)+".bin"
        path=folder/name
        with path.open("xb") as f:
            os.posix_fallocate(f.fileno(),0,4096)
        paths.append(path)
    commit()
    print("DRE-MAP","entries",json.dumps([p.stat().st_ino for p in paths]),flush=True)
    for i in (7,8,9,76,114,149,150,183,251,370,446):
        paths[i].unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2].startswith("xfs-groups-v4-leaf-"):
    import hashlib,json
    folder=root/"catalog"
    folder.mkdir()
    commit()
    print("DRE-MAP","roots",json.dumps([root.stat().st_ino,folder.stat().st_ino]),flush=True)
    paths=[]
    for i in range(204):
        name="leaf-%03d-"%i+hashlib.sha256(str(i).encode()).hexdigest()[:32]+".bin"
        path=folder/name
        path.touch(exist_ok=False)
        paths.append(path)
    commit()
    print("DRE-MAP","entries",json.dumps([p.stat().st_ino for p in paths]),flush=True)
    drop=(7,8,9,76,114,149,150,183)
    if sys.argv[2].endswith("-holes"):
        drop=(7,8,9,*range(63,126),149,150,183)
    for i in drop:
        paths[i].unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2].startswith("xfs-groups-v4-block-"):
    import hashlib,json
    folder=root/"catalog"
    folder.mkdir()
    commit()
    print("DRE-MAP","roots",json.dumps([root.stat().st_ino,folder.stat().st_ino]),flush=True)
    paths=[]
    for i in range(18):
        name="capture-%02d-full.dat"%i
        path=folder/name
        path.write_bytes(hashlib.shake_256(name.encode()).digest(2049+37*i))
        print("DRE-MAP","entry-%02d"%i,json.dumps([path.stat().st_ino]),flush=True)
        paths.append(path)
    commit()
    for i in (6,7,8,14):
        paths[i].unlink()
    commit()
    os.close(fd)
    sys.exit(0)

if sys.argv[2] in ("xfs-groups-v4-ranges-small","xfs-groups-ranges-small","xfs-groups-zeros-small"):
    import fcntl,json,struct
    unit=os.statvfs(root).f_bsize
    assert unit==1024
    count=12000 if sys.argv[2]=="xfs-groups-ranges-small" else 37000
    obj=root/"extent-file"
    with obj.open("xb") as f:
        os.posix_fallocate(f.fileno(),0,(2*count+2)*unit)
        commit()
        # Linux FIEMAP records the initial allocation, before any punch.
        # Every block of this synthetic file was preallocated, not written.
        arg=bytearray(32+16*56)
        struct.pack_into("=QQIIII",arg,0,0,(2*count+2)*unit,1,0,16,0)
        fcntl.ioctl(f.fileno(),0xc020660b,arg,True)
        n=struct.unpack_from("=I",arg,20)[0]
        assert 0<n<16
        runs=[]
        for j in range(n):
            loc=32+56*j
            row=struct.unpack_from("=QQQ",arg,loc)
            flags=struct.unpack_from("=I",arg,loc+40)[0]
            assert flags&0x800 and not flags&~0x801
            runs.append(row)
        assert flags&1 and sum(r[2] for r in runs)==(2*count+2)*unit
        print("DRE-MAP","initial",json.dumps(runs),flush=True)
        for i in range(count):
            if libc.fallocate(f.fileno(),3,ctypes.c_longlong((2*i+1)*unit),ctypes.c_longlong(unit))!=0:
                raise OSError(ctypes.get_errno(),"punch")
        commit()
        if sys.argv[2]=="xfs-groups-zeros-small":
            assert os.pwrite(f.fileno(),b"Q"*unit,0)==unit
            assert os.pwrite(f.fileno(),b"G"*unit,2*count*unit)==unit
            os.fsync(f.fileno())
            commit()
    print("DRE-MAP","sparse",json.dumps([obj.stat().st_ino,count]),flush=True)
    os.close(fd)
    sys.exit(0)

if sys.argv[2].startswith("xfs-groups-v4-tree"):
    import json
    (root/"set-00").mkdir()
    commit()
    filler=root/"f"
    filler.mkdir()
    unit=os.statvfs(filler).f_bsize
    assert unit in (1024,4096)
    # Keep separate runs in one file to force both free-space indexes
    # to grow. The directory with the test payloads stays small.
    obj=filler/"pad"
    intervals=320 if unit==1024 else 930
    with obj.open("xb") as stream:
        os.posix_fallocate(stream.fileno(),0,(2*intervals+6)*unit)
        commit()
        for i in range(intervals):
            if libc.fallocate(stream.fileno(),3,ctypes.c_longlong((2*i+1)*unit),ctypes.c_longlong(unit))!=0:
                raise OSError(ctypes.get_errno(),"punch")
        commit()
    print("DRE-MAP","filler",json.dumps([filler.stat().st_ino,obj.stat().st_ino]),flush=True)
    if unit==1024:
        for i in range(4900):
            (filler/str(i)).touch()
        commit()
    commit()

if sys.argv[2].startswith("xfs-groups"):
    import hashlib,json
    expired=[]
    for k in range(10):
        folder=root/("set-%02d"%k)
        if k!=0 or not sys.argv[2].startswith("xfs-groups-v4-tree"):
            folder.mkdir()
        for name, size in (("prior", 16390+k*103), ("live", 4221+k*3), ("empty",0)):
            path=folder/name
            tag="%02d-%s"%(k,name)
            body=hashlib.shake_256(tag.encode()).digest(size)
            path.write_bytes(body)
            print("DRE-MAP",tag,json.dumps([path.stat().st_ino,folder.stat().st_ino]),flush=True)
            if name!="live":
                expired.append(path)
        commit()
    if sys.argv[2] in ("xfs-groups","xfs-groups-v4"):
        alias=root/"set-05"/"child"
        alias.mkdir()
        os.link(root/"set-05"/"live",alias/"sample")
        print("DRE-MAP","child",json.dumps([alias.stat().st_ino]),flush=True)
        commit()
    for path in expired:
        path.unlink()
    commit()
    os.close(fd)
    sys.exit(0)

folder = root / "project"
folder.mkdir()
a, b, c = [folder / name for name in ("report.txt", "empty", "sometimes")]
a.write_bytes(b"DRE-kernel-data\n" * 8192 + b"EndOfRecord")
b.touch()
c.write_bytes(b"abc")
(folder / "alive").write_bytes(b"live")
commit()
os.link(a, folder / "report-link")
a.rename(folder / "renamed")
commit()
(folder / "renamed").unlink()
commit()
if sys.argv[2] == "xfs":
    import subprocess
    shared = folder / "shared.bin"
    shared.write_bytes(b"S" * 1048576 + b"M" * 1048576 + b"E" * 1048576)
    subprocess.run(["xfs_io", "-f", "-c", "reflink "+str(shared)+" 1048576 0 1048576",
                    str(folder / "shared-live")], check=True)
    commit()
    shared.unlink()
(folder / "report-link").unlink()
b.unlink()
c.unlink()
commit()
if sys.argv[2] == "ntfs" or sys.argv[2].startswith("ntfs-copy-"):
    os.link(folder / "alive", folder / "active-link")
    commit()
os.close(fd)
PY
umount "$lab/m"
cat "$lab/disk.img"

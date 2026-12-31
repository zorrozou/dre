#!/bin/bash
# Synthetic lab image only. No external paths, existing files or disks.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 2
case "$1" in 1024|2048|4096) ;; *) exit 2 ;; esac
case "$2" in small|gaps|removed-files|mixed-files|indexed|parent-index|parent-nodes|parent-deep|parent-node-history|parent-history-wrapped|legacy|inline|inline-old|inline-large|slots|sequence|rename-again|later|sequence-gap|tandem|window|interval|between16|between17|child-change|parent-change) ;; *) exit 2 ;; esac
lab=$(mktemp -d /tmp/dre-dirs.XXXXXXXX)
mkdir "$lab/m"
cleanup(){
    if mountpoint -q "$lab/m"; then umount "$lab/m" || return 1; fi
    rm -f -- "$lab/volume.img"
    rmdir "$lab/m" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
img=$lab/volume.img
if test "$2" = parent-history-wrapped; then test "$1" = 4096; fi
volume=64M
if test "$2" = parent-node-history && test "$1" = 4096; then volume=128M; fi
truncate -s "$volume" "$img"
test -f "$img" && test ! -L "$img"
features=metadata_csum,dir_index
if test "$2" = parent-deep; then test "$1" = 1024; features=$features,large_dir; fi
if test "$2" = legacy; then features=^metadata_csum,^uninit_bg,dir_index; fi
inode_args=()
if test "$volume" = 128M; then inode_args=(-J size=16); fi
case "$2" in
  inline|inline-large) features=inline_data,metadata_csum,^metadata_csum_seed; inode_args=(-I 256) ;;
  inline-old) features=inline_data,^metadata_csum,^uninit_bg; inode_args=(-I 256) ;;
esac
if test "$2" = inline-large; then inode_args=(-I 512); fi
extra=
if test "$2" = parent-index || test "$2" = parent-nodes || test "$2" = parent-deep || test "$2" = parent-node-history || test "$2" = parent-history-wrapped; then extra=,hash_seed=5394c347-6479-46cc-ad5e-6cde591a3abd; fi
mkfs.ext4 -F -q -b "$1" "${inode_args[@]}" -O "$features" -E lazy_itable_init=0,lazy_journal_init=0"$extra" "$img" >&2
# This pair tests adjacent commits. A deferred data allocation can
# otherwise add another transaction between the two parent pages.
layout=loop,noatime,nosuid,nodev,noexec,nodiscard
case "$2" in
    small|gaps|removed-files|mixed-files|indexed|parent-index|parent-nodes|parent-deep|parent-node-history|parent-history-wrapped|sequence|rename-again|later|sequence-gap|tandem|window|interval|between16|between17|child-change|parent-change) layout=$layout,nodelalloc,commit=60 ;;
esac
mount -t ext4 -o "$layout" "$img" "$lab/m"
mountpoint -q "$lab/m"
python3 -I - "$lab/m" "$2" >&2 <<'PY'
import ctypes
import json
import os
import sys

root = os.fsencode(sys.argv[1])
os.chdir(root)
rows = []


def remember(path):
    st = os.stat(path)
    parent, _, name = path.rpartition(b"/")
    rows.append([st.st_ino, os.stat(parent or b".").st_ino, name.hex(), st.st_blocks])


def add(path, data=None):
    if data is None:
        os.mkdir(path)
    else:
        with open(path, "xb") as f:
            f.write(data)
    remember(path)


fs = ctypes.CDLL(None, use_errno=True)


def commit():
    fd = os.open(".", os.O_RDONLY | os.O_DIRECTORY)
    try:
        if fs.syncfs(fd):
            raise OSError(ctypes.get_errno(), "syncfs")
    finally:
        os.close(fd)


if sys.argv[2] == "mixed-files":
    os.mkdir(b"project")
    remember(b"project")
    for leaf in (b"removed", b"\xff-old", "删除.txt".encode(), b"keep",
                 b"linked", b"move", b"replace", b"other"):
        add(b"project/" + leaf, b"data-" + leaf)
    os.link(b"project/linked", b"project/alias")
    remember(b"project/alias")
    add(b"project/sub")
    add(b"project/sub/inside", b"inside")
    commit()
    print("DRE_TRUTH", json.dumps(rows), flush=True)
    for leaf in (b"removed", b"\xff-old", "删除.txt".encode(), b"linked", b"alias", b"sub/inside"):
        os.unlink(b"project/" + leaf)
    os.rmdir(b"project/sub")
    os.rename(b"project/move", b"project/renamed")
    os.replace(b"project/other", b"project/replace")
    commit()
    sys.exit(0)


if sys.argv[2] in ("gaps","removed-files"):
    children = sys.argv[2] == "gaps"
    pending = []
    for i in range(73):
        parent = b"case-%03d" % i
        add(parent)
        if children:
            parent += b"/removed"
            add(parent)
        for j in range(1 + i % 3):
            path = parent + b"/draft-%d.txt" % j
            add(path, b"sample-" + path)
            pending.append(path)
    commit()
    print("DRE_TRUTH", json.dumps(rows), flush=True)
    for path in pending:
        os.unlink(path)
    if children:
        for i in range(73):
            os.rmdir(b"case-%03d/removed" % i)
    commit()
    sys.exit(0)


if sys.argv[2] in ("parent-nodes", "parent-deep", "parent-node-history", "parent-history-wrapped"):
    size = os.statvfs(".").f_bsize
    count = {1024: 700, 2048: 2100, 4096: 7400}[size]
    deep = sys.argv[2] == "parent-deep"
    if deep:
        count = 29000
    add(b"other.bin", b"outside")
    add(b"archive")
    add(b"archive/keep-0143.bin", b"ok-0143")
    historical = sys.argv[2] in ("parent-node-history", "parent-history-wrapped")
    if historical:
        anchors = [b"archive/anchor-%04d" % i for i in range((count+255)//256)]
        for a in anchors:
            add(a, a)
    for i in range(count):
        path = b"archive/key-%05d-" % i + b"x"*(240 if deep else 210)
        if historical:
            os.link(anchors[i//256], path)
            remember(path)
        elif i % 256 == 0:
            anchor = path
            add(path, b"registered-%05d" % i)
        else:
            os.link(anchor, path)
            remember(path)
    commit()
    if sys.argv[2] in ("parent-node-history", "parent-history-wrapped"):
        for i in range(3):
            add(b"archive/removed-%d" % i)
            add(b"archive/removed-%d/member.dat" % i, b"content-%d" % i)
        commit()
        print("DRE_TRUTH", json.dumps(rows), flush=True)
        for i in range(3):
            os.unlink(b"archive/removed-%d/member.dat" % i)
            os.rmdir(b"archive/removed-%d" % i)
        commit()
        sys.exit(0)
    print("DRE_TRUTH", json.dumps(rows), flush=True)
    sys.exit(0)


if sys.argv[2] == "parent-index":
    add(b"archive")
    for i in range(240):
        add(b"archive/keep-%04d.bin" % i, b"ok-%04d" % i)
    commit()
    for i in range(3):
        add(b"archive/removed-%d" % i)
        add(b"archive/removed-%d/member.dat" % i, b"content-%d" % i)
    commit()
    print("DRE_TRUTH", json.dumps(rows), flush=True)
    for i in range(3):
        os.unlink(b"archive/removed-%d/member.dat" % i)
        os.rmdir(b"archive/removed-%d" % i)
    commit()
    sys.exit(0)


if sys.argv[2] in ("sequence", "rename-again", "later", "sequence-gap", "tandem", "window", "interval", "between16", "between17", "child-change", "parent-change"):
    # Create everything before the first removal so the original slots can
    # be checked independently throughout the series.
    add(b"box")
    add(b"box/keep", b"ok"*8192 if sys.argv[2] == "between16" else b"ok")
    for i in range(3):
        path = b"box/start%d" % i
        os.mkdir(path)
        add(path+b"/note%d" % i, b"note")
    commit()
    for i in range(3):
        path = b"box/entry%d" % i
        os.rename(b"box/start%d" % i, path)
        remember(path)
        os.unlink(path+b"/note%d" % i)
        commit()
        if i == 1 and sys.argv[2] in ("interval", "between16", "between17", "child-change", "parent-change"):
            # Separate, committed updates. No entry is added to the parent.
            name = {"parent-change": b"box", "child-change": path}.get(sys.argv[2], b"box/keep")
            count = {"between16": 16, "between17": 17, "interval": 1}.get(sys.argv[2], 2)
            base = os.stat(name).st_mode & 0o777
            for j in range(count):
                os.chmod(name, base if j % 2 else base ^ 0o100)
                if sys.argv[2] == "between16":
                    os.chmod(b"box/start2/note2", 0o600 if j % 2 else 0o400)
                    if j in (6, 8):
                        os.truncate(name, 8192 if j == 6 else 2)
                commit()
        os.rmdir(path)
        if i == 2 or sys.argv[2] != "tandem":
            commit()
        if i == 1 and sys.argv[2] == "sequence-gap":
            os.chmod(b"box/keep", 0o400)
            commit()
    if sys.argv[2] == "window":
        a, b = b"box/keep", b"box/flip"
        for _ in range(60):
            os.rename(a, b)
            a, b = b, a
            commit()
    if sys.argv[2] in ("later", "rename-again"):
        os.rename(b"box/keep", b"box/entry0" if sys.argv[2] == "rename-again" else b"box/moved")
        commit()
        if sys.argv[2] == "rename-again":
            os.rename(b"box/entry0", b"box/keep")
            commit()
    print("DRE_TRUTH", json.dumps(rows), flush=True)
    sys.exit(0)

if sys.argv[2]=="slots":
    # Private synthetic files only. Compare the later inode roots with
    # the original mappings from the Linux amd64 fixture kernel.
    import fcntl
    import struct
    unit=os.statvfs(".").f_frsize
    assert unit in (1024,2048,4096)
    maps={}
    for path,total in (("keep",4),("cut",4),("gone",4),("tree",7),("reserved",1)):
        with open(path,"xb") as f:
            fd=f.fileno()
            if path=="reserved":
                os.posix_fallocate(fd,0,unit*3)
            else:
                for i in range(total):
                    assert os.pwrite(fd,bytes([i+1])*unit,i*4*unit)==unit
            os.fsync(fd)
            st=os.fstat(fd)
            v=bytearray(32+16*56)
            struct.pack_into("=QQIIII",v,0,0,st.st_size,1,0,16,0)
            fcntl.ioctl(fd,0xc020660b,v,True)
            count=struct.unpack_from("=I",v,20)[0]
            assert count==total
            runs=[]
            for k in range(count):
                at=32+56*k
                start,physical,length=struct.unpack_from("=QQQ",v,at)
                flags=struct.unpack_from("=I",v,at+40)[0]
                assert not flags&~0x801 and bool(flags&0x800)==(path=="reserved")
                assert not any(x%unit for x in (start,physical,length))
                runs.append([start//unit,physical//unit,length//unit,bool(flags&0x800)])
            assert flags&1
            maps[path]=[st.st_ino,runs]
    commit()
    print("DRE_ROOTS",json.dumps(maps),flush=True)
    os.truncate("cut",unit)
    os.unlink("gone")
    commit()
    sys.exit(0)

if sys.argv[2].startswith("inline"):
    add(b"box")
    # The first four names occupy 48 of the 56 bytes following the
    # recorded parent, forcing the next set into system.data.
    for name in (b"one",b"gone",b"sub",b"four",b"five",b"late",b"\xff-x","京".encode()):
        payload={b"sub":None,b"gone":b"body-1",b"late":b"body-2"}
        add(b"box/"+name,payload.get(name,name))
    add(b"box/sub/ok",b"linked")
    os.link(b"box/one",b"box/sub/also")
    remember(b"box/sub/also")
    commit()
    print("DRE_TRUTH",json.dumps(rows),flush=True)
    assert not os.stat(b"box").st_blocks and not os.stat(b"box/sub").st_blocks
    os.unlink(b"box/gone")
    os.unlink(b"box/late")
    commit()
    sys.exit(0)

add(b"kept")
if sys.argv[2] == "indexed":
    # Populate the index before the transaction containing the three
    # measured relationships. Cross-parent rename also commits "..".
    os.mkdir(b"kept/staging")
    for i in range(500):
        add(b"kept/staging/known-%04d-data.bin" % i, b"test")
    commit()
    os.rename(b"kept/staging", b"big")
    remember(b"big")
add(b"kept/visible.dat", b"live")
add(b"kept/former")
add(b"kept/former/a.txt", b"first")
add(b"kept/former/b.txt", b"second")
add(b"kept/former/nested")
add(b"kept/former/nested/\xff-old", b"opaque")
add("kept/former/nested/旧文件.txt".encode(), b"unicode")
add(b"kept/former/empty")
add(b"gone")
add(b"gone/once", b"gone")
os.link(b"kept/visible.dat", b"gone/old-link")
remember(b"gone/old-link")
commit()
print("DRE_TRUTH", json.dumps(rows), flush=True)
for folder in (b"kept/former", b"gone", b"big"):
    if os.path.isdir(folder):
        for base, dirs, files in os.walk(folder, topdown=False):
            for f in sorted(files):
                os.unlink(os.path.join(base, f))
            os.rmdir(base)
commit()
PY
umount "$lab/m"
cat "$img"

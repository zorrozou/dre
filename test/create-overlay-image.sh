#!/bin/bash
# No external arguments, real backing devices or existing directories.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" -le 1
profile=${1:-normal}
case "$profile" in normal|redirect|user|user-meta) ;; *) exit 2 ;; esac
lab=$(mktemp -d /tmp/dre-overlay.XXXXXXXXXX)
src="$lab/back"
view="$lab/view"
mkdir "$src" "$view"
dev=""
owns_disk() {
    [[ "$dev" =~ ^/dev/loop[0-9]+$ ]] &&
    test "$(cat "/sys/class/block/$(basename "$dev")/loop/backing_file")" = "$lab/back.img"
}
cleanup(){
    if mountpoint -q "$view"; then umount "$view" || return 1; fi
    if mountpoint -q "$src"; then umount "$src" || return 1; fi
    if test -n "$dev"; then
        owns_disk || return 1
        losetup --detach "$dev" || return 1
    fi
    rm -f -- "$lab/back.img"
    rmdir "$view" "$src" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 64M "$lab/back.img"
test -f "$lab/back.img" && test ! -L "$lab/back.img"
mkfs.ext4 -F -q -b 4096 -I 256 -E lazy_itable_init=0,lazy_journal_init=0 "$lab/back.img" >&2
dev=$(losetup --find --show --nooverlap "$lab/back.img")
owns_disk
mount -t ext4 -o nosuid,nodev,noexec,nodiscard,noatime "$dev" "$src"
mountpoint -q "$src"
owns_disk
awk -v src="$src" -v dev="$dev" '
  $5==src {for(i=7;i<=NF;i++)if($i=="-" && $(i+1)=="ext4" && $(i+2)==dev) n++}
  END {exit n!=1}
' /proc/self/mountinfo
mkdir "$src/base" "$src/upper" "$src/work"
python3 -I - "$src/base" "$profile" >&2 <<'PY'
from pathlib import Path
import hashlib
import os
import sys
base = Path(sys.argv[1])
for path, body in {
    "cfg/remove": b"gone",
    "cfg/replace": b"old",
    "cfg/mode": hashlib.shake_256(b"keep-base").digest(32771),
    "cfg/unchanged": b"immutable",
    "cfg/linked": b"two names",
    "tree/old": b"hidden by opaque directory",
    ".wh.literal": b"native",
    "mask": b"masked by a symlink",
    "keep": b"another name",
}.items():
    p = base / path
    p.parent.mkdir(exist_ok=True)
    p.write_bytes(body)
os.link(base / "cfg/linked", base / "cfg/alias")
os.setxattr(base / "cfg/mode","user.large",b"x"*1024)
if sys.argv[2] in ("user","user-meta"):
    middle=base.parent/"middle"
    for parent, items in (
        (base, {"layers/drop":b"masked by xattr", "layers/base":b"still visible",
                "layers/shared":b"old base", "layers/covered":b"base hidden",
                "below/old":b"hidden by middle", "cfg/second":b"old in base"}),
        (middle, {"layers/drop":b"", "layers/empty":b"", "layers/shared":b"middle",
                  "layers/covered":b"middle hidden", "below/only":b"second layer",
                  "cfg/second":b"masked by upper"}),
    ):
        for name,body in items.items():
            p=parent/name
            p.parent.mkdir(exist_ok=True,parents=True)
            p.write_bytes(body)
    os.setxattr(middle/"layers","user.overlay.opaque",b"x")
    os.setxattr(middle/"layers/drop","user.overlay.whiteout",b"y")
    os.setxattr(middle/"below","user.overlay.opaque",b"y")
    if sys.argv[2]=="user-meta":
        (base/"probe").write_bytes(b"lower")
        top=base.parent/"upper"/"probe"
        top.write_bytes(b"upper")
        os.setxattr(top,"user.overlay.metacopy",b"")
if sys.argv[2]=="redirect":
    for name,body in {
        "same/first/plain":b"lower",
        "same/first/nested/drop":b"remove me",
        "same/first/nested/replace":b"outdated",
        "same/first/nested/meta":hashlib.shake_256(b"redirect").digest(18001),
        "src/files/deep/item":b"cross-parent",
        "src/files/under":b"lower names",
        "dst/other":b"unrelated",
    }.items():
        p=base/name
        p.parent.mkdir(parents=True,exist_ok=True)
        p.write_bytes(body)
    os.link(base/"same/first/plain",base/"keep-alias")
PY
lower="$src/base"
opts=metacopy=on,redirect_dir=on
if [[ "$profile" = user* ]]; then
    lower="$src/middle:$src/base"
    opts=userxattr,metacopy=off,redirect_dir=nofollow
fi
mount -t overlay overlay -o "lowerdir=$lower,upperdir=$src/upper,workdir=$src/work,index=off,$opts,nosuid,nodev,noexec" "$view"
mountpoint -q "$view"
owns_disk
awk -v mp="$view" -v base="$lower" -v upper="$src/upper" '
  $5==mp {for(i=7;i<=NF;i++)if($i=="-" && $(i+1)=="overlay" && index($(i+3),"lowerdir=" base ",") && index($(i+3),"upperdir=" upper ",")) n++}
  END {exit n!=1}
' /proc/self/mountinfo
python3 -I - "$view" "$src/upper" "$profile" >&2 <<'PY'
from pathlib import Path
import hashlib
import json
import errno
import os
import stat
import sys
view, upper = map(Path, sys.argv[1:3])
user=sys.argv[3].startswith("user")
prefix="user.overlay." if user else "trusted.overlay."
if user:
    assert not (view/"layers/drop").exists() and not (view/"below/old").exists()
    assert (view/"layers/shared").read_bytes()==b"middle"
    assert (view/"layers/base").read_bytes()==b"still visible"
    (view/"cfg/second").unlink()
    (view/"layers/covered").write_bytes(b"fresh")
    (view/"below/top").write_bytes(b"top")
if sys.argv[3]=="redirect":
    (view/"same/first").rename(view/"same/renamed")
    (view/"src/files").rename(view/"dst/received")
    (view/"same/renamed/nested/drop").unlink()
    (view/"same/renamed/nested/replace").write_bytes(b"current")
    (view/"same/renamed/nested/meta").chmod(0o640)
    (view/"dst/received/added").write_bytes(b"upper only")
    for name in ("same/renamed","dst/received"):
        target=upper/name
        attrs={k:os.getxattr(target,k).hex() for k in os.listxattr(target) if k.startswith("trusted.overlay.")}
        print("DRE-MOVE",name,json.dumps(attrs,sort_keys=True),flush=True)
(view / "cfg/remove").unlink()
(view / "cfg/replace").write_bytes(b"new")
(view / "cfg/mode").chmod(0o640)
(view / "mask").unlink()
(view / "mask").symlink_to("keep")
(view / "tree/old").unlink()
(view / "tree").rmdir()
(view / "tree").mkdir()
(view / "tree/new").write_bytes(b"created")
(view / "cfg/new").write_bytes(b"entirely new")
if sys.argv[3]=="user-meta":
    try:
        (view/"probe").read_bytes()
    except PermissionError as e:
        assert e.errno==errno.EPERM
        print("DRE-USER-META error",e.errno,flush=True)
    else:
        raise AssertionError("kernel accepted a metacopy with userxattr")
# pathlib.rglob may silently suppress a failed directory read. Only the
# explicitly unsupported user metacopy may fail here. Never use DRE output
# to discover names or bytes in the independently mounted kernel view.
def all_paths(directory, names=None):
    for name in sorted(os.listdir(directory) if names is None else names):
        path=directory/name
        if sys.argv[3]=="user-meta" and path==view/"probe":
            continue
        yield path
        if stat.S_ISDIR(path.lstat().st_mode):
            yield from all_paths(path)

def read_files(names=None):
    result={}
    for p in all_paths(view,names):
        if stat.S_ISREG(p.lstat().st_mode):
            result[p.relative_to(view).as_posix()] = hashlib.sha256(p.read_bytes()).hexdigest()
    return result

if sys.argv[3]=="user-meta":
    # Only a root entry carries this marker. Look up the root name union
    # in the merged view, including subdirectory listings and file reads.
    # This fixture deletes no root name without replacing it.
    roots=set().union(*(os.listdir(upper.parent/name) for name in ("base","middle","upper")))
    assert "probe" in roots
    files=read_files(roots)
    assert len(files)==15
    try:
        listed=os.listdir(view)
    except PermissionError as e:
        assert e.errno==errno.EPERM
        print("DRE-ROOT user-meta direct",len(files),flush=True)
    else:
        assert set(listed)-{"probe"}==roots-{"probe"}
        assert read_files(listed)==files
        print("DRE-ROOT user-meta both",len(files),flush=True)
else:
    files=read_files()
print("DRE-MERGED",json.dumps(files,sort_keys=True),flush=True)
markers = {}
for p in all_paths(upper):
    attrs = {k:len(os.getxattr(p,k,follow_symlinks=False)) for k in
             os.listxattr(p,follow_symlinks=False) if k.startswith(prefix)}
    if attrs:
        markers[p.relative_to(upper).as_posix()] = attrs
print("DRE-MARKERS",json.dumps(markers,sort_keys=True),flush=True)
w = (upper / "cfg/remove").lstat()
assert stat.S_ISCHR(w.st_mode) and w.st_rdev == 0
assert os.getxattr(upper / "tree",prefix+"opaque") == b"y"
if user:
    second=(upper/"cfg/second").lstat()
    assert stat.S_ISCHR(second.st_mode) and second.st_rdev==0
    assert prefix+"metacopy" not in os.listxattr(upper/"cfg/mode")
    assert (upper/"cfg/mode").read_bytes()==hashlib.shake_256(b"keep-base").digest(32771)
    assert not {"layers/drop","below/old","cfg/second"} & files.keys()
else:
    assert os.getxattr(upper / "cfg/mode","trusted.overlay.metacopy") == b""
    assert (upper / "cfg/mode").stat().st_blocks < (view / "cfg/mode").stat().st_size//512
PY
umount "$view"
umount "$src"
cat "$lab/back.img"

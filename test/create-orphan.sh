#!/bin/bash
# Create snapshots of newly created disposable files in a private namespace.
# This script has no disk, directory or device arguments.
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
test "$#" = 1
block=4096
formatter=mkfs.ext4
extra=()
pair=0
linked=0
case "$1" in
  leaf-append[124]k-trio)
    linked=2
    pair=1
    set -- "${1%-trio}" ;;
  indirect-linked|indirect1k-linked|indirect2k-linked|double1k-linked|double2k-linked|double4k-linked|deep1k-linked|sparse2k-linked|legacy128-linked)
    linked=1
    pair=1
    set -- "${1%-linked}" ;;
esac
case "$1" in
  leaves-data[124]k-pair|leaves-grow[124]k-pair|leaves-append[124]k-pair|leaves-shrink[124]k-pair|leaves-reduce[124]k-pair)
    pair=1
    set -- "${1%-pair}" ;;
  staged-tree[124]k-pair|staged-early[124]k-pair|staged-late[124]k-pair|staged-head[124]k-pair|staged-back[124]k-pair|staged-short[124]k-pair|staged-sparse[124]k-pair|staged-join[124]k-pair|staged-finish[124]k-pair|slice-first[124]k-pair|slice-last[124]k-pair|slice-inner[124]k-pair|slice-short[124]k-pair|slice-sparse[124]k-pair|slice-front[124]k-pair|reserve-left[124]k-pair|reserve-tail[124]k-pair|reserve-middle[124]k-pair|reserve-apart[124]k-pair|fill-left[124]k-pair|fill-tail[124]k-pair|fill-middle[124]k-pair|fill-apart[124]k-pair|edge-front[124]k-pair|edge-tail[124]k-pair|edge-both[124]k-pair|edge-many[124]k-pair|edge-inset[124]k-pair|edge-head[124]k-pair|hole-data[124]k-pair|hole-grow[124]k-pair|hole-append[124]k-pair|hole-shrink[124]k-pair|hole-reduce[124]k-pair|hole-skip[124]k-pair|leaf-data[124]k-pair|leaf-grow[124]k-pair|leaf-append[124]k-pair|leaf-shrink[124]k-pair|leaf-reduce[124]k-pair|multi-data[124]k-pair|multi-grow[124]k-pair|multi-append[124]k-pair|multi-reduce[124]k-pair|multi-shrink[124]k-pair|data[124]k-pair|grow[124]k-pair|append[124]k-pair|reduce[124]k-pair|shrink[124]k-pair|edited1k-pair|edited2k-pair|edited4k-pair|file-pair|chain-pair|inline-pair|indirect-pair|indirect1k-pair|indirect2k-pair|double1k-pair|double2k-pair|double4k-pair|deep1k-pair|sparse2k-pair|held1k-pair|held2k-pair|held4k-pair)
    pair=1
    set -- "${1%-pair}" ;;
esac
case "$1" in
  file) flags=orphan_file ;;
  leaves-data1k|leaves-grow1k|leaves-append1k|leaves-shrink1k|leaves-reduce1k|staged-tree1k|staged-early1k|staged-late1k|staged-head1k|staged-back1k|staged-short1k|staged-sparse1k|staged-join1k|staged-finish1k|slice-first1k|slice-last1k|slice-inner1k|slice-short1k|slice-sparse1k|slice-front1k|reserve-left1k|reserve-tail1k|reserve-middle1k|reserve-apart1k|fill-left1k|fill-tail1k|fill-middle1k|fill-apart1k|edge-front1k|edge-tail1k|edge-both1k|edge-many1k|edge-inset1k|edge-head1k|hole-data1k|hole-grow1k|hole-append1k|hole-shrink1k|hole-reduce1k|hole-skip1k|data1k|grow1k|append1k|reduce1k|shrink1k|leaf-data1k|leaf-grow1k|leaf-append1k|leaf-shrink1k|leaf-reduce1k|multi-data1k|multi-grow1k|multi-append1k|multi-reduce1k|multi-shrink1k) block=1024; flags=orphan_file ;;
  leaves-data2k|leaves-grow2k|leaves-append2k|leaves-shrink2k|leaves-reduce2k|staged-tree2k|staged-early2k|staged-late2k|staged-head2k|staged-back2k|staged-short2k|staged-sparse2k|staged-join2k|staged-finish2k|slice-first2k|slice-last2k|slice-inner2k|slice-short2k|slice-sparse2k|slice-front2k|reserve-left2k|reserve-tail2k|reserve-middle2k|reserve-apart2k|fill-left2k|fill-tail2k|fill-middle2k|fill-apart2k|edge-front2k|edge-tail2k|edge-both2k|edge-many2k|edge-inset2k|edge-head2k|hole-data2k|hole-grow2k|hole-append2k|hole-shrink2k|hole-reduce2k|hole-skip2k|data2k|grow2k|append2k|reduce2k|shrink2k|leaf-data2k|leaf-grow2k|leaf-append2k|leaf-shrink2k|leaf-reduce2k|multi-data2k|multi-grow2k|multi-append2k|multi-reduce2k|multi-shrink2k) block=2048; flags=^orphan_file ;;
  leaves-data4k|leaves-grow4k|leaves-append4k|leaves-shrink4k|leaves-reduce4k|staged-tree4k|staged-early4k|staged-late4k|staged-head4k|staged-back4k|staged-short4k|staged-sparse4k|staged-join4k|staged-finish4k|slice-first4k|slice-last4k|slice-inner4k|slice-short4k|slice-sparse4k|slice-front4k|reserve-left4k|reserve-tail4k|reserve-middle4k|reserve-apart4k|fill-left4k|fill-tail4k|fill-middle4k|fill-apart4k|edge-front4k|edge-tail4k|edge-both4k|edge-many4k|edge-inset4k|edge-head4k|hole-data4k|hole-grow4k|hole-append4k|hole-shrink4k|hole-reduce4k|hole-skip4k|data4k|grow4k|append4k|reduce4k|shrink4k|leaf-data4k|leaf-grow4k|leaf-append4k|leaf-shrink4k|leaf-reduce4k|multi-data4k|multi-grow4k|multi-append4k|multi-reduce4k|multi-shrink4k) block=4096; flags=orphan_file ;;
  edited1k) block=1024; flags=orphan_file,inline_data ;;
  edited2k) block=2048; flags=^orphan_file,inline_data ;;
  edited4k) flags=orphan_file,inline_data ;;
  held1k) block=1024; flags=orphan_file,inline_data ;;
  held2k) block=2048; flags=^orphan_file ;;
  held4k) flags=orphan_file ;;
  chain) flags=^orphan_file ;;
  legacy128) formatter=mkfs.ext3; flags=^orphan_file,^metadata_csum,^64bit,^extent; extra=(-I 128) ;;
  inline) flags=orphan_file,inline_data ;;
  indirect|double4k) flags=^orphan_file,^extent,^64bit ;;
  indirect1k|double1k|deep1k) block=1024; flags=^orphan_file,^extent,^64bit ;;
  indirect2k|double2k|sparse2k) block=2048; flags=^orphan_file,^extent,^64bit ;;
  prior1k|prior2k|prior4k|prior32|priorsmall|priortree)
    flags=orphan_file,metadata_csum,^sparse_super2
    extra=(-g 1024 -I 256)
    case "$1" in
      prior1k) block=1024 ;;
      prior2k) block=2048 ;;
      prior32) flags=$flags,^64bit ;;
      priorsmall) flags=$flags,inline_data,^metadata_csum_seed ;;
    esac ;;
  *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-orphan.XXXXXXXXXX)
mkdir "$lab/m"
cleanup() {
  if mountpoint -q "$lab/m"; then
    fsfreeze --unfreeze "$lab/m" 2>/dev/null || :
    umount "$lab/m" || return 1
  fi
  rm -f -- "$lab/disk.img" "$lab/copy" "$lab/linked"
  rmdir "$lab/m" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
truncate -s 64M "$lab/disk.img"
test -f "$lab/disk.img" && test ! -L "$lab/disk.img"
"$formatter" -Fq -b "$block" "${extra[@]}" -O "$flags" -E lazy_itable_init=0,lazy_journal_init=0 "$lab/disk.img" >&2
mount -t ext4 -o loop,nosuid,nodev,noexec,noatime,nodiscard "$lab/disk.img" "$lab/m"
mountpoint -q "$lab/m"
test "$(findmnt -n -o FSTYPE --mountpoint "$lab/m")" = ext4
leased=$(findmnt -n -o SOURCE --mountpoint "$lab/m")
case "$leased" in /dev/loop[0-9]*) ;; *) exit 3 ;; esac
test "$(losetup -j "$lab/disk.img" | cut -d: -f1)" = "$leased"
python3 -I - "$lab/m" "$1" "$linked" >&2 <<'PY'
import ctypes
import time
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
root = Path(sys.argv[1])
fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY)
lib = ctypes.CDLL(None, use_errno=True)
def commit():
    if lib.syncfs(fd):
        raise OSError(ctypes.get_errno(), "syncfs")
held = []
leaves = sys.argv[2].startswith("leaves-")
leaf = leaves or sys.argv[2].startswith("leaf-")
multi = leaf or sys.argv[2].startswith("multi-")
holes = sys.argv[2].startswith("hole-")
fill = sys.argv[2].startswith("fill-")
staged = sys.argv[2].startswith("staged-")
sliced = sys.argv[2].startswith("slice-")
edge = fill or staged or sliced or sys.argv[2].startswith(("edge-","reserve-"))
operation = sys.argv[2][:-2].removeprefix("leaf-").removeprefix("leaves-").removeprefix("multi-").removeprefix("hole-")
if fill:
    operation=operation.replace("fill-","reserve-",1)
block_change = edge or operation in ("data","grow","append","reduce","shrink","skip")
initial_size = 161201
if leaves:
    unit = os.statvfs(root).f_bsize
    cap = (unit-12)//12
    total = min(476, 2*cap+36)
    initial_size = total*unit-77
for name, n in [("stable", 5237), ("large", initial_size), ("short", 65), ("empty", 0), ("closed", 3431)]:
    p = root/name
    if sys.argv[2].startswith("held") and name=="stable":
        n=os.statvfs(root).f_bsize
    if sys.argv[2].startswith("held") and name=="large":
        b=os.statvfs(root).f_bsize
        with p.open("xb") as out:
            for i in (1,4,7,11,14,19):
                assert os.pwrite(out.fileno(),bytes([i])*b,i*b)==b
            for i in (3,9):
                os.posix_fallocate(out.fileno(),i*b,b)
            os.ftruncate(out.fileno(),n)
            os.fsync(out.fileno())
    elif name == "large" and edge:
        unit=os.statvfs(root).f_bsize
        if sliced or staged:
            window=operation
            operation={"slice-sparse":"reserve-sparse","staged-sparse":"reserve-sparse","slice-front":"reserve-front"}.get(window,"reserve-tail")
        edges={
            "reserve-sparse":[(2*unit,4*unit)],
            "reserve-front":[(28*unit,n)],
            "reserve-left":[(4*unit,n)],
            "reserve-tail":[(0,9*unit)],
            "reserve-middle":[(0,2*unit),(5*unit,n)],
            "reserve-apart":[(2*unit,4*unit),(9*unit,12*unit)],
            "edge-front":[(5*unit,n)],
            "edge-tail":[(0,13*unit)],
            "edge-both":[(3*unit,11*unit)],
            "edge-many":[(2*unit,4*unit),(7*unit,10*unit),(13*unit,16*unit)],
            "edge-inset":[(0,3*unit),(7*unit,11*unit),(15*unit,18*unit)],
            "edge-head":[(3*unit,5*unit),(9*unit,n)],
        }[operation]
        def write_ranges(out,blob):
            expected=bytearray(len(blob))
            for a,b in edges:
                assert os.pwrite(out.fileno(),blob[a:b],a)==b-a
                expected[a:b]=blob[a:b]
            return bytes(expected)
        with p.open("xb") as out:
            if operation.startswith("reserve-"):
                low,high={"reserve-sparse":(7*unit,30*unit),"reserve-front":(0,28*unit),
                          "reserve-left":(0,4*unit),"reserve-tail":(9*unit,n),
                          "reserve-middle":(2*unit,5*unit),"reserve-apart":(6*unit,8*unit)}[operation]
                os.posix_fallocate(out.fileno(),low,high-low)
            initial=write_ranges(out,hashlib.shake_256(b"large").digest(n))
            os.ftruncate(out.fileno(),n)
            os.fsync(out.fileno())
        assert p.read_bytes()==initial
    elif name == "large" and holes:
        unit=os.statvfs(root).f_bsize
        initial=hashlib.shake_256(b"large").digest(n)
        with p.open("xb") as out:
            assert os.pwrite(out.fileno(),initial[:3*unit],0)==3*unit
            assert os.pwrite(out.fileno(),initial[7*unit:],7*unit)==n-7*unit
            os.fsync(out.fileno())
        previous=initial[:3*unit]+bytes(4*unit)+initial[7*unit:]
        assert p.read_bytes()==previous
    elif name == "large" and multi:
        unit = os.statvfs(root).f_bsize
        ends = [0, 8*unit, 19*unit, n]
        order = (2, 0, 1)
        if leaves:
            ends = [i*unit for i in range(total)] + [n]
            order = [*range(0,total,2), *range(1,total,2)]
        elif leaf:
            ends = [i*3*unit for i in range(10)] + [n]
            order = (9, 0, 4, 7, 2, 6, 1, 5, 8, 3)
        with p.open("xb") as out, (root/"keep").open("xb") as other:
            for i in order:
                os.posix_fallocate(out.fileno(),ends[i],ends[i+1]-ends[i])
                os.posix_fallocate(other.fileno(),i*4*unit,4*unit)
            out.write(hashlib.shake_256(b"large").digest(n))
            out.flush()
            os.fsync(out.fileno())
    elif name == "large" and sys.argv[2].startswith("double"):
        unit = os.statvfs(root).f_bsize
        n = (12 + 2*(unit//4) + 5)*unit - 37
        p.write_bytes(hashlib.shake_256(b"double").digest(n))
    elif name == "large" and sys.argv[2] in ("deep1k", "sparse2k"):
        unit = os.statvfs(root).f_bsize
        slots = unit//4
        second = 12 + slots
        start = second + slots*slots if sys.argv[2] == "deep1k" else second
        with p.open("xb") as out:
            for i, index in enumerate((0, 11, start, start+slots+3)):
                assert os.pwrite(out.fileno(), bytes([i+1])*unit, index*unit) == unit
            os.ftruncate(out.fileno(), (start+slots+4)*unit-37)
    elif sys.argv[2]=="priortree" and name=="large":
        with p.open("xb") as out:
            for i in range(9):
                out.seek(8192*i)
                out.write(hashlib.shake_256(bytes([i])).digest(4096))
            out.truncate(n)
    else:
        p.write_bytes(hashlib.shake_256(name.encode()).digest(n))
    if name not in {"stable", "closed"}:
        writable = (sys.argv[2].startswith("edited") and name=="short") or (block_change and name=="large")
        held.append(p.open("r+b" if writable else "rb"))
    print(name, p.stat().st_ino)
commit()
def capture(name="copy"):
    subprocess.run(["fsfreeze", "--freeze", root], check=True)
    try:
        shutil.copyfile(root.parent/"disk.img", root.parent/name)
    finally:
        subprocess.run(["fsfreeze", "--unfreeze", root], check=True)
if sys.argv[3]=="1":
    capture()
elif sys.argv[3]=="2":
    capture("linked")
(root/"closed").unlink()
commit()
for stream in held:
    Path(stream.name).unlink()
    commit()
    assert os.fstat(stream.fileno()).st_nlink == 0
if sys.argv[2].startswith("edited"):
    # Two sync points with different bytes. Keep the same open file
    # descriptor, even after its last directory entry is removed.
    out, = [s for s in held if Path(s.name).name == "short"]
    for revision, length in enumerate((65, 81), 1):
        time.sleep(0.02)
        content = bytes([0x30+revision])*length
        assert os.pwrite(out.fileno(), content, 0) == length
        os.fsync(out.fileno())
        commit()
if block_change:
    out, = [s for s in held if Path(s.name).name == "large"]
    unit = os.statvfs(root).f_bsize
    step = 0 if edge else {"data": 0, "grow":111, "append":unit+111, "reduce":-unit-111, "shrink":-unit-111,"skip":0}[operation]
    if staged:
        previous=initial
        left=(low,low+3*unit)
        right=(high-2*unit,high)
        steps={"staged-head":(left,right),
               "staged-early":(left,right),
               "staged-late":(left,right),
               "staged-tree":((low+53,low+126),(high-unit+19,high-unit+92)),
               "staged-back":(right,left),
               "staged-short":((low+53,low+126),(high-150,high-77)),
               "staged-sparse":(left,right),
               "staged-join":(left,(low+3*unit,low+6*unit)),
               "staged-finish":(left,(low+3*unit,high))}[window]
    sequence=(1,2)
    if staged:
        sequence={"staged-early":(1,3,4),"staged-late":(1,2,3)}.get(window,(1,2,3,4))
    for seq in sequence:
        time.sleep(0.02)
        length=initial_size+step*seq
        data=hashlib.shake_256(b"write"+bytes([seq])).digest(length)
        if edge:
            if staged:
                lo,hi=steps[(seq-1)//2]
                assert low<=lo<hi<=high
                assert os.pwrite(out.fileno(),data[lo:hi],lo)==hi-lo
                data=previous[:lo]+data[lo:hi]+previous[hi:]
                previous=data
            elif sliced:
                lo,hi={"slice-first":(9*unit,12*unit),"slice-last":(length-2*unit+27,length),
                       "slice-inner":(19*unit,21*unit),"slice-short":(18*unit+53,18*unit+126),
                       "slice-sparse":(14*unit,17*unit),"slice-front":(24*unit,28*unit)}[window]
                assert low<=lo<hi<=high
                assert os.pwrite(out.fileno(),data[lo:hi],lo)==hi-lo
                data=initial[:lo]+data[lo:hi]+initial[hi:]
            elif fill and operation=="reserve-apart":
                assert os.pwrite(out.fileno(),data[low:high],low)==high-low
                data=initial[:low]+data[low:high]+initial[high:]
            elif fill:
                assert os.pwrite(out.fileno(),data,0)==length
            else:
                data=write_ranges(out,data)
        elif holes:
            if operation=="skip":
                at=(len(previous)+unit-1)//unit*unit+5*unit
                part=data[:unit+37]
                assert os.pwrite(out.fileno(),part,at)==len(part)
                data=previous+bytes(at-len(previous))+part
                length=len(data)
            elif operation=="shrink":
                data=previous[:length]
            else:
                data=previous[:7*unit]+data[7*unit:]
                assert os.pwrite(out.fileno(),data[7*unit:],7*unit)==length-7*unit
            previous=data
        elif operation=="shrink":
            data=hashlib.shake_256(b"large").digest(length)
        else:
            assert os.pwrite(out.fileno(),data,0)==length
        if step<0:
            os.ftruncate(out.fileno(),length)
        os.fsync(out.fileno())
        commit()
        assert os.pread(out.fileno(),length+1,0)==data
if sys.argv[3]!="1":
    capture()
for stream in held:
    stream.close()
os.close(fd)
PY
umount "$lab/m"
if [[ $linked = 2 ]]; then cat "$lab/linked"; fi
cat "$lab/copy"
if [[ $pair = 1 ]]; then cat "$lab/disk.img"; fi

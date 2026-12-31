#!/bin/bash
# Isolated test-server fixture. Only newly created files and their own loops.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
test "$#" = 1 && test "$(id -u)" = 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
# The deferred-release trial needs adjacent space images. Give
# asynchronous inode processing time around the two full group ends.
deferred_pair=0
if [ "$1" = xdeferred ]; then
    deferred_pair=1
    set -- xreserve
fi
held_alias=0
staggered=0
leaf_layout=0
# Hold only the renamed inode through its unlink. Match the ordinary
# and growing node fixtures except for its separate clear and close.
case "$1" in
    xaliasnodeheld|xaliasnodeheld1k|xaliasnodeheld4k)
        held_alias=1
        set -- "${1/nodeheld/node}"
        ;;
    xaliasgrownodeheld|xaliasgrownodeheld1k|xaliasgrownodeheld4k)
        held_alias=1
        set -- "${1/nodeheld/}"
        ;;
esac
case "$1" in
    xaliasgrow|xaliasgrow1k|xaliasgrow4k)
        leaf_layout=3
        set -- "${1/grow/block}"
        ;;
    xaliasnode|xaliasnode1k|xaliasnode4k)
        leaf_layout=2
        set -- "${1/node/block}"
        ;;
esac
case "$1" in
    xaliasgrowheld|xaliasgrowlast|xaliasblockgrowheld|xaliasblockgrowlast|\
    xaliasgrowheld1k|xaliasgrowlast1k|xaliasblockgrowheld1k|xaliasblockgrowlast1k|\
    xaliasgrowheld4k|xaliasgrowlast4k|xaliasblockgrowheld4k|xaliasblockgrowlast4k)
        leaf_layout=4
        held_alias=1
        if [[ "$1" == xaliasblockgrow* ]]; then leaf_layout=5; fi
        if [[ "$1" == *last* ]]; then held_alias=5; fi
        case "$1" in
            *1k) set -- xaliasblock1k ;;
            *4k) set -- xaliasblock4k ;;
            *) set -- xaliasblock ;;
        esac
        ;;
    xaliasleaflast|xaliasleaflast1k|xaliasleaflast4k)
        leaf_layout=1
        held_alias=5
        set -- "${1/leaflast/block}"
        ;;
    xaliasleafheld|xaliasleafheld1k|xaliasleafheld4k)
        leaf_layout=1
        held_alias=1
        set -- "${1/leafheld/block}"
        ;;
    xaliasleaf|xaliasleaf1k|xaliasleaf4k)
        leaf_layout=1
        set -- "${1/leaf/block}"
        ;;
esac
case "$1" in
    xaliasrepeat|xaliasrepeat1k|xaliasrepeat4k|xaliasblockrepeat|xaliasblockrepeat1k|xaliasblockrepeat4k)
        held_alias=7
        set -- "${1/repeat/}"
        ;;
    xaliasagainlast|xaliasagainlast1k|xaliasagainlast4k|xaliasblockagainlast|xaliasblockagainlast1k|xaliasblockagainlast4k)
        held_alias=8
        set -- "${1/againlast/}"
        ;;
    xaliasinitial|xaliasinitial1k|xaliasinitial4k|xaliasblockinitial|xaliasblockinitial1k|xaliasblockinitial4k)
        held_alias=6
        set -- "${1/initial/}"
        ;;
    xaliaslast1k|xaliaslast|xaliaslast4k|xaliasblocklast1k|xaliasblocklast|xaliasblocklast4k)
        held_alias=5
        set -- "${1/last/}"
        ;;
    xaliasagain|xaliasblockagain4k)
        held_alias=4
        set -- "${1/again/}"
        ;;
    xaliasempty|xaliasblockempty1k|xaliasblockempty4k)
        held_alias=2
        set -- "${1/empty/}"
        ;;
    xaliasstaggered)
        staggered=1
        held_alias=3
        set -- xalias
        ;;
    xaliasallocated)
        held_alias=3
        set -- xalias
        ;;
    xaliasheld|xaliasheld1k|xaliasheld4k|xaliasblockheld|xaliasblockheld1k|xaliasblockheld4k)
        held_alias=1
        set -- "${1/held/}"
        ;;
esac
case "$1" in
    xparent|xparent1k|xparent4k|xparenttree|xparenttree1k|xparenttree4k|xparenttreeextra|xparenttreeextra1k|xparenttreeextra4k) mode=parents ;;
    xexchange|xexchange1k|xexchange4k) mode=exchange ;;
    log|clean|rt|both|mixed|ordinary) mode=$1 ;;
    interleaved|xstaged|xstageedges|xstagedall|xreserve|xphys|xphysmulti|xcut|xcutmix|xcutreuse) mode=ordinary ;;
    refsmall|refdeep|ref1k|refremoved|rmap1k|rmap4k|rmapgone|rmapalias|xattr|xattr1k|xattrmany|xleaf|xleaf1k|xleaf4k|xnode|xnode1k|xnode4k|xnodedeep1k|xbma|xbma1k|xbma4k|xlinks|xlinks1k|xlinks4k|xalias|xalias1k|xalias4k|xaliasblock|xaliasblock1k|xaliasblock4k) mode=refcount ;;
    span|released) mode=mixed ;;
    *) exit 2 ;;
esac
lab=$(mktemp -d /tmp/dre-xfs-members.XXXXXXXX)
mp="$lab/m"
mkdir "$mp"
declare -a images=() devices=() flags=() options=()
frozen=0
owned() {
    local i=$1
    local dev=${devices[$i]}
    [[ "$dev" =~ ^/dev/loop[0-9]+$ ]] && test -b "$dev" &&
        test "$(losetup -n -O BACK-FILE "$dev")" = "${images[$i]}"
}
private_mount() {
    owned 0 && awk -v path="$mp" -v dev="${devices[0]}" '
        $5==path {
            for (i=7; i<=NF; i++) if ($i=="-" && $(i+1)=="xfs" && $(i+2)==dev) n++
        }
        END {exit n!=1}' /proc/self/mountinfo
}
release_all() {
    local i
    # A stopped XFS can reject stat. Inspect this namespace without
    # dereferencing the mount instead.
    if awk -v p="$mp" '$5==p {seen=1} END {exit !seen}' /proc/self/mountinfo; then
        private_mount || return 1
        if [ "$frozen" = 1 ]; then xfs_freeze -u "$mp" || return 1; fi
        umount -i -c "$mp" || return 1
    fi
    for i in "${!devices[@]}"; do
        owned "$i" && losetup -d "${devices[$i]}" || return 1
        unset 'devices[i]'
    done
}
cleanup() {
    release_all || return 1
    rm -f -- "$lab"/{data,log,rt}.img
    rmdir "$mp" "$lab"
}
trap cleanup EXIT
trap 'exit 2' INT TERM
make_image() {
    local i=${#images[@]}
    local file="$lab/$1.img"
    test ! -e "$file"
    truncate -s "$2" "$file"
    test -f "$file" && test ! -L "$file"
    images+=("$file")
    devices+=("$(losetup --find --show --nooverlap "$file")")
    owned "$i"
}
make_image data 1G
options=(nosuid nodev noexec nodiscard noatime)
if [ "$mode" = parents ]; then
    flags+=(-m rmapbt=1,reflink=1,metadir=0 -n parent=1)
    case "$1" in
        xparent|xparenttree|xparenttreeextra) flags+=(-b size=4096 -s size=512 -i exchange=0) ;;
        xparent1k|xparenttree1k|xparenttreeextra1k) flags+=(-b size=1024 -s size=512 -i size=512,sparse=0,exchange=0) ;;
        xparent4k|xparenttree4k|xparenttreeextra4k) flags+=(-b size=4096 -s size=4096 -i exchange=1) ;;
        *) exit 2 ;;
    esac
elif [ "$mode" = exchange ]; then
    flags+=(-m rmapbt=1,reflink=1,metadir=0 -n parent=0 -i exchange=1)
    case "$1" in
        xexchange) flags+=(-b size=4096 -s size=512) ;;
        xexchange1k) flags+=(-b size=1024 -s size=512 -i size=512,sparse=0) ;;
        xexchange4k) flags+=(-b size=4096 -s size=4096) ;;
        *) exit 2 ;;
    esac
elif [ "$mode" = refcount ]; then
    if [ "$1" = rmap1k ]; then
        flags+=(-m rmapbt=1,reflink=1 -b size=1024 -s size=512 -i size=512,sparse=0)
    elif [ "$1" = rmap4k ] || [ "$1" = rmapgone ] || [ "$1" = rmapalias ] || [ "$1" = xattr ] || [ "$1" = xattrmany ] || [ "$1" = xleaf ] || [ "$1" = xnode ] || [ "$1" = xbma ] || [ "$1" = xlinks ] || [ "$1" = xalias ] || [ "$1" = xaliasblock ]; then
        flags+=(-m rmapbt=1,reflink=1 -b size=4096 -s size=512)
    elif [ "$1" = ref1k ] || [ "$1" = xattr1k ] || [ "$1" = xleaf1k ] || [ "$1" = xnode1k ] || [ "$1" = xbma1k ] || [ "$1" = xnodedeep1k ] || [ "$1" = xlinks1k ] || [ "$1" = xalias1k ] || [ "$1" = xaliasblock1k ]; then
        flags+=(-m rmapbt=0,reflink=1 -b size=1024 -s size=512 -i size=512,sparse=0)
    elif [ "$1" = refdeep ] || [ "$1" = xleaf4k ] || [ "$1" = xnode4k ] || [ "$1" = xbma4k ] || [ "$1" = xlinks4k ] || [ "$1" = xalias4k ] || [ "$1" = xaliasblock4k ]; then
        flags+=(-m rmapbt=1,reflink=1 -b size=4096 -s size=4096)
    else
        flags+=(-m rmapbt=0,reflink=1 -b size=4096 -s size=512)
    fi
elif [ "$mode" = ordinary ]; then
    flags+=(-m rmapbt=0,reflink=0)
elif [ "$mode" != rt ] && [ "$mode" != mixed ]; then
    make_image log 128M
    flags+=(-l "logdev=${devices[1]}")
    options+=("logdev=${devices[1]}")
fi
if [ "$mode" = rt ] || [ "$mode" = both ] || [ "$mode" = mixed ]; then
    make_image rt 1G
    extra=""
    if [ "$mode" = mixed ]; then extra=",extsize=16k"; fi
    flags+=(-m rmapbt=0,reflink=0 -r "rtdev=${devices[-1]}$extra")
    options+=("rtdev=${devices[-1]}")
fi
for i in "${!devices[@]}"; do owned "$i"; done
mkfs.xfs -q -f "${flags[@]}" "${devices[0]}" >&2
mount -t xfs -o "$(IFS=,; echo "${options[*]}")" "${devices[0]}" "$mp"
private_mount
if [ "$mode" = parents ]; then
    python3 -I - "$mp" "$1" >&2 <<'PY'
import hashlib, json, os, sys
from pathlib import Path

base = Path(sys.argv[1])
paths = (".", "left", "right", "left/sub")
for name in paths[1:]:
    (base/name).mkdir()
def create(name, n):
    path = base/name
    body = hashlib.shake_256(name.encode()).digest(n)
    with path.open("xb") as f:
        f.write(body)
        f.flush()
        os.fsync(f.fileno())
    return path
a = create("left/invoice", 23657)
os.link(a, base/"right/invoice")
os.link(a, base/"left/second")
os.setxattr(a, "user.invoice", b"x"*12)
create("left/sub/draft", 35481).rename(base/"left/sub/readme")
create("right/keep", 16495)
create("left/direct", 9021)
create("root", 513)
create("right/move", 6791).rename(base/"left/sub/moved")
create("right/removed", 12387).unlink()
os.symlink("../left/direct", base/"right/symlink")
if sys.argv[2].startswith("xparenttree"):
    for name, count in (("left", 2), ("left/sub", 48), ("left/invoice", 66),
                        ("left/sub/readme", 2)):
        path = base/name
        for n in range(count):
            key = f"user.key{n:03}"
            data = hashlib.shake_256((name+key).encode()).digest(190)
            os.setxattr(path, key, data)
            assert os.getxattr(path, key) == data
        if name in ("left/invoice", "left/sub/readme"):
            data = hashlib.shake_256((name+"payload").encode()).digest(7683)
            os.setxattr(path, "user.payload", data)
            assert os.getxattr(path, "user.payload") == data
if sys.argv[2].startswith("xparenttreeextra"):
    long = b"../" + b"deep/"*195 + b"tail-\xff"
    os.symlink(long, os.fsencode(base/"left/sub/long"))
    os.link(base/"left/sub/long", base/"right/remote", follow_symlinks=False)
    for name in ("right/symlink", "left/sub/long", "right/remote"):
        link = base/name
        data = os.readlink(os.fsencode(link))
        assert data == (b"../left/direct" if name == "right/symlink" else long)
        info = link.lstat()
        print("DRE_PARENT_TARGET", json.dumps({"path": name, "ino": info.st_ino,
              "links": info.st_nlink, "sha256": hashlib.sha256(data).hexdigest()}))
for name in (*paths,"left/invoice","left/second","right/invoice","left/sub/readme",
             "right/keep","left/direct","root","left/sub/moved"):
    p = base/name
    st = p.stat()
    print("DRE_PARENT", json.dumps({"path":name,"ino":st.st_ino,"links":st.st_nlink,
          "sha256":hashlib.sha256(p.read_bytes()).hexdigest() if p.is_file() else ""}))
PY
    private_mount
    sync -f "$mp"
    release_all
    cat "${images[0]}"
    exit 0
fi
if [ "$mode" = exchange ]; then
    python3 -I - "$mp" >&2 <<'PY'
import fcntl, hashlib, json, os, struct, subprocess, sys
from pathlib import Path

assert os.uname().machine=="x86_64"
root=Path(sys.argv[1])
d=root/"work"
d.mkdir()
unit=4096
def readmap(path,stage):
    body=path.read_bytes()
    info=path.stat()
    arr=bytearray(32+64*56)
    struct.pack_into("=QQIIII",arr,0,0,len(body),1,0,64,0)
    with path.open("rb") as src:
        fcntl.ioctl(src.fileno(),0xc020660b,arr,True)
    count=struct.unpack_from("=I",arr,20)[0]
    assert 1<=count<64
    extents=[]
    at=0
    for i in range(count):
        pos=32+i*56
        logical,physical,n=struct.unpack_from("=QQQ",arr,pos)
        flags=struct.unpack_from("=I",arr,pos+40)[0]
        assert logical==at and physical+n<=1<<30 and 0<n<=len(body)-at
        assert flags==int(i==count-1)
        extents.append([logical,physical,n])
        at+=n
    assert at==len(body)
    print("DRE_EXCHANGE",json.dumps(dict(name=path.name,ino=info.st_ino,stage=stage,
          extent=extents,digest=hashlib.sha256(body).hexdigest())),flush=True)

truth={}
for key,blocks in (("alpha",19),("beta",21),("gamma",9),("delta",9),("kept",5),("removed",7)):
    path=d/key
    b=hashlib.shake_256(("pair-"+key).encode()).digest(blocks*unit)
    truth[key]=bytearray(b)
    with path.open("xb") as out:
        out.write(b)
        out.flush()
        os.fsync(out.fileno())
    readmap(path,"before")
os.link(d/"alpha",root/"alias")
def exchange(source,destination,start,target,count):
    lo,at,n=start*unit,target*unit,count*unit
    a,b=truth[source],truth[destination]
    assert lo+n<=len(a) and at+n<=len(b)
    subprocess.run(["xfs_io","-c",f"exchangerange -f -s {lo} -d {at} -l {n} {source}",
                    destination],cwd=d,check=True,timeout=20)
    a[lo:lo+n],b[at:at+n]=b[at:at+n],a[lo:lo+n]
    assert (d/source).read_bytes()==a and (d/destination).read_bytes()==b
exchange("alpha","beta",1,4,5)
exchange("gamma","delta",0,0,9)
exchange("beta","alpha",13,14,2)
(d/"removed").unlink()
del truth["removed"]
for key,expected in truth.items():
    path=d/key
    assert path.read_bytes()==expected
    readmap(path,"after")
assert os.path.samefile(root/"alias",d/"alpha")
PY
    private_mount
    sync -f "$mp"
    release_all
    cat "${images[0]}"
    exit 0
fi
if [ "$mode" = rt ] || [ "$mode" = both ] || [ "$mode" = mixed ]; then
    mkdir "$mp/rt"
    xfs_io -c 'chattr +t' "$mp/rt" >&2
else
    mkdir "$mp/d"
fi
python3 -I - "$mp" "$1" "$held_alias" "$leaf_layout" "$staggered" >&2 <<'PY'
import hashlib
from pathlib import Path
import sys
p=Path(sys.argv[1])
if sys.argv[2].startswith("xalias"):
    import os
    (p/"archive").mkdir()
    for key,name,length in (
        ("old",b"memo",18049),("replace",b"target",5031),("new",b"new",7113),
        ("raw",b"raw-\xff",6119),("active",b"current",2617),
    ):
        path=os.fsencode(p/"d")+b"/"+name
        body=hashlib.shake_256(key.encode()).digest(length)
        if sys.argv[5]=="1" and key=="replace":
            # Commit the empty old target with the fully written new
            # file. Allocate the old file only when d/current is added.
            with open(path,"xb"):
                pass
            pending = path,body
            continue
        with open(path,"xb") as f:
            if key=="raw" and sys.argv[3] in ("2","3","4","6","7"):
                os.fsync(f.fileno())
            f.write(body)
            if key=="new" and sys.argv[3]=="3":
                f.flush()
                os.fsync(f.fileno())
        with open(path,"rb") as f:
            assert f.read()==body
            print("DRE_ALIAS",key,os.fstat(f.fileno()).st_ino,length)
    if sys.argv[5]=="1":
        path,body=pending
        with open(path,"r+b") as f:
            f.write(body)
            f.seek(0)
            assert f.read()==body
            print("DRE_ALIAS","replace",os.fstat(f.fileno()).st_ino,len(body))
    if sys.argv[4] in ("2","3"):
        if sys.argv[4]=="3":
            # Force a short directory commit before growing into a node.
            fd=os.open(p/"d",os.O_RDONLY|os.O_DIRECTORY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
        for j in range(540):
            os.link(p/"d"/"current",p/"d"/f"fill-{j:04}")
    elif sys.argv[4] in ("1","4","5"):
        def links(start,stop):
            for base in ("d","archive"):
                for j in range(start,stop):
                    os.link(p/"d"/"current",p/base/(f"filler-entry-{j:02}-"+"x"*77))

        count=54
        # Force a committed short or one-block image before growing the
        # same directory into a two-page leaf1 layout.
        split=10 if sys.argv[4]=="5" else 0
        links(0,split)
        if sys.argv[4]!="1":
            import ctypes
            fd=os.open(p/"d",os.O_RDONLY|os.O_DIRECTORY)
            try:
                assert ctypes.CDLL(None).syncfs(fd)==0
            finally:
                os.close(fd)
        links(split,count)
    elif sys.argv[2].startswith("xaliasblock"):
        for base in ("d","archive"):
            for j in range(12):
                os.link(p/"d"/"current",p/base/f"filler-entry-{j:02}")
    sys.exit(0)
if sys.argv[2] in ("xlinks","xlinks1k","xlinks4k"):
    import os
    values={ "relative":b"body","up":b"../outside","absolute":b"/dre-sample-no-target/item",
            "raw":b"item-\xff","self":b"self","cycle-a":b"cycle-b","cycle-b":b"cycle-a",
            **{f"long-{length}":(b"item/segment-"*90)[:length] for length in (336,337,968,969,1023)},
            "retired":b"prior"}
    (p/"d"/"body").write_bytes(b"unrelated regular data")
    for name,value in values.items():
        out=os.fsencode(p/"d"/name)
        os.symlink(value,out)
        assert os.readlink(out)==value
        print("DRE_LINK",name,os.lstat(out).st_ino,len(value),hashlib.sha256(value).hexdigest())
    os.link(p/"d"/"relative",p/"d"/"alias",follow_symlinks=False)
    assert os.lstat(p/"d"/"relative").st_ino==os.lstat(p/"d"/"alias").st_ino
    sys.exit(0)
if sys.argv[2] in ("xbma","xbma1k","xbma4k","xnode","xnode1k","xnode4k","xnodedeep1k","xattr","xattr1k","xattrmany","xleaf","xleaf1k","xleaf4k"):
    import os
    def add(name,body,items):
        out=p/"d"/name
        out.write_bytes(body)
        for key,value in items:
            os.setxattr(out,b"user."+key,value)
        with out.open("rb") as src:
            os.fsync(src.fileno())
            assert src.read()==body
            print("DRE_ATTR",name,os.fstat(src.fileno()).st_ino,len(items))
            for key,value in items:
                assert os.getxattr(src.fileno(),b"user."+key)==value
                print("DRE_VALUE",name,key.hex(),len(value),hashlib.sha256(value).hexdigest())
        return out
    if sys.argv[2] in ("xleaf","xleaf1k","xleaf4k"):
        add("values",b"body",[(b"remote",hashlib.shake_256(b"remote").digest(4901)),
            (b"local",b"local value"),(b"empty",b""),
            (b"more",hashlib.shake_256(b"more").digest(8903)),
            (b"mix",bytes(range(244)))])
        add("other",b"sibling",[(b"note",b"independent")])
        sys.exit(0)
    if sys.argv[2].startswith("xbma"):
        # Two current files allocate external pages in the same AG in turn.
        names = ("values","sibling")
        count = 92 if sys.argv[2]=="xbma1k" else 32
        for name in names:
            (p/"d"/name).write_bytes(name.encode())
        for i in range(count):
            key = f"block-{i:03d}".encode()
            for name in names:
                value = hashlib.shake_256(name.encode()+key).digest(4901+i)
                os.setxattr(p/"d"/name,b"user."+key,value)
        for name in names:
            with (p/"d"/name).open("rb") as src:
                os.fsync(src.fileno())
                assert src.read()==name.encode()
                print("DRE_ATTR",name,os.fstat(src.fileno()).st_ino,count)
                for i in range(count):
                    key = f"block-{i:03d}".encode()
                    value = os.getxattr(src.fileno(),b"user."+key)
                    assert value==hashlib.shake_256(name.encode()+key).digest(4901+i)
                    print("DRE_VALUE",name,key.hex(),len(value),hashlib.sha256(value).hexdigest())
        add("other",b"independent file",[(b"note",b"independent")])
        sys.exit(0)
    if sys.argv[2].startswith("xnode"):
        count = 310 if sys.argv[2]=="xnodedeep1k" else 68
        items = [(b"remote",hashlib.shake_256(b"remote").digest(8903)),(b"empty",b"")]
        for i in range(count):
            key = f"key-{i:04d}".encode()
            items.append((key,hashlib.shake_256(key).digest(342+i%11)))
        add("values",b"actual file",items)
        add("other",b"independent file",[(b"note",b"independent")])
        sys.exit(0)
    if sys.argv[2]=="xattrmany":
        for number in range(19):
            name=f"part-{number}"
            add(name,b"body",[(f"key-{j}".encode(),f"sample-{number}-{j}".encode()) for j in range(7)])
        sys.exit(0)
    small=add("small",b"file data",[(b"note",b"alpha"),(b"empty",b""),(b"binary",bytes(range(33))),
         (b"folder/item",b"/a/b"),(b"%FF",b"percent"),(b"\xff",b"last"),(bytes.fromhex("e6a087e7adbe"),b"tag")])
    os.link(small,p/"d"/"alias")
    add("zero",b"",[(b"note",b"zero")])
    add("large",b"large data fork",[(b"blob",hashlib.shake_256(b"blob").digest(4901))])
    add("plain",b"ordinary",[])
    add("retire",b"old",[(b"gone",b"prior")])
    sys.exit(0)
if sys.argv[2] in ("refsmall","refdeep","ref1k","refremoved","rmap1k","rmap4k","rmapgone","rmapalias"):
    import fcntl
    import os
    import struct
    n={"rmapalias":20,"rmapgone":20,"rmap4k":20,"rmap1k":448,"refremoved":20,"refsmall":20,"refdeep":896,"ref1k":448}[sys.argv[2]]
    path=p/"d"/"source"
    data=hashlib.shake_256(b"base").digest(4096*n)
    path.write_bytes(data)
    with path.open("rb") as src:
        os.fsync(src.fileno())
        for name in ("twin","third"):
            with (p/"d"/name).open("xb") as dest:
                fcntl.ioctl(dest,0x40049409,src.fileno())
                for i in range(n):
                    if i%2==1 or (name=="third" and i%4==2):
                        dest.seek(i*4096)
                        dest.write(hashlib.shake_256(f"{name}-{i}".encode()).digest(4096))
                dest.flush()
                os.fsync(dest.fileno())
    if sys.argv[2]=="rmapalias":
        # Two non-overlapping clones inside the same file.
        with path.open("r+b") as source:
            fd=source.fileno()
            for where,count in ((20,2),(22,1)):
                fcntl.ioctl(fd,0x4020940d,struct.pack("=qQQQ",fd,0,count*4096,where*4096))
            os.fsync(fd)
    for name in ("source","twin","third"):
        with (p/"d"/name).open("rb") as src:
            expected=bytearray(data)
            if sys.argv[2]=="rmapalias" and name=="source":
                expected.extend(data[:8192]+data[:4096])
            if name!="source":
                for i in range(n):
                    if i%2==1 or (name=="third" and i%4==2):
                        expected[i*4096:(i+1)*4096]=hashlib.shake_256(f"{name}-{i}".encode()).digest(4096)
            assert src.read()==expected
            raw=bytearray(32 + 56*2048)
            struct.pack_into("=QQIIII", raw, 0, 0, 0xffffffffffffffff, 1, 0, 2048, 0)
            fcntl.ioctl(src.fileno(),0xc020660b,raw,True)
            number=os.fstat(src.fileno()).st_ino
            count=struct.unpack_from("=I",raw,20)[0]
            for i in range(count):
                print("DRE_SHARED",name,number,*struct.unpack_from("=QQQ16xI",raw,32+56*i))
    sys.exit(0)
if sys.argv[2] in ("interleaved","xstaged","xstageedges","xstagedall","xreserve","xphysmulti","xcutmix"):
    import os
    (p/"keep").write_bytes(b"active")
    patterns = {60: (8, 10), 130: (5, 7, 6), 200: (1, 3, 8, 6)}
    i = 0
    while i < 240:
        cuts = patterns.get(i)
        if cuts:
            group = [(p/"d"/f"data-{j}").open("xb") for j in range(i, i+8)]
            if (i in {"xstaged": (60,), "xstageedges": (60, 200),
                      "xstagedall": (60, 130, 200), "xreserve": (60, 130, 200)}.get(sys.argv[2], ())):
                # Force a newly opened group and its empty files
                # into the log before allocating any of these data forks.
                os.fsync(group[0].fileno())
            offset = 0
            for n in cuts:
                for f in group:
                    os.posix_fallocate(f.fileno(), offset*4096, min(n*4096, 71047-offset*4096))
                offset += n
                if sys.argv[2] == "xreserve":
                    # Keep a commit for each prefix, before the first write.
                    os.fsync(group[0].fileno())
            for j,f in enumerate(group, i):
                f.write(hashlib.shake_256(f"data-{j}".encode()).digest(71047))
                f.close()
            i += 8
        else:
            (p/"d"/f"data-{i}").write_bytes(hashlib.shake_256(f"data-{i}".encode()).digest(71047))
            i += 1
    sys.exit(0)
if sys.argv[2] in ("ordinary","xphys","xcut","xcutreuse"):
    (p/"keep").write_bytes(b"active")
    for i in range(240):
        (p/"d"/f"data-{i}").write_bytes(hashlib.shake_256(f"data-{i}".encode()).digest(71047))
    sys.exit(0)
if sys.argv[2] in ("mixed","span","released"):
    (p/"plain-keep").write_bytes(hashlib.shake_256(b"main").digest(9137))
    (p/"rt"/"live").write_bytes(hashlib.shake_256(b"live").digest(115387))
    with (p/"rt"/"sparse").open("xb") as f:
        f.write(b"first")
        f.seek(256*1024)
        f.write(b"last")
    if sys.argv[2] in ("span","released"):
        # Retain a live file in each cluster to separate a spanning log
        # transaction from removal of an entire inode chunk.
        for i in range(240):
            if sys.argv[2]=="span" and i%16==0:
                (p/"rt"/f"held-{i}").write_bytes(b"held")
            (p/"rt"/f"stage-{i}").write_bytes(hashlib.shake_256(f"stage-{i}".encode()).digest(71047))
        if sys.argv[2]=="span":
            (p/"rt"/"held-tail").write_bytes(b"held")
    else:
        (p/"rt"/"remove").write_bytes(hashlib.shake_256(b"remove").digest(71047))
    sys.exit(0)
rt=(p/"rt").is_dir()
base,count,step=("rt",40,13001) if rt else ("d",50,2003)
for i in range(1,count+1):
    name=base+"/f"+str(i)
    b=hashlib.shake_256(name.encode("ascii")).digest(i*step)
    (p/name).write_bytes(b)
    assert (p/name).read_bytes()==b
PY
sync -f "$mp"
private_mount
if [ "$mode" = log ] || [ "$mode" = clean ]; then
    xfs_freeze -f "$mp"
    frozen=1
    xfs_freeze -u "$mp"
    frozen=0
    rm -- "$mp"/d/f{1..50}
    rmdir "$mp/d"
elif [ "$mode" = refcount ]; then
    if [[ "$1" = xalias* ]]; then
        ln -- "$mp/d/memo" "$mp/d/copy"
        sync -f "$mp"
        ln -- "$mp/d/memo" "$mp/archive/save"
        sync -f "$mp"
        mv -- "$mp/d/memo" "$mp/d/revised"
        sync -f "$mp"
        rm -- "$mp/d/copy"
        sync -f "$mp"
        mv -- "$mp/d/revised" "$mp/archive/revised"
        sync -f "$mp"
        rm -- "$mp/archive/save"
        sync -f "$mp"
        if [ "$held_alias" -ge 5 ]; then exec {prior}<>"$mp/archive/revised"; fi
        rm -- "$mp/archive/revised"
        sync -f "$mp"
        if [ "$held_alias" -ge 5 ]; then
            python3 -I -c 'import os; os.ftruncate(0, 0); os.fsync(0)' <&"$prior"
            sync -f "$mp"
            if [ "$held_alias" -ge 7 ]; then
                for ((k=6;k<held_alias;k++)); do
                    python3 -I -c 'import os; os.utime(0); os.fsync(0)' <&"$prior"
                    sync -f "$mp"
                done
            fi
            exec {prior}>&-
            sync -f "$mp"
        fi
        # Isolate unlink, clear and release for the replaced inode.
        if [ "$held_alias" -ge 5 ] || [ "$staggered" = 1 ]; then exec {prior}<>"$mp/d/target"; fi
        mv -f -- "$mp/d/new" "$mp/d/target"
        sync -f "$mp"
        if [ "$held_alias" -ge 5 ] || [ "$staggered" = 1 ]; then
            python3 -I -c 'import os; os.ftruncate(0, 0); os.fsync(0)' <&"$prior"
            sync -f "$mp"
            if [ "$held_alias" -ge 7 ]; then
                for ((k=6;k<held_alias;k++)); do
                    python3 -I -c 'import os; os.utime(0); os.fsync(0)' <&"$prior"
                    sync -f "$mp"
                done
            fi
            exec {prior}>&-
            sync -f "$mp"
        fi
        mv -- "$mp/d/"$'raw-\xff' "$mp/d/plain"
        sync -f "$mp"
        if [ "$held_alias" != 0 ]; then
            # Keep the inode allocated while the final directory entry
            # disappears. Commit the empty fork and the close separately.
            exec {kept}<>"$mp/d/plain"
            rm -- "$mp/d/plain"
            sync -f "$mp"
            python3 -I -c 'import os; os.ftruncate(0, 0); os.fsync(0)' <&"$kept"
            sync -f "$mp"
            if [ "$held_alias" = 4 ]; then
                python3 -I -c 'import os; os.utime(0); os.fsync(0)' <&"$kept"
                sync -f "$mp"
            fi
            exec {kept}>&-
            sync -f "$mp"
        else
            rm -- "$mp/d/plain"
            sync -f "$mp"
        fi
    fi
    if [[ "$1" = xlinks* ]]; then rm -- "$mp/d/retired"; fi
    if [ "$1" = xattr ] || [ "$1" = xattr1k ]; then rm -- "$mp/d/retire"; fi
    if [ "$1" = refremoved ] || [ "$1" = rmapgone ]; then rm -- "$mp/d/source"; fi
elif [ "$mode" = ordinary ]; then
    if [ "$1" = xphys ] || [ "$1" = xphysmulti ]; then
        # Force the pre-deletion inode images to their physical homes.
        private_mount
        xfs_freeze -f "$mp"
        frozen=1
        xfs_freeze -u "$mp"
        frozen=0
    fi
    # Read back every live original after sync. Record Linux FIEMAP
    # offsets before deletion; do not infer positions from recovery output.
    python3 -I - "$mp/d" >&2 <<'PY'
import fcntl
import hashlib
import os
from pathlib import Path
import struct
import sys
for i in range(240):
    with (Path(sys.argv[1])/f"data-{i}").open("rb") as src:
        expected = hashlib.shake_256(f"data-{i}".encode()).digest(71047)
        assert src.read() == expected
        raw = bytearray(32 + 56*8)
        struct.pack_into("=QQIIII", raw, 0, 0, 0xffffffffffffffff, 1, 0, 8, 0)
        fcntl.ioctl(src.fileno(), 0xc020660b, raw, True)
        count = struct.unpack_from("=I", raw, 20)[0]
        ranges = [struct.unpack_from("=QQQ16xI", raw, 32+56*n) for n in range(count)]
        print("DRE_RANGE", i, os.fstat(src.fileno()).st_ino, count, *[field for r in ranges for field in r])
PY
    if [ "$1" = xcut ] || [ "$1" = xcutmix ] || [ "$1" = xcutreuse ]; then
        # Preserve the linked inode. Mix block boundaries, a partial
        # block, the last block and live controls on the second volume.
        cuts=(0 4096 8705 32768 69632 71047)
        for i in {0..239}; do
            kept=0
            if [ "$1" = xcutmix ]; then kept=${cuts[i%6]}; fi
            if [ "$kept" = 71047 ]; then continue; fi
            truncate --no-create -s "$kept" "$mp/d/data-$i"
            sync -f "$mp"
        done
        if [ "$1" = xcutreuse ]; then
            # Record committed reuse by another file, then free it. The
            # final free-space map alone cannot distinguish the two eras.
            private_mount
            python3 -I - "$mp/d/later" >&2 <<'PY'
import fcntl
import hashlib
import os
from pathlib import Path
import struct
import sys
path=Path(sys.argv[1])
with path.open("xb") as out:
    out.write(hashlib.shake_256(b"later").digest(4<<20))
    out.flush()
    os.fsync(out.fileno())
    raw=bytearray(32+56*32)
    struct.pack_into("=QQIIII",raw,0,0,0xffffffffffffffff,1,0,32,0)
    fcntl.ioctl(out.fileno(),0xc020660b,raw,True)
    count=struct.unpack_from("=I",raw,20)[0]
    for i in range(count):
        print("DRE_LATER",*struct.unpack_from("=QQQ16xI",raw,32+56*i))
PY
            rm -- "$mp/d/later"
            sync -f "$mp"
        fi
    else
        for i in {0..239}; do
            rm -- "$mp/d/data-$i"
            if [ "$deferred_pair" = 1 ]; then
                case "$i" in
                    121|122|123|124|185|186|187|188) sleep 0.12 ;;
                esac
            fi
            sync -f "$mp"
        done
    fi
elif [ "$1" = span ] || [ "$1" = released ]; then
    for i in {0..239}; do
        rm -- "$mp/rt/stage-$i"
        sync -f "$mp"
    done
elif [ "$mode" = mixed ]; then
    rm -- "$mp"/rt/remove
else
    rm -- "$mp"/rt/f{1..40}
    rmdir "$mp/rt"
fi
if [ "$mode" = log ]; then
    # Exercise an unclean shutdown only on our private disposable XFS.
    private_mount
    xfs_io -x -c 'shutdown -f' "$mp" >&2
    sleep 1
else
    sync -f "$mp"
    if [ "$mode" != clean ]; then sleep 3; fi
fi
release_all
cat "${images[@]}"

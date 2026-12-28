#!/bin/sh
# Two temporary nodes at most. The unprivileged producer supplies bytes
# through a pipe. No user path is passed to a privileged disk operation.
set -eu
test "${DRE_REMOTE_LAB:-}" = 1
test "${DRE_PRIVATE_MOUNT:-}" = 1
test "$(uname -s)" = Linux
test "$(id -u)" != 0
test "$#" = 5 || { test "$#" = 6 && test "$6" = rebind; }
case "$4" in 1|2) ;; *) exit 2;; esac
case "$5" in 512|4096) ;; *) exit 2;; esac
sudo -n unshare --mount --propagation private /bin/bash -s -- "$1" "$2" "$3" "$4" "$5" "${6:-}" <<'PRIVATE'
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$SUDO_UID" -gt 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
case "$4" in 1|2) ;; *) exit 2;; esac
case "$5" in 512|4096) ;; *) exit 2;; esac
lab=$(mktemp -d /dev/shm/dre-volume-XXXXXXXX)
declare -a dev before
mounted=
own(){
    local x=$1
    [[ ${dev[$x]:-} =~ ^/dev/loop[0-9]+$ ]] &&
        test "$(losetup -n -O BACK-FILE "${dev[$x]}")" = "$lab/$x.bin"
}
# Detachment can complete asynchronously. Retry only a busy unmount
# of this private tmpfs. Never force it and never mask cleanup errors.
unmount_private(){
    local delay reason
    for delay in 0.02 0.04 0.08 0.16 0.32 0.64 1; do
        if reason=$(umount "$lab" 2>&1); then return 0; fi
        case "$reason" in
            *"target is busy"*) sleep "$delay" ;;
            *) printf '%s\n' "$reason" >&2; return 1 ;;
        esac
    done
    umount "$lab"
}
cleanup(){
    local x
    for x in 1 0; do
        if own "$x"; then losetup -d "${dev[$x]}"; fi
    done
    if test -n "$mounted"; then unmount_private; fi
    rmdir "$lab"
}
trap cleanup EXIT
mount -t tmpfs -o size=1056m,nosuid,noexec,mode=0711 tmpfs "$lab"
mounted=yes
cd /
plain(){
    setpriv --reuid "$SUDO_UID" --regid "$SUDO_GID" --clear-groups --no-new-privs \
        env -i PATH="$PATH" LC_ALL=C.UTF-8 TMPDIR=/dev/shm /usr/bin/python3 -B "$@"
}
for ((i=0; i<$4; i++)); do
    plain "$1" emit "$3" "$i" | head -c 536870913 > "$lab/$i.bin"
    length=$(stat -c%s "$lab/$i.bin")
    test "$length" -gt 0
    test "$length" -le 536870912
    test "$((length%4096))" = 0
    chmod 0444 "$lab/$i.bin"
    before[$i]=$(sha256sum "$lab/$i.bin")
    dev[$i]=$(losetup --find --show --read-only --sector-size "$5" "$lab/$i.bin")
    own "$i"
    id=$(cat "/sys/block/$(basename "${dev[$i]}")/dev")
    [[ $id =~ ^7:[0-9]+$ ]]
    mknod -m 0444 "$lab/node$i" b 7 "${id#*:}"
done
plain "$1" exercise "$2" "$3" "$lab" "$5"
if test "${6:-}" = rebind; then
    # Only the last disposable mapping. Release and attach identical bytes
    # again. Preserve the private node if the kernel recycled the number.
    i=$(($4-1))
    own "$i"
    old=$(cat "/sys/block/$(basename "${dev[$i]}")/dev")
    seq=$(cat "/sys/block/$(basename "${dev[$i]}")/diskseq")
    losetup -d "${dev[$i]}"
    dev[$i]=
    dev[$i]=$(losetup --find --show --read-only --sector-size "$5" "$lab/$i.bin")
    own "$i"
    id=$(cat "/sys/block/$(basename "${dev[$i]}")/dev")
    [[ $id =~ ^7:[0-9]+$ ]]
    test "$(cat "/sys/block/$(basename "${dev[$i]}")/diskseq")" != "$seq"
    if test "$old" != "$id"; then
        rm "$lab/node$i"
        mknod -m 0444 "$lab/node$i" b 7 "${id#*:}"
    fi
    plain "$1" rebound "$2" "$3" "$lab" "$5"
fi
for ((i=0; i<$4; i++)); do
    own "$i"
    test "$(sha256sum "$lab/$i.bin")" = "${before[$i]}"
done
PRIVATE

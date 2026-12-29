set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
umask 077
test "$EUID" = 0 && test "${SUDO_UID:-0}" != 0 && test "${SUDO_GID:-0}" != 0 || exit 2
test "$(readlink /proc/self/ns/mnt)" != "$1"
test "$(findmnt -n -o PROPAGATION --target /dev/shm)" = private
d=$(mktemp -d /dev/shm/dre-limits.XXXXXXXX)
cleanup_limit_volume() {
    case "$d" in /dev/shm/dre-limits.????????) ;; *) exit 3;; esac
    if mountpoint -q "$d"; then umount -- "$d"; fi
    rmdir -- "$d"
}
trap cleanup_limit_volume EXIT
opt="nodev,nosuid,noexec,mode=0700,uid=$SUDO_UID,gid=$SUDO_GID,size=8M,nr_inodes=128"
case "$2" in
  bytes|files) ;;
  quota) opt="$opt,usrquota,usrquota_block_hardlimit=4M" ;;
  nodes) opt="$opt,usrquota,usrquota_inode_hardlimit=64" ;;
  *) exit 4;;
esac
mount -t tmpfs -o "$opt" dre-limits "$d"
test "$(findmnt -n -o TARGET --target "$d")" = "$d"
test "$(findmnt -n -o FSTYPE --target "$d")" = tmpfs
# The program and the fixture run without privileges inside the mount namespace.
args=("$4" --inside "$d" "$2")
if [ "$6" != - ]; then args+=(--previous "$6"); fi
setpriv --reuid "$SUDO_UID" --regid "$SUDO_GID" --clear-groups --no-new-privs \
    /usr/bin/env -i PATH=/usr/bin:/bin LC_ALL=C.UTF-8 PYTHONDONTWRITEBYTECODE=1 \
    DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 TMPDIR="$5" \
    /usr/bin/python3 -B "$3" "${args[@]}"

#!/bin/sh
# Run only on the isolated lab. No existing block device is an input.
set -eu
test "${DRE_REMOTE_LAB:-}" = 1
test "${DRE_PRIVATE_MOUNT:-}" = 1
test "$(uname -s)" = Linux
test "$(id -u)" != 0
test "$#" = 3
case "$1" in /*) ;; *) exit 2;; esac
test -x "$1"
sudo -n unshare --mount --propagation private /bin/bash -s -- "$1" "$2" "$3" <<'PRIVATE'
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
test "$(id -u)" = 0
test "$SUDO_UID" -gt 0
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
lab=$(mktemp -d /dev/shm/dre-read-XXXXXXXX)
dev=
extra=
mounted=
bound=
own(){
    [[ $dev =~ ^/dev/loop[0-9]+$ ]] && test "$(losetup -n -O BACK-FILE "$dev")" = "$lab/whole"
}
own_extra(){
    [[ $extra =~ ^/dev/loop[0-9]+$ ]] && test "$(losetup -n -O BACK-FILE "$extra")" = "$lab/other"
}
cleanup(){
    if own_extra; then losetup -d "$extra"; fi
    if own; then losetup -d "$dev"; fi
    if test -n "$bound"; then umount "$lab/alias"; fi
    if test -n "$mounted"; then umount "$lab"; fi
    rmdir "$lab"
}
trap cleanup EXIT
mount -t tmpfs -o size=64m,nosuid,noexec,mode=0711 tmpfs "$lab"
mounted=yes
mkdir -m 0755 "$lab/shared" "$lab/alias"
mount --bind "$lab/shared" "$lab/alias"
bound=yes
cd /
# Only disposable, complete file-backed disks. All setup precedes binding.
for block in 512 4096; do
    truncate -s 32M "$lab/whole"
    printf 'label: dos\nstart=%s,size=%s,type=83\nstart=%s,size=%s,type=83\n' "$((1048576/block))" "$((16777216/block))" "$((20971520/block))" "$((8388608/block))" |
        sfdisk -q --no-reread --no-tell-kernel --sector-size "$block" "$lab/whole"
    printf 'unaligned boundary marker' | dd of="$lab/whole" bs=1 seek=1052669 conv=notrunc status=none
    printf 'last' | dd of="$lab/whole" bs=1 seek=17825788 conv=notrunc status=none
    printf 'dre authorized block fixture' | gzip -n -c | dd of="$lab/whole" bs=1 seek=1064961 conv=notrunc status=none
    truncate -s 1M "$lab/other"
    printf 'dre authorized block fixture' | gzip -n -c | dd of="$lab/whole" bs=1 seek=20971520 conv=notrunc status=none
    printf 'dre authorized block fixture' | gzip -n -c | dd of="$lab/other" bs=1 seek=4096 conv=notrunc status=none
    chmod 0444 "$lab/whole" "$lab/other"
    other_before=$(sha256sum "$lab/other")
    before=$(sha256sum "$lab/whole")
    for kind in ro rw; do
        opts=()
        if test "$kind" = ro; then opts+=(--read-only); fi
        dev=$(losetup --find --show --partscan --sector-size "$block" "${opts[@]}" "$lab/whole")
        own
        sys=/sys/block/$(basename "$dev")
        for label in disk part; do
            if test "$label" = part; then
                id=$(cat "$sys/$(basename "$dev")p1/dev")
            else
                id=$(cat "$sys/dev")
            fi
            [[ $id =~ ^[0-9]+:[0-9]+$ ]]
            mknod -m 000 "$lab/$label" b "${id%:*}" "${id#*:}"
        done
        ln -s disk "$lab/link"
        # Never run the client under sudo. The test user has no read
        # permission on either private node during the observation.
        setpriv --reuid "$SUDO_UID" --regid "$SUDO_GID" --clear-groups --no-new-privs \
            env -i PATH="$PATH" DRE_TEST_DISK="$lab" DRE_TEST_MODE="$kind" DRE_TEST_SECTOR="$block" \
            "$1" -test.run '^TestPrivateBlock(Metadata|Placement)$' -test.v
        setpriv --reuid "$SUDO_UID" --regid "$SUDO_GID" --clear-groups --no-new-privs \
                env -i PATH="$PATH" /usr/bin/python3 -B "$3" "$2" "$lab" "$block" "$kind" unreadable
        if test "$kind" = ro; then
            extra=$(losetup --find --show --read-only --sector-size "$block" "$lab/other")
            own_extra
            for label in second sibling; do
                if test "$label" = second; then
                    id=$(cat "/sys/block/$(basename "$extra")/dev")
                else
                    id=$(cat "$sys/$(basename "$dev")p2/dev")
                fi
                [[ $id =~ ^[0-9]+:[0-9]+$ ]]
                mknod -m 0444 "$lab/$label" b "${id%:*}" "${id#*:}"
            done
            chmod 0444 "$lab/disk" "$lab/part"
            setpriv --reuid "$SUDO_UID" --regid "$SUDO_GID" --clear-groups --no-new-privs \
                env -i PATH="$PATH" DRE_TEST_DISK="$lab" DRE_TEST_SECTOR="$block" \
                "$1" -test.run '^TestPrivateBlockRead$' -test.v
            setpriv --reuid "$SUDO_UID" --regid "$SUDO_GID" --clear-groups --no-new-privs \
                env -i PATH="$PATH" /usr/bin/python3 -B "$3" "$2" "$lab" "$block" "$kind" readable
            own_extra
            losetup -d "$extra"
            extra=
            rm "$lab/second" "$lab/sibling"
            test "$(sha256sum "$lab/other")" = "$other_before"
        fi
        own
        losetup -d "$dev"
        dev=
        rm "$lab/disk" "$lab/part" "$lab/link"
        test "$(sha256sum "$lab/whole")" = "$before"
    done
    rm "$lab/whole" "$lab/other"
    echo "OS01a kernel $block whole partition unprivileged read-only and writable, image unchanged"
done
PRIVATE

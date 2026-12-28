#!/bin/sh
# Run the exact private cleanup function with simulated outcomes as the
# unprivileged test user. No mount, device change, privilege or delay here.
set -eu
test "${DRE_REMOTE_LAB:-}" = 1
test "$(id -u)" != 0
{
    sed -n '/^unmount_private(){/,/^}/p' "${0%/*}/blockmount.sh"
    cat <<'CASES'
set -euo pipefail
lab=private-test-root
type -t unmount_private | grep -qx function
calls=0
sleep(){ calls=$((calls+1)); }
umount(){
    test "$#" = 1 && test "$1" = "$lab" || exit 2
    if test "$calls" -lt "$busy"; then echo "umount: private-test-root: target is busy." >&2;return 32;fi
    if test "$other" = yes;then echo "different failure" >&2;return 32;fi
    return 0
}
other=no
for busy in 0 1 6 7; do
    calls=0
    unmount_private
    test "$calls" = "$busy"
done
calls=0
busy=8
if unmount_private 2>/dev/null; then exit 1; fi
test "$calls" = 7
calls=0
busy=0
other=yes
if unmount_private 2>/dev/null;then exit 1;fi
test "$calls" = 0
echo "OS01i cleanup immediate, 3 bounded retries, timeout and non-busy failure"
CASES
} | /bin/bash

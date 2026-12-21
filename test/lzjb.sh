#!/bin/sh
# Optional independent OpenZFS 2.4.1 encoder on the isolated Linux amd64 lab.
set -eu
[ "${DRE_REMOTE_LAB:-}" = 1 ] && [ "$(uname -sm)" = "Linux x86_64" ] && [ "$(id -u)" != 0 ] || exit 2
umask 077
d=$(mktemp -d)
trap 'rm -rf -- "$d"' EXIT
trap 'exit 1' INT TERM
inc="${DRE_ZPOOL_INCLUDE:?set path to OpenZFS include root}"
lib="${DRE_ZPOOL_LIB:?set path to OpenZFS libraries}"
cc -O2 -I"$inc/libspl" -I"$inc/libzfs" -I"$inc" -I/usr/include/tirpc -o "$d/ref" test/ref/lzjb.c \
    -L"$lib" -Wl,-rpath-link,"$lib" -l:libzpool.so.7
LD_LIBRARY_PATH="$lib:${LD_LIBRARY_PATH:-}" "$d/ref" > "$d/cases"
DRE_LZJB_CASES="$d/cases" go test -count=1 -v ./internal/content -run '^TestLibLZJB$'

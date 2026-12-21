#!/bin/sh
# Compile the sample as a consumer outside DRE's Go module. No module download.
set -eu
if [ "${DRE_REMOTE_LAB:-}" != 1 ] || [ "$(uname -s)" != Linux ]; then
    echo "Use the remote Linux lab with DRE_REMOTE_LAB=1" >&2
    exit 2
fi
umask 077
export GOTOOLCHAIN=local GOFLAGS=-buildvcs=false GOPROXY=off GOWORK=off
root=$(pwd -P)
dir=$(mktemp -d)
trap 'rm -rf -- "$dir"' EXIT
trap 'exit 1' INT TERM
mkdir "$dir/tinyfs"
cp examples/tinyfs/tinyfs.go "$dir/tinyfs/"
sed 's|github.com/zorrozou/dre/examples/tinyfs|example.org/contributor/tinyfs|g' \
    examples/tinyfs/tinyfs_test.go > "$dir/tinyfs/tinyfs_test.go"
cd "$dir"
go mod init example.org/contributor
go mod edit -go=1.25.0 -require=github.com/zorrozou/dre@v0.0.0 -replace="github.com/zorrozou/dre=$root"
CGO_ENABLED=0 go test -count=1 ./...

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
mkdir "$dir/rawindex"
cp examples/rawindex/lookup_test.go "$dir/rawindex/"
mkdir "$dir/locator"
cp examples/locator/locator_test.go "$dir/locator/"
mkdir "$dir/objectlist"
cp examples/objectlist/objectlist_test.go "$dir/objectlist/"
mkdir "$dir/prepared"
cp examples/prepared/prepared_test.go "$dir/prepared/"
mkdir "$dir/geometry"
cp examples/geometry/geometry_test.go "$dir/geometry/"
mkdir "$dir/backups"
cp examples/backups/backups_test.go "$dir/backups/"
mkdir "$dir/blockprobe"
cp examples/blockprobe/blockprobe_test.go "$dir/blockprobe/"
mkdir "$dir/hypotheses"
cp examples/hypotheses/hypotheses_test.go "$dir/hypotheses/"
mkdir "$dir/chains"
cp examples/chains/chains_test.go "$dir/chains/"
mkdir "$dir/initial"
cp examples/initial/initial_test.go "$dir/initial/"
mkdir "$dir/targeted"
cp examples/targeted/targeted_test.go "$dir/targeted/"
mkdir "$dir/reformatted"
cp examples/reformatted/reformatted_test.go "$dir/reformatted/"
mkdir "$dir/prior"
cp examples/prior/prior_test.go "$dir/prior/"
mkdir "$dir/pages"
cp examples/pages/pages_test.go examples/pages/volumes_test.go "$dir/pages/"
mkdir "$dir/streams"
cp examples/streams/streams_test.go "$dir/streams/"
mkdir "$dir/checksums"
cp examples/checksums/crc_test.go examples/checksums/crc16_test.go examples/checksums/xxh64_test.go "$dir/checksums/"
mkdir "$dir/inventory"
cp examples/inventory/inventory_test.go examples/inventory/hdfs_test.go "$dir/inventory/"
mkdir "$dir/order"
cp examples/order/order_test.go "$dir/order/"
mkdir "$dir/pointers"
cp examples/pointers/pointers_test.go examples/pointers/openzfs_test.go "$dir/pointers/"
mkdir "$dir/objects"
cp examples/objects/objects_test.go examples/objects/formatted_test.go "$dir/objects/"
mkdir "$dir/chunks"
cp examples/chunks/chunks_test.go examples/chunks/packed_test.go "$dir/chunks/"
mkdir "$dir/flash"
cp examples/flash/flash_test.go examples/flash/blocks_test.go "$dir/flash/"
mkdir "$dir/cut"
cp examples/cut/cut_test.go examples/cut/offline_test.go "$dir/cut/"
mkdir "$dir/lineage"
cp examples/lineage/lineage_test.go "$dir/lineage/"
mkdir "$dir/ranges"
cp examples/ranges/ranges_test.go "$dir/ranges/"
mkdir "$dir/claims"
cp examples/claims/claims_test.go "$dir/claims/"
mkdir "$dir/linked"
cp examples/linked/linked_test.go "$dir/linked/"
mkdir "$dir/parts"
cp examples/parts/parts_test.go "$dir/parts/"
mkdir "$dir/conformance"
sed 's|github.com/zorrozou/dre/examples/tinyfs|example.org/contributor/tinyfs|g' \
    examples/conformance/conformance_test.go > "$dir/conformance/conformance_test.go"
mkdir "$dir/truncated"
cp examples/truncated/truncated_test.go "$dir/truncated/"
mkdir "$dir/replay"
cp examples/replay/replay_test.go "$dir/replay/"
mkdir "$dir/buffer"
cp examples/buffer/buffer_test.go "$dir/buffer/"
mkdir "$dir/replicas"
cp examples/replicas/replicas_test.go "$dir/replicas/"
mkdir "$dir/metadata"
cp examples/metadata/metadata_test.go "$dir/metadata/"
mkdir "$dir/bitmap"
cp examples/bitmap/bitmap_test.go "$dir/bitmap/"
mkdir "$dir/checkpoints"
cp examples/checkpoints/checkpoints_test.go "$dir/checkpoints/"
mkdir "$dir/names"
cp examples/names/names_test.go "$dir/names/"
mkdir "$dir/fragments"
cp examples/fragments/fragments_test.go "$dir/fragments/"
mkdir "$dir/history"
cp examples/history/history_test.go "$dir/history/"
mkdir "$dir/methods"
cp examples/methods/methods_test.go "$dir/methods/"
mkdir "$dir/allocation"
cp examples/allocation/allocation_test.go "$dir/allocation/"
mkdir "$dir/tinyfs" "$dir/pairfs" "$dir/sections" "$dir/trees" "$dir/trace" "$dir/overlay" "$dir/units" "$dir/chain"
cp examples/chain/chain_test.go "$dir/chain/"
cp examples/units/units_test.go examples/units/lz4_test.go examples/units/lzo1x_test.go examples/units/zstd_test.go examples/units/deflate_test.go "$dir/units/"
cp examples/overlay/overlay_test.go examples/overlay/redirect_test.go "$dir/overlay/"
cp examples/trace/trace_test.go "$dir/trace/"
cp examples/trees/trees_test.go "$dir/trees/"
cp examples/sections/sections_test.go "$dir/sections/"
cp examples/pairfs/pairfs.go "$dir/pairfs/"
sed 's|github.com/zorrozou/dre/examples/pairfs|example.org/contributor/pairfs|g' \
    examples/pairfs/pairfs_test.go > "$dir/pairfs/pairfs_test.go"
cp examples/tinyfs/tinyfs.go "$dir/tinyfs/"
sed 's|github.com/zorrozou/dre/examples/tinyfs|example.org/contributor/tinyfs|g' \
    examples/tinyfs/tinyfs_test.go > "$dir/tinyfs/tinyfs_test.go"
# Compile the registration snippet from the guide as part of the external module.
cat > "$dir/tinyfs/guide_test.go" <<'GO_HEADER'
package tinyfs_test
import (
    "context"
    "example.org/contributor/tinyfs"
    "github.com/zorrozou/dre/pkg/dre"
)
GO_HEADER
sed -n '/^```go$/,/^```$/p' docs/DRIVER_GUIDE.md | sed '1d;$d' >> "$dir/tinyfs/guide_test.go"
grep -q 'func recoverTiny(' "$dir/tinyfs/guide_test.go"
cd "$dir"
go mod init example.org/contributor
go mod edit -go=1.25.0 -require=github.com/zorrozou/dre@v0.0.0 -replace="github.com/zorrozou/dre=$root"
CGO_ENABLED=0 go test -count=1 ./...

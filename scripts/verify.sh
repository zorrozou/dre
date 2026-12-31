#!/bin/sh
# Run from the repository root on the dedicated Linux test host.
set -eu
if [ "${DRE_REMOTE_LAB:-}" != 1 ] || [ "$(uname -s)" != Linux ]; then
    echo "Use the remote Linux lab with DRE_REMOTE_LAB=1" >&2
    exit 2
fi
umask 077
export GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
trap 'exit 1' INT TERM
go version
python3 --version
python3 -B test/offline_switch.py --help >/dev/null
gofmt -l . > "$temp/format"
if [ -s "$temp/format" ]; then cat "$temp/format" >&2; exit 1; fi
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
scripts/verify-driver.sh
CGO_ENABLED=0 go build -trimpath -o "$temp/dre" ./cmd/dre
sha256sum "$temp/dre"
python3 test/capabilities.py "$temp/dre"
python3 test/selftest.py "$temp/dre"
python3 test/workspacetest.py "$temp/dre"
python3 test/ruleledger.py
python3 test/acceptance.py "$temp/dre" "$@"
python3 test/queryreports.py "$temp/dre"
python3 test/inventory.py "$temp/dre"
python3 test/delivery_catalog.py "$temp/dre"
python3 test/preview.py "$temp/dre"
python3 test/customrules.py "$temp/dre"
python3 test/scanselect.py "$temp/dre"
python3 test/scantime.py "$temp/dre"
python3 test/parallelscan.py "$temp/dre"
python3 test/thresholds.py "$temp/dre"
python3 test/outputprefix.py "$temp/dre"
python3 test/validationwindows.py "$temp/dre"
python3 test/trimcopies.py "$temp/dre"
python3 test/lucene.py "$temp/dre"
python3 test/binary.py "$temp/dre"
python3 test/emf.py "$temp/dre"
python3 test/compressed.py "$temp/dre"
python3 test/zstandard.py "$temp/dre"
python3 test/lz4frames.py "$temp/dre"
python3 test/lzopframes.py "$temp/dre"
python3 test/tararchives.py "$temp/dre"
python3 test/cpioarchives.py "$temp/dre"
python3 test/ararchives.py "$temp/dre"
python3 test/containers.py "$temp/dre"
python3 test/javaclasses.py "$temp/dre"
python3 test/tiffimages.py "$temp/dre"
python3 test/oggpages.py "$temp/dre"
python3 test/flvtags.py "$temp/dre"
python3 test/rpmpackages.py "$temp/dre"
python3 test/pgpages.py "$temp/dre"
python3 test/pgwal.py "$temp/dre"
python3 test/innodb.py "$temp/dre"
python3 test/textcarves.py "$temp/dre"
python3 test/translogs.py "$temp/dre"
if [ -n "${DRE_ES_JARS:-}" ]; then sh scripts/verify-translog.sh "$temp/dre"; fi
python3 test/transloghint.py "$temp/dre"
python3 test/binlog.py "$temp/dre"
python3 test/mp3frames.py "$temp/dre"
python3 test/mp4boxes.py "$temp/dre"
python3 test/matroska.py "$temp/dre"
python3 test/lzstreams.py "$temp/dre"
python3 test/rawfragments.py "$temp/dre"
python3 test/pictures.py "$temp/dre"
python3 test/ziparchives.py "$temp/dre"
python3 test/xlsx.py "$temp/dre"
python3 test/pdfdocs.py "$temp/dre"
python3 test/cfb.py "$temp/dre"
python3 test/biff.py "$temp/dre"
python3 test/elfobjects.py "$temp/dre"
python3 test/peobjects.py "$temp/dre"
python3 test/machobjects.py "$temp/dre"
if [ "${DRE_MIXED:-}" = 1 ]; then
    python3 test/mixedformats.py "$temp/dre"
    python3 test/crosssources.py "$temp/dre"
fi
python3 test/build_matrix.py "$temp/matrix"
cmp "$temp/dre" "$temp/matrix/dre-linux-amd64"
python3 test/build_copies.py "$temp/matrix"
python3 test/bundle_roundtrip.py "$temp/matrix"
for platform in linux/arm64 darwin/arm64 darwin/amd64 windows/amd64
do
    GOOS=${platform%/*} GOARCH=${platform#*/} CGO_ENABLED=0 go build -trimpath -o "$temp/dre-${platform%/*}-${platform#*/}" ./cmd/dre
    suffix=
    if [ "$platform" = windows/amd64 ]; then suffix=.exe; fi
    cmp "$temp/dre-${platform%/*}-${platform#*/}" "$temp/matrix/dre-${platform%/*}-${platform#*/}$suffix"
    echo "built $platform"
    GOOS=${platform%/*} GOARCH=${platform#*/} CGO_ENABLED=0 go build -trimpath -o "$temp/check-${platform%/*}-${platform#*/}" ./test/platformcheck
    echo "fixture runner $platform"
done

package btrfs

import (
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestZstdDeclaration(t *testing.T) {
	for _, tc := range []struct {
		features                     uint64
		algorithm, encryption, other byte
		codec                        string
		window                       int64
	}{
		{zstdFeature, 3, 0, 0, "zstd", 128 << 10},
		{zstdFeature | lzoFeature, 3, 0, 0, "zstd", 128 << 10},
		{0, 3, 0, 0, "", 0}, {lzoFeature, 3, 0, 0, "", 0},
		{zstdFeature, 3, 1, 0, "", 0}, {zstdFeature, 3, 0, 1, "", 0},
		{zstdFeature, 4, 0, 0, "", 0}, {zstdFeature, 1, 0, 0, "zlib", 0},
	} {
		raw := make([]byte, 31)
		le.PutUint64(raw[8:], 120)
		raw[16], raw[17], raw[19] = tc.algorithm, tc.encryption, tc.other
		x := extent{0, item{raw: raw, member: "disk", physical: 1024}}
		m := mapper{d: &disk{format: format{features: tc.features, sector: 4096}}, file: file{n: &inode{size: 120, extents: []extent{x}}}}
		n, e := m.mapExtent(t.Context(), x)
		if e != nil || n != 120 || len(m.runs) != 1 {
			t.Fatal(tc, n, e, m.runs)
		}
		r := m.runs[0]
		if tc.codec == "" {
			if r.State != f.Missing || r.Unit != nil {
				t.Fatal(tc, r)
			}
		} else if r.State != f.Decoded || r.Unit == nil || r.Unit.Codec != tc.codec || r.Unit.MaxWindow != tc.window || !r.Unit.ZeroTail || r.Unit.MinDecoded != 120 || r.Unit.DecodedSize != 4096 {
			t.Fatal(tc, r)
		}
	}
}

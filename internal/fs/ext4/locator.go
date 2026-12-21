package ext4

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func (Driver) Anchor() ([]byte, int64) { return []byte{0x53, 0xef}, 1024 + 56 }
func (Driver) Locate(ctx context.Context, v f.Volume) (int64, error) {
	m, e := v.Single()
	if e != nil {
		return 0, e
	}
	g, p, e := geometryOf(ctx, m)
	if e != nil || !p.Matched || p.Unsupported != "" {
		return 0, e
	}
	// A sparse backup superblock identifies a group, not an independent volume.
	b, ok, e := f.Exact(ctx, m.View, 1024+90, 2)
	if e != nil || !ok || u16(b, 0) != 0 {
		return 0, e
	}
	return g.blocks * g.block, nil
}

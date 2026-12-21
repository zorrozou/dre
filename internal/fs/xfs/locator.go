package xfs

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func (Driver) Anchor() ([]byte, int64) { return []byte("XFSB"), 0 }
func (Driver) Locate(ctx context.Context, v f.Volume) (int64, error) {
	m, e := v.Single()
	if e != nil {
		return 0, e
	}
	g, p, e := detect(ctx, m)
	if e != nil || !p.Matched || p.Unsupported != "" {
		return 0, e
	}
	d := disk{geometry: g, m: m}
	// Even when enough bytes follow a secondary superblock, its AG number
	// must not let it impersonate the first group of a new disk.
	if _, e = d.header(ctx, 0, false); e != nil {
		if isolated(e) {
			return 0, nil
		}
		return 0, e
	}
	return g.blocks * g.block, nil
}

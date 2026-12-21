package ntfs

import (
	"bytes"
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func (Driver) Anchor() ([]byte, int64) { return []byte("NTFS    "), 3 }
func (Driver) Locate(ctx context.Context, v f.Volume) (int64, error) {
	m, e := v.Single()
	if e != nil {
		return 0, e
	}
	g, p, e := boot(ctx, m)
	if e != nil || !p.Matched || p.Unsupported != "" {
		return 0, e
	}
	for _, off := range []int64{g.mft, g.mirror} {
		b, ok, err := f.Exact(ctx, m.View, off, g.recordSize)
		if err != nil {
			return 0, err
		}
		if !ok {
			continue
		}
		if _, err = parse(b, 0, g); err != nil {
			continue
		}
		// Some formatters keep the backup boot sector beyond the addressable
		// cluster count. Include it only when it matches the leading sector.
		if g.sector <= m.Size-g.limit {
			start, ok, e := f.Exact(ctx, m.View, 0, g.sector)
			if e != nil {
				return 0, e
			}
			end, yes, e := f.Exact(ctx, m.View, g.limit, g.sector)
			if e != nil {
				return 0, e
			}
			if ok && yes && bytes.Equal(start, end) {
				return g.limit + g.sector, nil
			}
		}
		return g.limit, nil
	}
	return 0, nil
}

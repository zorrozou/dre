package ntfs

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func (Driver) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, e := v.Single()
	if e != nil || m.ID != q.Member {
		return f.ErrRange
	}
	d, e := openTables(ctx, v, p)
	if e != nil {
		if isolated(e) {
			return emit(u.Observation{Span: q.Span, Kind: u.Unknown, Source: "NTFS metadata or $Bitmap unavailable"})
		}
		return e
	}
	area := f.Span{Length: d.limit / d.cluster * d.cluster}
	if !area.Valid() {
		return f.ErrCorrupt
	}
	label := "NTFS $Bitmap via $MFT"
	if d.mirrorUsed {
		label = "NTFS $Bitmap via $MFTMirr bootstrap"
	}
	if d.volumeMap != nil {
		label += " (linked volume bitmap)"
	}
	return q.Units(ctx, area, d.cluster, label, func(i int64) (u.Kind, error) {
		used, err := d.allocated.bit(ctx, i)
		if err != nil {
			if isolated(err) {
				return u.Unknown, nil
			}
			return "", err
		}
		if used {
			return u.Used, nil
		}
		return u.Free, nil
	}, emit)
}

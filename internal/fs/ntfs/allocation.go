package ntfs

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Only the ordinary primary scanner can provide the mapping evidence
// for an ordered free scan. Alternative boot and mirror methods stay
// separate, even if their reported geometry happens to match.
func (cfg Driver) OrderedCarveAllocation() bool { return cfg == (Driver{}) }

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
	// A cleared bitmap bit cannot release the boot record, the table
	// bootstrap regions, or any known system stream. Do not turn missing
	// bits into proof of occupation either.
	if e = d.reserveSystem(ctx); e != nil {
		if !isolated(e) {
			return e
		}
		return emit(u.Observation{Span: q.Span, Kind: u.Unknown, Source: "NTFS system reservations unavailable"})
	}
	d.system.normalize()
	d.lists.normalize()
	if d.unknownMetadata != 0 {
		label += " with incomplete system mappings"
	} else {
		label += " checked against system records"
	}
	e = q.Units(ctx, area, d.cluster, label, func(i int64) (u.Kind, error) {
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
		at := i * d.cluster
		if at == 0 || d.unknownMetadata != 0 || d.system.contains(at) || d.lists.contains(at) {
			return u.Unknown, nil
		}
		return u.Free, nil
	}, emit)
	if e != nil {
		return e
	}
	// The bitmap describes whole clusters. A trailing partial cluster and
	// the end boot sector are outside that grid. Bound in subtraction
	// before addition, even on views near the signed address limit.
	end := d.limit + min(d.sector, m.Size-d.limit)
	if w, ok := q.Clip(f.Span{Offset: area.End(), Length: end - area.End()}); ok {
		if e = emit(u.Observation{Span: w, Kind: u.Reserved, Source: "NTFS incomplete cluster and end boot area", Confirmed: true}); e != nil {
			return e
		}
	}
	if end < m.Size {
		if w, ok := q.Clip(f.Span{Offset: end, Length: m.Size - end}); ok {
			return emit(u.Observation{Span: w, Kind: u.Unknown, Source: "NTFS beyond end boot area"})
		}
	}
	return ctx.Err()
}

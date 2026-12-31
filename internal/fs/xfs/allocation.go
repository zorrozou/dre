package xfs

import (
	"context"
	"fmt"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func (Driver) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, e := primary(v)
	if e != nil {
		return f.ErrRange
	}
	g, actual, e := detect(ctx, m)
	if e != nil {
		return e
	}
	if !p.Matched || p.Unsupported != "" || actual != p {
		return f.ErrCorrupt
	}
	d := &disk{geometry: g, m: m, vol: v, groups: make([]ag, g.ags)}
	if m.ID != q.Member {
		return d.rtAllocation(ctx, q, emit)
	}
	for i := int64(0); i < g.ags; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := i * g.agblocks
		n := g.agSize(i)
		area := f.Span{Offset: start * g.block, Length: n * g.block}
		w, ok := q.Clip(area)
		if !ok {
			continue
		}
		label := fmt.Sprintf("XFS AG %d free space by block", i)
		if e = d.tree(ctx, i, true); e != nil {
			if !isolated(e) {
				return e
			}
			if e = emit(u.Observation{Span: w, Kind: u.Unknown, Source: label + " invalid or unavailable"}); e != nil {
				return e
			}
			d.groups[i] = ag{}
			continue
		}
		if e = d.reportSpace(ctx, i, q, w, label, emit); e != nil {
			return e
		}
		d.groups[i] = ag{}
	}
	return nil
}

func (d *disk) reportSpace(ctx context.Context, i int64, q u.Query, w f.Span, label string, emit func(u.Observation) error) error {
	start := i * d.agblocks
	n := d.agSize(i)
	var e error
	if e = d.reportRefs(ctx, i, q, w, emit); e != nil {
		return e
	}
	if e = d.reportReverse(ctx, i, q, w, emit); e != nil {
		return e
	}
	// Only the complement of a complete, authenticated tree can exclude
	// old data. It includes metadata and spare blocks held off the free tree.
	report := func(a, b int64, k u.Kind) error {
		if b <= a {
			return nil
		}
		piece, ok := q.Clip(f.Span{Offset: (start + a) * d.block, Length: (b - a) * d.block})
		if !ok {
			return nil
		}
		return emit(u.Observation{Span: piece, Kind: k, Source: label, Confirmed: true})
	}
	cursor := int64(0)
	for _, r := range d.groups[i].extents {
		if e = ctx.Err(); e != nil {
			return e
		}
		if e = report(cursor, r.first, u.Used); e != nil {
			return e
		}
		if e = report(r.first, r.end, u.Free); e != nil {
			return e
		}
		cursor = r.end
	}
	if e = report(cursor, n, u.Used); e != nil {
		return e
	}
	return nil
}

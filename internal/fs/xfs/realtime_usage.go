package xfs

import (
	"context"
	"errors"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func (d *disk) rtAllocation(ctx context.Context, q u.Query, emit func(u.Observation) error) error {
	m, ok := rtMember(d.vol)
	if !ok || m.View == nil || q.Member != m.ID {
		return f.ErrRange
	}
	s := scanner{d: d}
	if e := s.loadGroups(ctx, false); e != nil {
		return e
	}
	if e := d.openRT(ctx); e != nil {
		if !isolated(e) && !errors.Is(e, f.ErrBudget) {
			return e
		}
		return emit(u.Observation{Span: q.Span, Kind: u.Unknown, Source: fmt.Sprintf("XFS realtime allocation not established: %v", e)})
	}
	label := fmt.Sprintf("XFS realtime bitmap and summary for supplied member %s (%s)", m.ID, d.rtOrder)
	report := func(start, end int64, kind u.Kind) error {
		part, ok := q.Clip(f.Span{Offset: start * d.block, Length: (end - start) * d.block})
		if !ok {
			return nil
		}
		return emit(u.Observation{Span: part, Kind: kind, Source: label, Confirmed: true})
	}
	at := int64(0)
	for _, span := range d.rtSpace.extents {
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := report(at, span.first, u.Used); e != nil {
			return e
		}
		if e := report(span.first, span.end, u.Free); e != nil {
			return e
		}
		at = span.end
	}
	end := d.rtCount * d.rtUnit
	if e := report(at, end, u.Used); e != nil {
		return e
	}
	return report(end, d.rtBlocks, u.Reserved)
}

// A data-device AG free-space update never describes an RT extent. Keep
// independently supported inode claims and explicitly report missing history.
func (d *disk) rtHistory(ctx context.Context, q u.Query, emit func(u.Observation) error) error {
	m, ok := rtMember(d.vol)
	if !ok || m.View == nil || q.Member != m.ID {
		return f.ErrRange
	}
	if err := emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: "XFS realtime history only covers retained inode claims, not bitmap changes"}); err != nil {
		return err
	}
	if _, e := d.matchRT(); e != nil {
		return nil
	}
	hist, e := d.history(ctx)
	if e != nil {
		if isolated(e) || errors.Is(e, f.ErrBudget) {
			return nil
		}
		return e
	}
	s := scanner{d: d, hist: hist}
	ix, e := s.claimsFor(ctx, m, true)
	if e != nil {
		return e
	}
	return ix.Visit(ctx, m.View.Descriptor(), q.Span, func(_ int, v u.Observation) error {
		v.At.Timeline = "xlog/" + d.id
		v.Source = "XFS realtime " + v.Source
		return emit(v)
	})
}

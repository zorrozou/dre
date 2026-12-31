package ntfs

import (
	"context"
	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Limit the packed input independently of fragmentation. An observation
// callback can enforce a smaller output budget. The limit applies to the
// requested clusters, not the size or address of the whole volume.
const packedClusterLimit int64 = 1 << 35
const packedTransitionLimit = 1 << 26

// Match the byte intervals produced by Query.Units, coalescing after
// overlaying reservations (not merely at bitmap run boundaries).
func (d *disk) bitmapAllocation(ctx context.Context, q u.Query, area f.Span, label string, emit func(u.Observation) error) error {
	if ctx == nil || !q.Valid() || !area.Valid() || area.Offset != 0 || d.cluster <= 0 || area.Length%d.cluster != 0 || label == "" || emit == nil {
		return f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	w, ok := q.Clip(area)
	if !ok {
		return nil
	}
	first, end := w.Offset/d.cluster, (w.End()-1)/d.cluster+1
	if end-first > packedClusterLimit {
		return f.ErrBudget
	}
	table, err := d.allocated.table()
	if err != nil {
		return err
	}
	// The system reservation set includes complete allocated runs as
	// well as the bootstrap locations. Protect the full intersecting unit.
	blocks := make(reservedRanges, 0, len(d.system)+len(d.lists)+1)
	blocks = append(blocks, f.Span{Length: 1})
	for _, list := range []reservedRanges{d.system, d.lists} {
		for _, span := range list {
			if e := ctx.Err(); e != nil {
				return e
			}
			if !span.Valid() {
				return f.ErrCorrupt
			}
			lo, hi := span.Offset/d.cluster, (span.End()-1)/d.cluster+1
			blocks = append(blocks, f.Span{Offset: lo, Length: hi - lo})
		}
	}
	blocks.normalize()
	var pending u.Observation
	cursor := w.Offset
	flush := func() error {
		if pending.Length == 0 {
			return nil
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		return emit(pending)
	}
	send := func(a, b int64, kind u.Kind) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if a < first || b > end || a >= b {
			return f.ErrCorrupt
		}
		start, stop := max(a*d.cluster, w.Offset), min(b*d.cluster, w.End())
		if start != cursor || start >= stop {
			return f.ErrCorrupt
		}
		cursor = stop
		if pending.Length > 0 && pending.Kind == kind {
			pending.Length = stop - pending.Offset
			return nil
		}
		if e := flush(); e != nil {
			return e
		}
		pending = u.Observation{Span: f.Span{Offset: start, Length: stop - start}, Source: label, Kind: kind, Confirmed: kind != u.Unknown}
		return nil
	}
	idx := 0
	err = table.WalkBits(ctx, first, end-first, packedTransitionLimit, func(r cluster.BitRun) error {
		pos, limit := r.First, r.First+r.Count
		if !r.Known {
			return send(pos, limit, u.Unknown)
		}
		if r.Set {
			return send(pos, limit, u.Used)
		}
		if d.unknownMetadata != 0 {
			return send(pos, limit, u.Unknown)
		}
		for idx < len(blocks) && blocks[idx].Offset < limit {
			x := blocks[idx]
			if x.End() <= pos {
				if idx%256 == 0 {
					if e := ctx.Err(); e != nil {
						return e
					}
				}
				idx++
				continue
			}
			if pos < x.Offset {
				if e := send(pos, x.Offset, u.Free); e != nil {
					return e
				}
				pos = x.Offset
			}
			next := min(x.End(), limit)
			if e := send(pos, next, u.Unknown); e != nil {
				return e
			}
			pos = next
			if pos == limit {
				return nil
			}
			idx++
		}
		return send(pos, limit, u.Free)
	})
	if err != nil {
		return err
	}
	if cursor != w.End() {
		return f.ErrCorrupt
	}
	if err = flush(); err != nil {
		return err
	}
	return ctx.Err()
}

package xfs

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

var _ u.CarvePartitioner = Driver{}

// CarvePartition is independent of the detailed, possibly overlapping
// allocation query. Only the default file scanner can use this path.
func (cfg Driver) CarvePartition() u.AllocationFunc {
	if cfg != (Driver{}) {
		return nil
	}
	return partitionXFS
}

func partitionXFS(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	if ctx == nil || emit == nil || len(v.Members()) != 1 || !q.Span.Valid() {
		return f.ErrRange
	}
	m, e := primary(v)
	if e != nil || m.ID != q.Member || q.End() > m.Size {
		return f.ErrRange
	}
	g, actual, e := detect(ctx, m)
	if e != nil {
		return e
	}
	if !p.Matched || p.Unsupported != "" || p != actual {
		return f.ErrCorrupt
	}
	if g.v4 || g.external || g.rtBlocks != 0 || g.needsRepair {
		return f.ErrRange
	}
	d := &disk{geometry: g, m: m, vol: v, groups: make([]ag, g.ags)}
	for i := q.Offset / g.block / g.agblocks; i < g.ags; i++ {
		if e = ctx.Err(); e != nil {
			return e
		}
		start := i * g.agblocks * g.block
		if start >= q.End() {
			break
		}
		w, ok := q.Clip(f.Span{Offset: start, Length: g.agSize(i) * g.block})
		if !ok {
			return f.ErrRange
		}
		if e = d.partitionAG(ctx, i, w, emit); e != nil {
			return e
		}
		d.groups[i] = ag{}
	}
	if end := max(q.Offset, g.blocks*g.block); end < q.End() {
		if e = emit(u.Observation{Span: f.Span{Offset: end, Length: q.End() - end}, Kind: u.Unknown, Source: "XFS outside data volume"}); e != nil {
			return e
		}
	}
	return ctx.Err()
}

// Check both space trees, the inode tree and metadata reservations before
// reporting any free byte. Do not turn a failed callback into an
// isolated group error or send a second answer for the same range.
func (d *disk) partitionAG(ctx context.Context, id int64, w f.Span, emit func(u.Observation) error) error {
	label := fmt.Sprintf("XFS AG %d", id)
	unavailable := func(e error, what string) error {
		if !isolated(e) {
			return e
		}
		return emit(u.Observation{Span: w, Kind: u.Unknown, Source: label + " " + what + " unavailable"})
	}
	if e := d.verifiedSpace(ctx, id); e != nil {
		return unavailable(e, "space")
	}
	if e := d.tree(ctx, id, false); e != nil {
		return unavailable(e, "inodes")
	}
	if e := d.reserveGroup(ctx, id); e != nil {
		return unavailable(e, "reservations")
	}
	a := &d.groups[id]
	n := d.agSize(id)
	for i, r := range a.system {
		if i%1024 == 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
		}
		if r.first < 0 || r.end <= r.first || r.end > n {
			return unavailable(f.ErrCorrupt, "reservation geometry")
		}
	}
	q := u.Query{Member: d.m.ID, Span: w}
	return u.OverlayCarveMap(ctx, w, label, 1<<20, func(add func(u.Observation) error) error {
		if e := d.reportSpace(ctx, id, q, w, label+" free space by block", add); e != nil {
			return e
		}
		return d.reportReserved(ctx, id, q, label, add)
	}, emit)
}

func (d *disk) reportReserved(ctx context.Context, id int64, q u.Query, label string, add func(u.Observation) error) error {
	mark := func(block, n int64, kind string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		part, ok := q.Clip(f.Span{Offset: block * d.block, Length: n * d.block})
		if !ok {
			return nil
		}
		return add(u.Observation{Span: part, Kind: u.Used, Confirmed: true, Source: label + kind})
	}
	for _, r := range d.groups[id].system {
		if e := mark(id*d.agblocks+r.first, r.end-r.first, " allocation metadata"); e != nil {
			return e
		}
	}
	if d.logblocks > 0 && !d.external {
		return mark(d.logstart, d.logblocks, " internal log")
	}
	return ctx.Err()
}

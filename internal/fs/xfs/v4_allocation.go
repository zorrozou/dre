package xfs

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

var _ u.InspectionMethod = survivingDriver{}

// Do not make this a general allocation provider for other recovery
// paths. In particular, allocation history and a claim of recoverable
// contents cannot be inferred from two agreeing current indexes.
type v4Inspector struct {
	f.Driver
	cfg Driver
}

func (d survivingDriver) AllocationInspector() u.Provider {
	if !d.v4Primary || !d.v4 || !d.surviving || !d.backup || d.truncated || d.knownStride != 0 {
		return nil
	}
	return v4Inspector{Driver: d, cfg: d.Driver}
}

// Embedding Driver also promotes its V5 allocation implementation.
// Prevent a V4 recovery method from advertising that unrelated map to
// consumers such as --free-carves-only. Only the inspector above opts in.
func (d survivingDriver) AcceptAllocation(s f.Slot) bool {
	return !d.v4 && d.Driver.AcceptAllocation(s)
}

// Only the metadata inspector guarantees one exact cover with no
// overlapping reverse maps. Do not apply this to the V5 provider.
func (v4Inspector) OrderedInspection() bool { return true }

func (v4Inspector) AcceptAllocation(s f.Slot) bool {
	return s.Role == "data" && !s.Missing && s.Size > 0
}

func (c v4Inspector) Allocation(ctx context.Context, v f.Volume, prior f.Probe, q u.Query, emit func(u.Observation) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m, e := v.Single()
	if e != nil || m.ID != q.Member || m.Role != "data" || !q.Valid() || q.End() > m.Size || m.View == nil || !m.View.Descriptor().Read.Contains(q.Span) || emit == nil {
		return f.ErrRange
	}
	if !c.cfg.v4Primary || !prior.Matched || prior.Unsupported != "" {
		return f.ErrCorrupt
	}
	g, p, e := c.cfg.geometryFor(ctx, v, m)
	if e != nil {
		return e
	}
	if p != prior || !g.v4 || g.block*g.blocks != m.Size || int64(len(g.remaining)) != g.ags {
		return f.ErrCorrupt
	}
	d := &disk{geometry: g, m: m, vol: v, groups: make([]ag, g.ags)}
	var detail string
	if c.cfg.v4Owners {
		s := &scanner{d: d}
		if e = s.loadGroups(ctx, false); e != nil {
			return e
		}
		detail, e = d.checkV4Owners(ctx)
		if e != nil {
			if !isolated(e) {
				return e
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return emit(u.Observation{Span: q.Span, Kind: u.Unknown, Source: "XFS V4 ownership incomplete: " + detail})
		}
	}
	stride := g.agblocks * g.block
	for id := q.Offset / stride; id <= (q.End()-1)/stride; id++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		span := f.Span{Offset: id * stride, Length: d.agSize(id) * g.block}
		part, ok := q.Clip(span)
		if !ok || !g.remaining[id] {
			return f.ErrCorrupt
		}
		if c.cfg.v4Owners {
			e = d.v4Describe(ctx, id, part, detail, emit)
		} else {
			e = d.v4Observe(ctx, id, part, emit)
		}
		if e != nil {
			return e
		}
		// Keep only this group's tree pages and reservations in memory.
		d.groups[id] = ag{}
	}
	return ctx.Err()
}

func (d *disk) v4Observe(ctx context.Context, id int64, part f.Span, emit func(u.Observation) error) error {
	label := fmt.Sprintf("XFS V4 AG %d", id)
	// No prefix from a damaged or partially read tree can be emitted as
	// free. A local fault does not contaminate the next independent AG.
	check := "ABTB/ABTC"
	err := d.tree(ctx, id, true)
	if err == nil {
		check = "IABT"
		err = d.tree(ctx, id, false)
	}
	if err == nil {
		check = "AGFL and reservations"
		err = d.protect(ctx, id)
	}
	if err != nil {
		if !isolated(err) {
			return err
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		return emit(u.Observation{Span: part, Kind: u.Unknown, Source: label + " " + check + " invalid or unavailable"})
	}
	return d.v4Describe(ctx, id, part, "", emit)
}

func (d *disk) v4Describe(ctx context.Context, id int64, part f.Span, owners string, emit func(u.Observation) error) error {
	label := fmt.Sprintf("XFS V4 AG %d", id)
	if owners != "" {
		label += " " + owners
	}
	a := &d.groups[id]
	start := id * d.agblocks * d.block
	end := (part.End()-start-1)/d.block + 1
	for at := (part.Offset - start) / d.block; at < end; {
		if e := ctx.Err(); e != nil {
			return e
		}
		next, metadata := a.boundary(at, end)
		stop, free := regionBoundary(a.extents, at, next)
		if stop <= at || metadata && free {
			return f.ErrCorrupt
		}
		kind := u.Used
		why := " allocated outside paired free indexes"
		switch {
		case metadata:
			kind = u.Reserved
			why = " fixed and allocation metadata, inode storage or internal log"
			if owners != "" {
				why = " fixed metadata, inodes, log, directories, link storage or BMAP pages"
			}
		case free:
			kind = u.Free
			why = " ABTB and ABTC agree, allocation only, contents unchecked"
		}
		low, high := max(part.Offset, start+at*d.block), min(part.End(), start+stop*d.block)
		if high <= low {
			return f.ErrCorrupt
		}
		if e := emit(u.Observation{Span: f.Span{Offset: low, Length: high - low}, Kind: kind, Confirmed: true, Source: label + why}); e != nil {
			return e
		}
		at = stop
	}
	return nil
}

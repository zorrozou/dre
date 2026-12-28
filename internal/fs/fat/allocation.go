package fat

import (
	"context"
	"errors"
	"fmt"
	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func (Driver) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	d, found, e := classic(ctx, v)
	if e != nil {
		return e
	}
	if d == nil || found != p || p.Unsupported != "" || d.member.ID != q.Member {
		return f.ErrCorrupt
	}
	if e = prefix(q, d.grid, "FAT boot, tables and fixed root", emit); e != nil {
		return e
	}
	if w, ok := q.Clip(d.grid.Area); ok && d.discarded != 0 {
		if e = emit(u.Observation{Span: w, Kind: u.Unknown, Source: "one or more FAT headers unavailable"}); e != nil {
			return e
		}
	}
	for n, t := range d.copies {
		label := fmt.Sprintf("FAT%d selected table %d", d.bits, n)
		e = q.Units(ctx, d.grid.Area, d.grid.Unit, label, func(i int64) (u.Kind, error) {
			raw, err := t.At(ctx, d.grid.First+uint64(i))
			if errors.Is(err, f.ErrGap) {
				return u.Unknown, nil
			}
			if err != nil {
				return "", err
			}
			switch d.classicLink(raw).Status {
			case c.Free:
				return u.Free, nil
			case c.Bad, c.Reserved:
				return u.Reserved, nil
			default:
				return u.Used, nil
			}
		}, emit)
		if e != nil {
			return e
		}
	}
	return nil
}

func prefix(q u.Query, grid c.Grid, label string, emit func(u.Observation) error) error {
	if w, ok := q.Clip(f.Span{Length: grid.Area.Offset}); ok {
		return emit(u.Observation{Span: w, Kind: u.Reserved, Source: label, Confirmed: true})
	}
	return nil
}
func (ExFAT) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	d, found, e := exBoot(ctx, v)
	if e != nil {
		return e
	}
	if d == nil || found != p || p.Unsupported != "" || d.member.ID != q.Member {
		return f.ErrCorrupt
	}
	if e = prefix(q, d.grid, "exFAT boot regions and FAT area", emit); e != nil {
		return e
	}
	w, ok := q.Clip(d.grid.Area)
	if !ok {
		return nil
	}
	for _, reason := range d.ex.problems {
		if e = emit(u.Observation{Span: w, Kind: u.Unknown, Source: reason}); e != nil {
			return e
		}
	}
	// Locate the current bitmap through the root. Do not scan user
	// subdirectories or read data streams for a current allocation query.
	s := &scanner{volume: d, owners: map[uint64]*file{}}
	root := &file{dir: true, first: d.root}
	if e = s.live(ctx, root); e != nil {
		return e
	}
	var slots []slot
	if !root.skipped && !root.conflicting {
		slots, e = s.readDirectory(ctx, root)
		if e != nil {
			return e
		}
	}
	e = s.bootstrap(ctx, root, slots)
	if e != nil {
		if e != f.ErrCorrupt && e != f.ErrRange && !errors.Is(e, f.ErrGap) {
			return e
		}
		return emit(u.Observation{Span: w, Kind: u.Unknown, Source: "exFAT root or allocation bitmap bootstrap failed"})
	}
	label := fmt.Sprintf("exFAT allocation bitmap %d", d.ex.active)
	return q.Units(ctx, d.grid.Area, d.grid.Unit, label, func(i int64) (u.Kind, error) {
		bit, err := d.ex.bitmap.At(ctx, uint64(i))
		if errors.Is(err, f.ErrGap) {
			return u.Unknown, nil
		}
		if err != nil {
			return "", err
		}
		if bit == 0 {
			return u.Free, nil
		}
		return u.Used, nil
	}, emit)
}

var _ u.PaddingProvider = ExFAT{}

// The FAT offset and length exclude sectors between the end of the last
// FAT and the start of the cluster heap. Still classify them as reserved
// in normal queries. Only two agreeing, clean boot regions qualify here.
func (ExFAT) AlignmentPadding(ctx context.Context, v f.Volume, p f.Probe, member string) (f.Span, error) {
	d, found, e := exBoot(ctx, v)
	if e != nil {
		return f.Span{}, e
	}
	if d == nil || found != p || p.Unsupported != "" || d.member.ID != member {
		return f.Span{}, f.ErrCorrupt
	}
	if len(d.ex.problems) != 0 || d.ex.count != 1 {
		return f.Span{}, nil
	}
	return d.ex.padding, nil
}

// The first FAT cluster need not start at a multiple of the cluster size.
func (Driver) AllocationOrigin(ctx context.Context, v f.Volume, p f.Probe) (int64, error) {
	d, found, e := classic(ctx, v)
	if e != nil {
		return 0, e
	}
	if d == nil || found != p || p.Unsupported != "" {
		return 0, f.ErrCorrupt
	}
	return d.grid.Area.Offset, nil
}
func (ExFAT) AllocationOrigin(ctx context.Context, v f.Volume, p f.Probe) (int64, error) {
	d, found, e := exBoot(ctx, v)
	if e != nil {
		return 0, e
	}
	if d == nil || found != p || p.Unsupported != "" {
		return 0, f.ErrCorrupt
	}
	return d.grid.Area.Offset, nil
}

package xfs

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// v4FreeGuard is a map-only method. It never exposes a filesystem
// object. Both an ownership census and an independent log pass are
// mandatory. The ordinary V4 recovery paths do not implement this role.
type v4FreeGuard struct{ v4Inspector }

var _ u.PartitionGuard = v4FreeGuard{}

// v4Describe walks the entire clipped member interval exactly once in
// increasing address order. The switch is specific to the carve guard.
func (v4FreeGuard) OrderedCarveAllocation() bool { return true }

var _ f.MultiDevice = v4FreeGuard{}

func (g v4FreeGuard) ValidateMembers(slots []f.Slot) error {
	if len(slots) != 1 || !g.AcceptAllocation(slots[0]) || slots[0].ID != "data" {
		return f.ErrRange
	}
	return nil
}

type v4Exclusions struct {
	problem string
	ranges  []f.Span
	checked bool
}

func (s *v4Exclusions) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	if e := ctx.Err(); e != nil {
		return f.Batch{}, e
	}
	if cursor != 0 || limit <= 0 {
		return f.Batch{}, f.ErrRange
	}
	b := f.Batch{Done: true}
	if !s.checked {
		if s.problem == "" {
			return f.Batch{}, f.ErrCorrupt
		}
		b.Issues = []f.Finding{{Check: "XFS V4 carving exclusions", Result: "incomplete", Reason: s.problem}}
	}
	return b, nil
}

func (g v4FreeGuard) CarveClaims(ctx context.Context, scanner f.Scanner, emit func(f.Span) error) error {
	s, ok := scanner.(*v4Exclusions)
	if !ok || s == nil || !s.checked || s.problem != "" || emit == nil {
		return f.ErrCorrupt
	}
	for _, w := range s.ranges {
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := emit(w); e != nil {
			return e
		}
	}
	return ctx.Err()
}

func (g v4FreeGuard) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	m, e := v.Single()
	if e != nil || m.ID != "data" || m.Role != "data" || !g.cfg.v4Owners {
		return nil, f.ErrRange
	}
	geo, actual, e := g.cfg.geometryFor(ctx, v, m)
	if e != nil {
		return nil, e
	}
	if !p.Matched || p.Unsupported != "" || actual != p || !geo.v4 || geo.block*geo.blocks != m.Size {
		return nil, f.ErrCorrupt
	}
	d := &disk{geometry: geo, m: m, vol: v, groups: make([]ag, geo.ags), secondary: true, v4Guard: true}
	index := &scanner{d: d}
	if e = index.loadGroups(ctx, false); e != nil {
		return nil, e
	}
	stop := func(reason string, e error) (f.Scanner, error) {
		if e != nil && !isolated(e) {
			return nil, e
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &v4Exclusions{problem: reason}, nil
	}
	if reason, e := d.checkV4Owners(ctx); e != nil {
		return stop(reason, e)
	}
	history, e := d.history(ctx)
	if e != nil || !d.cleanEndpoint || d.activeTail != 0 || d.logHead>>32 != 1 || len(history) == 0 {
		return stop("requires a complete first log cycle and verified terminal unmount", e)
	}
	d.v4History = history
	ids := make([]uint64, 0, len(history))
	for n := range history {
		ids = append(ids, n)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var s v4Exclusions
	for _, n := range ids {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if e := d.guardVersions(ctx, n, &s); e != nil {
			return stop(fmt.Sprintf("inode %d lacks a supported, complete sequence of logged mappings", n), e)
		}
	}
	s.checked = true
	return &s, ctx.Err()
}

// Only the current BMAP root can be compared with the current tree.
// In the log the short root is expanded into a long-header BMAP page.
// Compare all keys and pointers using the capacity of each representation.
// Never follow a historical pointer into today's file contents.
func matchesV4Root(diskPart, logPart []byte) bool {
	if len(diskPart) < 20 || len(logPart) < 40 || string(logPart[:4]) != "BMAP" ||
		u64(logPart, 8) != math.MaxUint64 || u64(logPart, 16) != math.MaxUint64 ||
		!bytes.Equal(diskPart[:4], logPart[4:8]) {
		return false
	}
	n := int(u16(diskPart, 2))
	cap := (len(diskPart) - 4) / 16
	if u16(diskPart, 0) < 1 || u16(diskPart, 0) > 10 || n < 1 || n > cap || len(logPart) != 24+n*16 {
		return false
	}
	return bytes.Equal(diskPart[4:4+n*8], logPart[24:24+n*8]) &&
		bytes.Equal(diskPart[4+cap*8:4+(cap+n)*8], logPart[24+n*8:])
}

func (d *disk) guardVersions(ctx context.Context, n uint64, s *v4Exclusions) error {
	versions := d.v4History[n]
	valid, free := d.slot(n)
	if !valid || len(versions) == 0 {
		return f.ErrGap
	}
	last := versions[0]
	if free != (last.mode == 0) {
		return f.ErrCorrupt
	}
	if last.format == btree {
		if free || (last.mode != regular && last.mode != directory) {
			return f.ErrCorrupt
		}
		off, e := d.inodeOffset(n)
		if e != nil {
			return e
		}
		b, e := d.read(ctx, off, d.inodeSize)
		if e != nil {
			return e
		}
		end := len(b)
		if b[82] != 0 {
			end = 100 + int(b[82])*8
		}
		if end > len(b) || u32(b, 96) != math.MaxUint32 || !sameV4Core(b[:96], last.v2core) || !matchesV4Root(b[100:end], last.body) {
			return f.ErrCorrupt
		}
	} else if _, e := d.inodeAt(ctx, n); e != nil {
		return e
	}
	var order uint64
	for i, in := range versions {
		if e := ctx.Err(); e != nil {
			return e
		}
		if in.number != n || in.lsn>>32 != 1 || in.lsn >= d.logHead || i > 0 && in.lsn >= order || len(in.v2core) != 96 || u16(in.v2core, 80) != 0 {
			return f.ErrCorrupt
		}
		order = in.lsn
		switch in.format {
		case btree:
			if i != 0 {
				return f.ErrGap
			}
		case local:
			if in.mode != directory || in.count != 0 || u64(in.v2core, 64) != 0 {
				return f.ErrCorrupt
			}
		case extents:
			if in.count == 0 {
				if len(in.body) > 0 || u64(in.v2core, 64) != 0 {
					return f.ErrCorrupt
				}
				continue
			}
			if (in.mode != regular && in.mode != directory) || uint64(len(in.body)) != in.count*16 {
				return f.ErrCorrupt
			}
			runs, e := d.fork(ctx, in)
			if e != nil {
				return e
			}
			var blocks int64
			for _, r := range runs {
				if len(s.ranges) >= 1<<19 {
					return f.ErrBudget
				}
				blocks += r.length
				s.ranges = append(s.ranges, f.Span{Offset: r.physical * d.block, Length: r.length * d.block})
			}
			if uint64(blocks) != u64(in.v2core, 64) {
				return f.ErrCorrupt
			}
		default:
			return f.ErrCorrupt
		}
	}
	return nil
}

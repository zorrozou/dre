package fat

import (
	"bytes"
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// FSInfo counters are advisory. The backup can have older values.
func fsInfo(b []byte, count uint64) bool {
	if len(b) < 512 || u32(b, 0) != 0x41615252 || u32(b, 484) != 0x61417272 || u32(b, 508) != 0xaa550000 {
		return false
	}
	free, next := uint64(u32(b, 488)), uint64(u32(b, 492))
	return (free == 0xffffffff || free <= count) && (next == 0xffffffff || next >= 2 && next < count+2)
}

// Strict FAT32 history needs both boot copies, both information sectors,
// clean shutdown and the complete pair of mirrored FATs. A local agreement
// on the queried entries alone is not enough for a historical assessment.
func (d *volume) mirroredHistory(ctx context.Context) (bool, error) {
	if d.bits != 32 || len(d.copies) != 2 || d.discarded != 0 {
		return false, nil
	}
	v := d.member.View
	boot, ok, e := f.Exact(ctx, v, 0, 512)
	if e != nil || !ok {
		return false, e
	}
	sector := int64(u16(boot, 11))
	reserved, info, backup := int64(u16(boot, 14)), int64(u16(boot, 48)), int64(u16(boot, 50))
	if sector < 512 || sector > 4096 || reserved < 4 || info == 0 || backup == 0 || info >= backup || backup+info >= reserved || u16(boot, 40)&0x80 != 0 {
		return false, nil
	}
	primary, ok, e := f.Exact(ctx, v, 0, sector)
	if e != nil || !ok {
		return false, e
	}
	other, ok, e := f.Exact(ctx, v, backup*sector, sector)
	if e != nil || !ok || !bytes.Equal(primary, other) {
		return false, e
	}
	for _, i := range []int64{info, backup + info} {
		b, ok, e := f.Exact(ctx, v, i*sector, sector)
		if e != nil || !ok || !fsInfo(b, d.grid.Count()) {
			return false, e
		}
	}
	size := int64(u32(boot, 36)) * sector
	if size < 8 || size > 512<<20 || reserved*sector+2*size != d.grid.Area.Offset {
		return false, nil
	}
	for at := int64(0); at < size; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		off, n := reserved*sector+at, min(int64(64<<10), size-at)
		a, ok, e := f.Exact(ctx, v, off, n)
		if e != nil || !ok {
			return false, e
		}
		b, ok, e := f.Exact(ctx, v, off+size, n)
		if e != nil || !ok || !bytes.Equal(a, b) || at == 0 && u32(a, 4)&0x0c000000 != 0x0c000000 {
			return false, e
		}
		at += n
	}
	return true, nil
}

type clusterClaims struct{ Driver }

var _ u.WholeUnitHistory = Driver{}

func (d Driver) WholeUnitHistory() u.Historian { return clusterClaims{d} }
func (clusterClaims) AllocationHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	return classicHistory(ctx, v, p, q, emit, true)
}

func (Driver) AllocationHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	return classicHistory(ctx, v, p, q, emit, false)
}
func classicHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error, whole bool) error {
	d, match, err := classic(ctx, v)
	if err != nil {
		return err
	}
	if d == nil || match != p || p.Unsupported != "" || q.Member != d.member.ID {
		return f.ErrCorrupt
	}
	ok, err := d.mirroredHistory(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: "FAT history requires clean FAT32 boot, FSInfo and mirrored tables"})
	}
	return d.deletedClaims(ctx, q, emit, whole)
}
func (ExFAT) AllocationHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	d, match, err := exBoot(ctx, v)
	if err != nil {
		return err
	}
	if d == nil || match != p || p.Unsupported != "" || q.Member != d.member.ID {
		return f.ErrCorrupt
	}
	if len(d.ex.problems) > 0 {
		return emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: "exFAT history requires clean and consistent boot regions"})
	}
	return d.deletedClaims(ctx, q, emit, false)
}

func (d *volume) deletedClaims(ctx context.Context, q u.Query, emit func(u.Observation) error, whole bool) error {
	s, err := d.inventory(ctx)
	if err != nil {
		return err
	}
	incomplete := len(s.issues) > 0
	for _, n := range s.files {
		if e := ctx.Err(); e != nil {
			return e
		}
		if !n.deleted || n.dir || n.size == 0 || n.initialized == 0 {
			continue
		}
		if _, valid := n.paths(); !valid || n.ambiguous || n.skipped || n.conflicting {
			incomplete = true
			continue
		}
		length := n.initialized
		label := "FAT32 deleted short entry"
		if d.ex != nil {
			if n.contiguous {
				if _, e := d.grid.Range(n.first, uint64((n.size-1)/d.grid.Unit+1)); e != nil {
					incomplete = true
					continue
				}
			}
			label = "exFAT checked deleted entry set"
		}
		// The starting cluster survives independently of a chain. For
		// NoFatChain streams the complete position is encoded in the entry.
		if !n.contiguous && n.size > d.grid.Unit {
			length = min(length, d.grid.Unit)
			incomplete = true
			label += " first cluster only"
		}
		count := uint64((length-1)/d.grid.Unit + 1)
		span, e := d.grid.Range(n.first, count)
		if e != nil {
			incomplete = true
			continue
		}
		if whole {
			label += " full reserved clusters"
		} else {
			span.Length = length
		}
		w, ok := q.Clip(span)
		if !ok {
			continue
		}
		if err = emit(u.Observation{Span: w, Kind: u.Claimed, Source: fmt.Sprintf("%s at byte %d", label, n.at), Owner: strconv.FormatInt(n.at, 10), Confirmed: true}); err != nil {
			return err
		}
	}
	if incomplete {
		return emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: "incomplete directory evidence or deleted cluster chain"})
	}
	return nil
}

package ext4

import (
	"context"
	"fmt"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func (Driver) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, e := dataMember(v)
	if e != nil || m.ID != q.Member {
		return f.ErrRange
	}
	d, e := openDisk(ctx, m, p)
	if e != nil {
		if isolated(e) {
			return emit(u.Observation{Span: q.Span, Kind: u.Unknown, Source: "ext4 group descriptors unavailable"})
		}
		return e
	}
	if d.first != 0 {
		if w, ok := q.Clip(f.Span{Length: d.first * d.block}); ok {
			if e = emit(u.Observation{Span: w, Kind: u.Reserved, Source: "ext4 before first block", Confirmed: true}); e != nil {
				return e
			}
		}
	}
	for i, g := range d.groupsData {
		if err := ctx.Err(); err != nil {
			return err
		}
		first := d.first + int64(i)*d.bpg
		area := f.Span{Offset: first * d.block, Length: min(d.bpg, d.blocks-first) * d.block}
		w, ok := q.Clip(area)
		if !ok {
			continue
		}
		source := fmt.Sprintf("ext4 group %d block bitmap %d", i, g.blockMap)
		// Validate a whole bitmap once. A missing page or uninitialized group
		// cannot be assumed to describe only unused space.
		if _, e = d.allocation(ctx, int64(i), 0, false); e != nil {
			if !isolated(e) {
				return e
			}
			if e = emit(u.Observation{Span: w, Kind: u.Unknown, Source: source + " invalid, uninitialized or unavailable"}); e != nil {
				return e
			}
			continue
		}
		bits := d.cache[int64(i)*2]
		e = q.Units(ctx, area, d.block, source, func(j int64) (u.Kind, error) {
			if d.metadataBlock(first + j) {
				return u.Reserved, nil
			}
			if bits[j/8]&(1<<uint(j%8)) != 0 {
				return u.Used, nil
			}
			return u.Free, nil
		}, emit)
		if e != nil {
			return e
		}
	}
	return nil
}

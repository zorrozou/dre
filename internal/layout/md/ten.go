package md

import (
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// tenGeometry expresses distances in chunks, except for the byte unit.
// Logical chunks occupy near slots before advancing to the next row.
// Far groups store their copies in separate bands or adjacent rows.
type tenGeometry struct {
	width, near, far, set      int
	unit, stride, rows, usable int64
	offset                     bool
}

func newTen(r c.MDArray) (tenGeometry, int64, error) {
	g := tenGeometry{width: len(r.Members), near: int(r.Layout & 255), far: int(r.Layout >> 8 & 255), offset: r.Layout&(1<<16) != 0, unit: r.Chunk}
	copies := g.near * g.far
	if g.width > maxSlots || copies < 2 || copies > g.width || g.unit < 4096 || g.unit > 64<<20 || g.unit&(g.unit-1) != 0 || r.Component <= 0 {
		return g, 0, fmt.Errorf("%w: invalid RAID10 width, copy count or chunk", c.ErrGrant)
	}
	switch r.Layout >> 17 {
	case 0:
		g.set = g.width
	case 2:
		g.set = copies
	default:
		return g, 0, fmt.Errorf("%w: obsolete or unknown RAID10 far set", c.ErrGrant)
	}
	// With interleaved far rows a near group crossing the last slot may
	// overlap another group. Do not infer an order for these mixed layouts.
	if (g.offset || g.set != g.width) && g.far > 1 && g.width%g.near != 0 {
		return g, 0, fmt.Errorf("%w: ambiguous split RAID10 replica group", c.ErrGrant)
	}
	bands := r.Component / g.unit / int64(g.far)
	available, e := checkedSize(bands, int64(g.width))
	if e != nil {
		return g, 0, e
	}
	g.usable = available / int64(g.near)
	size, e := checkedSize(g.usable, g.unit)
	if e != nil {
		return g, 0, e
	}
	// The last logical chunk may not occupy the full physical row.
	used, e := checkedSize(g.usable, int64(copies))
	if e != nil {
		return g, 0, e
	}
	g.rows = 1 + (used-1)/int64(g.width)
	g.stride = g.rows / int64(g.far)
	if g.offset {
		g.stride = 1
	}
	if g.rows > r.Component/g.unit || g.stride <= 0 {
		return g, 0, c.ErrRange
	}
	return g, size, nil
}

func (g tenGeometry) locations(logical int64) ([]request, error) {
	if logical < 0 || logical >= g.usable {
		return nil, c.ErrRange
	}
	first := logical * int64(g.near)
	row := first / int64(g.width)
	if g.offset {
		row *= int64(g.far)
	}
	slot := int(first % int64(g.width))
	out := make([]request, 0, g.near*g.far)
	var seen [maxSlots]bool
	for i := 0; i < g.near; i++ {
		start := (slot / g.set) * g.set
		if start+g.set > g.width {
			start -= g.set
		}
		count := g.set
		if g.width-start < 2*g.set {
			count = g.width - start
		}
		for j := 0; j < g.far; j++ {
			d := start + (slot-start+j*g.near)%count
			p := row + int64(j)*g.stride
			if d < 0 || d >= g.width || seen[d] || p < 0 || p >= g.rows {
				return nil, c.ErrCorrupt
			}
			seen[d] = true
			out = append(out, request{d, p * g.unit, "mirror"})
		}
		slot++
		if slot == g.width {
			slot = 0
			row++
		}
	}
	return out, nil
}

func (a *array) raidTen(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	unit := a.ten.unit
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		in := at % unit
		n := min(w.End()-at, unit-in)
		copies, e := a.ten.locations(at / unit)
		if e != nil {
			return e
		}
		for i := range copies {
			copies[i].pos += in
		}
		if e := a.replicas(ctx, c.Span{Offset: at, Length: n}, copies, emit); e != nil {
			return e
		}
		at += n
	}
	return nil
}

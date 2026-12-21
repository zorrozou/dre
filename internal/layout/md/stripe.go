package md

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Every zone includes exactly the slots still large enough for its rows.
// The original multi-zone layout rotates by the preceding logical units.
// The alternate layout restarts at the first surviving slot in each zone.
func (a *array) makeZones(sizes []int64) (int64, error) {
	if len(sizes) > 0 && len(sizes) != len(a.slots) {
		return 0, c.ErrRange
	}
	chunk := a.layout.Chunk
	if chunk <= 0 {
		return 0, c.ErrRange
	}
	hasLayout := true
	for i := range a.slots {
		m := &a.slots[i]
		if m.disk == nil {
			if len(sizes) == 0 {
				return 0, fmt.Errorf("%w: missing RAID0 member needs per-slot sizes", c.ErrGrant)
			}
			m.size = sizes[i]
		} else {
			if m.disk.Flags&4096 == 0 || a.layout.Version == "0.90" {
				hasLayout = false
			}
			m.size = m.size / chunk * chunk
		}
		if m.size <= 0 || m.size%chunk != 0 || len(sizes) > 0 && sizes[i] != m.size {
			return 0, fmt.Errorf("%w: RAID0 member %d size", c.ErrRange, i)
		}
	}
	var start, end int64
	for {
		z := c.Zone{Start: start}
		next := int64(math.MaxInt64)
		for i, m := range a.slots {
			if m.size <= start {
				continue
			}
			next = min(next, m.size)
			z.Slots = append(z.Slots, i)
		}
		if len(z.Slots) == 0 {
			return end, nil
		}
		width := int64(len(z.Slots))
		n, e := checkedSize(next-start, width)
		if e != nil || n > math.MaxInt64-end {
			return 0, c.ErrRange
		}
		z.Span = c.Span{Offset: end, Length: n}
		if start > 0 && width > 1 {
			if !hasLayout || a.layout.Layout != 1 && a.layout.Layout != 2 {
				return 0, fmt.Errorf("%w: RAID0 multi-zone layout is unspecified", c.ErrGrant)
			}
			if a.layout.Layout == 1 {
				z.Shift = int((end / chunk) % width)
			}
		}
		a.zones = append(a.zones, z)
		end += n
		start = next
	}
}

func (a *array) striped(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	chunk := a.layout.Chunk
	zi := sort.Search(len(a.zones), func(i int) bool { return a.zones[i].End() > w.Offset })
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		if zi >= len(a.zones) {
			return c.ErrCorrupt
		}
		z := a.zones[zi]
		width := int64(len(z.Slots))
		unit, delta := (at-z.Offset)/chunk, (at-z.Offset)%chunk
		number := z.Slots[(unit%width+int64(z.Shift))%width]
		pos := z.Start + (unit/width)*chunk + delta
		n := min(chunk-delta, w.End()-at)
		m := a.slots[number]
		if m.input == nil {
			piece := content.Piece{Extent: c.Extent{Span: c.Span{Offset: at, Length: n}, State: c.Missing, Reason: fmt.Sprintf("RAID0 unavailable slot %d", number)}}
			if err := emit(piece); err != nil {
				return err
			}
		} else {
			base := m.disk.Data.Offset + pos
			src := c.Span{Offset: base, Length: n}
			if !m.disk.Data.Contains(src) {
				return c.ErrRange
			}
			if content.Tracing(ctx) {
				if err := content.MappedRead(ctx, m.input, c.Mapping{View: a.desc.ID, Kind: "md-stripe", Logical: at, Parent: m.input.Descriptor().ID, Address: base}, n, emit); err != nil {
					return err
				}
				at += n
				if at == z.End() {
					zi++
				}
				continue
			}
			next := base
			err := m.input.Read(ctx, src, func(p content.Piece) error {
				if p.Offset != next || !src.Contains(p.Span) {
					return c.ErrCorrupt
				}
				next = p.End()
				p.Offset = at + (p.Offset - base)
				return emit(p)
			})
			if err != nil {
				return err
			}
			if next != src.End() {
				return c.ErrCorrupt
			}
		}
		at += n
		if at == z.End() {
			zi++
		}
	}
	return nil
}

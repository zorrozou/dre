package md

import (
	"context"
	"fmt"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// During a shrink some roles still refer to the old, wider stripe.
func slotCount(r *c.MDRecord) int {
	n := r.Count
	if r.Change != nil && r.Change.Delta < 0 {
		n -= r.Change.Delta
	}
	return n
}

func usableMember(r *c.MDRecord) bool {
	return r.Role == "active" || r.Role == "recovering" && r.Recovered > 0 && r.Slot >= 0 && len(r.Issues) == 0
}

func sameChange(a, b *c.MDRecord) bool {
	if a.Change == nil || b.Change == nil {
		return a.Change == b.Change
	}
	x, y := *a.Change, *b.Change
	// Checkpoint differences create an uncertain interval. Data shifts
	// belong to the individual device, not to the array geometry.
	x.Position, y.Position = 0, 0
	x.Shift, y.Shift = 0, 0
	return x == y
}

type transition struct {
	old, next *array
	regions   []c.MDRegion
}

func (a *array) changing() bool {
	for _, s := range a.slots {
		if s.disk != nil && s.disk.Change != nil {
			return true
		}
	}
	return false
}

func (a *array) side(width int, layout uint32, chunk int64, shifted bool) (*array, int64, error) {
	if width < 1 || width > len(a.slots) || chunk < sector || chunk > 64<<20 || chunk&(chunk-1) != 0 || a.layout.Component%chunk != 0 {
		return nil, 0, c.ErrRange
	}
	if _, e := parityRow(a.layout.Level, layout, width, 0); e != nil {
		return nil, 0, e
	}
	b := &array{desc: a.desc, layout: a.layout, slots: slices.Clone(a.slots[:width])}
	b.layout.Layout, b.layout.Chunk = layout, chunk
	// A checkpoint proves which addressing rule to use. It does not
	// establish parity synchronization across an interrupted reshape.
	b.layout.Clean = false
	for i, s := range b.slots {
		if s.disk == nil {
			continue
		}
		if shifted {
			r := *s.disk
			r.Data.Offset += r.Change.Shift
			r.Data.Length = r.Component
			b.slots[i].disk = &r
		}
	}
	n, e := checkedSize(a.layout.Component, b.dataColumns())
	if e != nil {
		return nil, 0, e
	}
	b.desc.Read = c.Span{Length: n}
	return b, n, nil
}

func (a *array) dataColumns() int64 { return int64(len(a.slots) - (a.layout.Level - 4)) }

func (a *array) prepareTransition() (int64, []c.MDRegion, error) {
	var first *c.MDRecord
	var low, high int64
	for _, s := range a.slots {
		r := s.disk
		if r == nil {
			continue
		}
		if r.Change == nil || r.Role != "active" {
			return 0, nil, c.ErrGrant
		}
		if first == nil {
			first = r
			low = r.Change.Position
		} else if !sameChange(first, r) {
			return 0, nil, c.ErrGrant
		}
		low = min(low, r.Change.Position)
		high = max(high, r.Change.Position)
	}
	if first == nil || low < 0 {
		return 0, nil, c.ErrGrant
	}
	x := first.Change
	if x.Level != a.layout.Level || x.Level != 5 && x.Level != 6 {
		return 0, nil, c.ErrGrant
	}
	prev, n0, err := a.side(first.Count-x.Delta, first.Layout, first.Chunk, false)
	if err != nil {
		return 0, nil, err
	}
	next, n1, err := a.side(first.Count, x.Layout, x.Chunk, true)
	if err != nil {
		return 0, nil, err
	}
	if high > max(n0, n1) {
		return 0, nil, fmt.Errorf("%w: reshape checkpoint beyond both mappings", c.ErrRange)
	}
	// Only address space present on both sides is eligible for recovery.
	size := min(n0, n1)
	low, high = min(size, low), min(size, high)
	left, right := next, prev
	leftName, rightName := "new", "previous"
	if x.Backward {
		left, right = prev, next
		leftName, rightName = rightName, leftName
	}
	// A metadata update may leave a checkpoint inside a stripe. Round
	// inwards on each side to avoid combining partially migrated stripes.
	leftStripe := left.dataColumns() * left.layout.Chunk
	rightStripe := right.dataColumns() * right.layout.Chunk
	if low != size {
		low -= low % leftStripe
	}
	if r := high % rightStripe; r > 0 {
		high += min(size-high, rightStripe-r)
	}
	if low > 0 && high < size {
		for i := 0; i < min(len(left.slots), len(right.slots)); i++ {
			l, r := left.slots[i].disk, right.slots[i].disk
			if l == nil || r == nil {
				continue
			}
			if l.Data.Offset+low/left.dataColumns() > r.Data.Offset+high/right.dataColumns() {
				return 0, nil, fmt.Errorf("%w: overlapping old and new MD stripes in slot %d", c.ErrGrant, i)
			}
		}
	}
	t := &transition{old: prev, next: next}
	add := func(start, end int64, name string) {
		if end > start {
			t.regions = append(t.regions, c.MDRegion{Span: c.Span{Offset: start, Length: end - start}, Mapping: name})
		}
	}
	add(0, low, leftName)
	add(low, high, "uncertain")
	add(high, size, rightName)
	a.transition = t
	return size, slices.Clone(t.regions), nil
}

func (t *transition) read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	for _, reg := range t.regions {
		if err := ctx.Err(); err != nil {
			return err
		}
		start, end := max(w.Offset, reg.Offset), min(w.End(), reg.End())
		if start >= end {
			continue
		}
		span := c.Span{Offset: start, Length: end - start}
		var err error
		switch reg.Mapping {
		case "previous":
			err = t.old.Read(ctx, span, emit)
		case "new":
			err = t.next.Read(ctx, span, emit)
		case "uncertain":
			err = emit(content.Piece{Extent: c.Extent{Span: span, State: c.Missing, Reason: "uncertain MD reshape interval"}})
		default:
			return c.ErrCorrupt
		}
		if err != nil {
			return err
		}
	}
	return nil
}

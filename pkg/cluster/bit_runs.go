package cluster

import (
	"context"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// BitRun is a range of bit indices relative to a one-bit table. Set is
// meaningful only if Known. Neither value assigns allocation semantics.
type BitRun struct {
	First, Count int64
	Set, Known   bool
}

// WalkBits visits maximal equal runs in [first,first+count). Data and
// explicit zeroes are known; missing input remains unknown at byte
// granularity. No callback runs with the page locked. The budget counts
// emitted runs including unknowns, after merging across page boundaries.
// An error invalidates the traversal, including any prefix already sent.
// As with At, the underlying view must be immutable.
func (t *Table) WalkBits(ctx context.Context, first, count int64, budget int, visit func(BitRun) error) error {
	if t == nil || t.width != 1 || t.src == nil || !t.area.Valid() || t.order != LSB0 && t.order != MSB0 ||
		ctx == nil || visit == nil || first < 0 || count <= 0 || count > math.MaxInt64-first || budget < 1 {
		return f.ErrRange
	}
	end := first + count
	if (end-1)/8 >= t.area.Length {
		return f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	var pending BitRun
	flush := func() error {
		if pending.Count == 0 {
			return nil
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if budget == 0 {
			return f.ErrBudget
		}
		budget--
		if e := visit(pending); e != nil {
			return e
		}
		return ctx.Err()
	}
	push := func(at, n int64, set, known bool) error {
		// Only the initial byte may include a prefix before first.
		if at < first {
			skip := first - at
			if n <= skip {
				return nil
			}
			at = first
			n -= skip
		}
		if pending.Count != 0 && pending.Set == set && pending.Known == known {
			pending.Count += n
			return nil
		}
		if e := flush(); e != nil {
			return e
		}
		if budget == 0 {
			return f.ErrBudget
		}
		pending = BitRun{First: at, Count: n, Set: set, Known: known}
		return nil
	}
	var data [pageBytes]byte
	var valid [pageBytes]bool
	limit := t.area.Offset + (end-1)/8 + 1
	for off := t.area.Offset + first/8; off < limit; {
		if e := ctx.Err(); e != nil {
			return e
		}
		n, e := t.snapshotBits(ctx, off, limit, &data, &valid)
		if e != nil {
			return e
		}
		for i := int64(0); i < n; {
			j := i + 1
			for j < n && valid[i] == valid[j] {
				j++
			}
			base := (off - t.area.Offset + i) * 8
			size := min((j-i)*8, end-base)
			if !valid[i] {
				if e := push(base, size, false, false); e != nil {
					return e
				}
			} else {
				// Decode complete words in table order. The final subword uses
				// the same byte-level ordering without reading padding.
				visitWord := func(pos, k int64, set bool) error { return push(base+pos, k, set, true) }
				full := size / 64
				if full > 0 {
					m := Bitmap{WordBytes: 8, BigEndian: t.order == MSB0, Order: t.order}
					if e := m.Walk(ctx, data[i:i+8*full], 64*full, int(64*full), visitWord); e != nil {
						return e
					}
				}
				if rest := size - 64*full; rest > 0 {
					base += 64 * full
					m := Bitmap{WordBytes: 1, Order: t.order}
					if e := m.Walk(ctx, data[i+8*full:j], rest, int(rest), visitWord); e != nil {
						return e
					}
				}
			}
			i = j
		}
		off += n
	}
	return flush()
}

// A snapshot avoids holding the table mutex during traversal, including
// if the visitor itself looks up a field on another page of this table.
func (t *Table) snapshotBits(ctx context.Context, off, end int64, data *[pageBytes]byte, valid *[pageBytes]bool) (int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	if off < t.page.Offset || off >= t.page.End() {
		if e := t.load(ctx, off); e != nil {
			return 0, e
		}
	}
	start := off - t.page.Offset
	n := min(t.page.End(), end) - off
	copy(data[:n], t.data[start:start+n])
	copy(valid[:n], t.valid[start:start+n])
	return n, nil
}

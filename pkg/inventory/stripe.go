package inventory

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Stripe describes round-robin units across a set of fixed-size objects.
// After every member of a set is full the next set begins. Native naming,
// pool selection, final sizes and snapshot-specific exceptions are supplied
// by the filesystem. There is no modulo placement onto physical devices.
type Stripe struct {
	Width, Unit, ObjectSize int64
}

func (s Stripe) Parts(ctx context.Context, w f.Span, key func(index uint64) (Key, error)) ([]Part, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if !w.Valid() || s.Width <= 0 || s.Unit <= 0 || s.ObjectSize <= 0 || s.ObjectSize%s.Unit != 0 || key == nil {
		return nil, f.ErrRange
	}
	if (w.End()-1)/s.Unit-w.Offset/s.Unit >= 65536 {
		return nil, f.ErrBudget
	}
	height := s.ObjectSize / s.Unit
	var out []Part
	known := map[int64]Key{}
	for cursor := w.Offset; cursor < w.End(); {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		n, inside := cursor/s.Unit, cursor%s.Unit
		row, lane := n/s.Width, n%s.Width
		// Both the set base and index are bounded by n, even when width
		// times object size could not be represented as an int64.
		index := (row/height)*s.Width + lane
		k, ok := known[index]
		if !ok {
			var e error
			k, e = key(uint64(index))
			if e != nil {
				return nil, e
			}
			if !valid(k) {
				return nil, f.ErrRange
			}
			known[index] = k
		}
		length := min(w.End()-cursor, s.Unit-inside)
		out = append(out, Part{Span: f.Span{Offset: cursor, Length: length}, Key: k, ObjectOffset: (row%height)*s.Unit + inside})
		cursor += length
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return out, nil
}

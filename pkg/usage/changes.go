package usage

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// DiffFree compares two complete free-space maps of the same range, oldest
// first. The caller must first authenticate their geometry and transaction
// order. Release and claim are allocation evidence, not payload checks.
func DiffFree(ctx context.Context, bound f.Span, before, after []f.Span, emit func(f.Span, Kind) error) error {
	if !bound.Valid() || emit == nil {
		return f.ErrRange
	}
	if len(before) > 1<<20 || len(after) > 1<<20 {
		return f.ErrBudget
	}
	for _, ranges := range [][]f.Span{before, after} {
		end := bound.Offset
		for _, w := range ranges {
			if e := ctx.Err(); e != nil {
				return e
			}
			if !bound.Contains(w) || w.Offset < end {
				return f.ErrCorrupt
			}
			end = w.End()
		}
	}
	edge := func(at int64, list *[]f.Span) (bool, int64) {
		for len(*list) > 0 && (*list)[0].End() <= at {
			*list = (*list)[1:]
		}
		if len(*list) == 0 {
			return false, bound.End()
		}
		if w := (*list)[0]; w.Offset <= at {
			return true, w.End()
		} else {
			return false, w.Offset
		}
	}
	var prev Kind
	var first int64
	flush := func(end int64) error {
		if prev == "" {
			return nil
		}
		return emit(f.Span{Offset: first, Length: end - first}, prev)
	}
	for at := bound.Offset; at < bound.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		a, nextA := edge(at, &before)
		b, nextB := edge(at, &after)
		var k Kind
		if a && !b {
			k = Claimed
		} else if !a && b {
			k = Released
		}
		if k != prev {
			if e := flush(at); e != nil {
				return e
			}
			prev, first = k, at
		}
		at = min(nextA, nextB)
	}
	return flush(bound.End())
}

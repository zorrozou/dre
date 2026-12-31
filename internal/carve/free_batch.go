package carve

import (
	c "github.com/zorrozou/dre/internal/contracts"
	u "github.com/zorrozou/dre/pkg/usage"
)

// FreeBatchEnd coalesces only complete search batches with no eligible
// starts. The first batch that can own a marker keeps both of its old
// boundaries. The final partial batch may join an entirely excluded tail.
// Calling ExtendFree even for a skipped run keeps driver and gap checks.
func FreeBatchEnd(x *u.FreeRanges, bound c.Span, at, width int64) (int64, error) {
	if x == nil || !bound.Valid() || at < bound.Offset || at >= bound.End() || width <= 0 || x.Stats().Span != (c.Span{Length: bound.Length}) {
		return 0, c.ErrRange
	}
	pos := at - bound.Offset
	first, err := x.Next(pos)
	if err != nil {
		return 0, err
	}
	if first == bound.Length {
		return bound.End(), nil
	}
	// Compute the relative distance first. Even a view ending at MaxInt64
	// cannot overflow when rounding down to its original search grid.
	skip := (first - pos) / width * width
	if skip > 0 {
		return at + skip, nil
	}
	return at + min(width, bound.End()-at), nil
}

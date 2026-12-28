package catalog

import (
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"math"
)

// FragmentRanges yields only readable file-relative ranges after any
// per-candidate ceiling. Logical offsets survive a missing leading span
// and a nested fragment. Only text coalesces adjacent source pieces.
func FragmentRanges(x *c.Candidate, base int64) ([]c.Span, error) {
	var spans []c.Span
	if base < 0 || x.Region.Length < 0 || base > math.MaxInt64-x.Region.Length {
		return nil, c.ErrRange
	}
	text := x.File == nil && x.Driver == "text"
	for _, e := range x.Content {
		if !(c.Span{Length: x.Region.Length}).Contains(e.Span) {
			return nil, c.ErrRange
		}
		if e.State != c.Data && !(e.State == c.Zero && x.File != nil) && !content.Reconstructed(e) && !(x.File != nil && content.Decoded(e)) {
			continue
		}
		if cap := x.PrefixLimit; cap != nil {
			if e.Offset >= cap.Bytes {
				continue
			}
			e.Length = min(e.Length, cap.Bytes-e.Offset)
		}
		span := c.Span{Offset: base + e.Offset, Length: e.Length}
		if n := len(spans); text && n > 0 && spans[n-1].End() == span.Offset {
			spans[n-1].Length += span.Length
			continue
		}
		spans = append(spans, span)
	}
	return spans, nil
}

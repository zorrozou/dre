package job

import (
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// A candidate's output intervals and their underlying evidence are each
// ordered. Visit them in one pass. In particular a missing range must
// never be priced as a free hole, even on a resumed job.
type payloadCursor struct {
	spans []c.Extent
}

func newPayloadCursor(x *c.Candidate) (payloadCursor, error) {
	var pos int64
	for _, e := range x.Content {
		if !e.Span.Valid() || e.Offset != pos || e.End() > x.Region.Length {
			return payloadCursor{}, c.ErrCorrupt
		}
		pos = e.End()
	}
	if pos != x.Region.Length {
		return payloadCursor{}, c.ErrCorrupt
	}
	return payloadCursor{x.Content}, nil
}

// prefix returns total charged data, accepted logical length, and charged
// data within the prefix. A zero run may extend that prefix after the data
// budget is exhausted, but never beyond the next chargeable byte.
func (p *payloadCursor) prefix(v c.Span, logical, data int64) (int64, int64, int64, error) {
	if logical < 0 || data < 0 || v.Length < 0 || v.Offset < 0 || v.Length != 0 && !v.Valid() {
		return 0, 0, 0, c.ErrRange
	}
	var total, accepted, charged int64
	for at := v.Offset; at < v.End(); {
		for len(p.spans) > 0 && p.spans[0].End() <= at {
			p.spans = p.spans[1:]
		}
		if len(p.spans) == 0 || p.spans[0].Offset > at {
			return 0, 0, 0, c.ErrCorrupt
		}
		e := p.spans[0]
		n := min(e.End(), v.End()) - at
		zero := e.State == c.Zero
		if !zero {
			if e.State != c.Data && !content.Reconstructed(e) && !content.Decoded(e) {
				return 0, 0, 0, c.ErrCorrupt
			}
			total += n
		}
		if at == v.Offset+accepted {
			take := min(n, logical-accepted)
			if !zero {
				take = min(take, data-charged)
				charged += take
			}
			accepted += take
		}
		at += n
	}
	return total, accepted, charged, nil
}

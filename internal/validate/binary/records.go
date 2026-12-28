package binary

import (
	"context"
	"errors"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// Record-based archives repeat the signature on every member. Suppress
// only header positions reached by a valid traversal, never all signatures
// in the enclosing interval. Payloads may themselves contain archives.
type recordSet map[int64]bool

func (o recordSet) claim(at int64) {
	if _, ok := o[at]; ok {
		o[at] = true
	}
}

type archiveCheck func(context.Context, content.View, int64, c.Request, recordSet) ([]validate.Match, error)

// Bind one traversal to the exact view and authorization. On a restart,
// replay the preceding headers of this driver once. Markers are ordered,
// so a header already claimed by an earlier record cannot start a suffix.
func prepareRecords(ctx context.Context, v content.View, starts []int64, q c.Request, check archiveCheck) (validate.Prepared, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if v == nil || q.MaxRecord < 1 {
		return nil, c.ErrRange
	}
	// A forged chain containing non-signature records cannot grow this map.
	owned := make(recordSet, len(starts))
	for i, at := range starts {
		if i&1023 == 0 {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
		}
		if i > 0 && at <= starts[i-1] {
			return nil, c.ErrCorrupt
		}
		owned[at] = false
	}
	index := 0
	return func(ctx context.Context, off int64) ([]validate.Match, error) {
		for index < len(starts) && starts[index] <= off {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			at := starts[index]
			index++
			var result []validate.Match
			if !owned[at] {
				var e error
				result, e = check(ctx, v, at, q, owned)
				if e != nil {
					return nil, e
				}
			}
			if at == off {
				return result, nil
			}
		}
		return nil, c.ErrCorrupt
	}, nil
}

func (s scope) interrupted(prefix, seen int64, result, why string) ([]validate.Match, error) {
	if prefix > 0 {
		return s.result(prefix, "prefix", why+"; only preceding complete record spans, archive ending unknown")
	}
	if seen <= s.anchor || seen > s.limit {
		return nil, nil
	}
	return s.result(seen, result, why)
}

var errUnavailable = errors.New("unavailable archive metadata")

package history

import f "github.com/zorrozou/dre/pkg/fsdriver"

// Ring is an immutable cursor for a contiguous suffix of an on-disk log.
// Units may be bytes or fixed-size records. They must be the same in every
// call. The driver validates commit markers, identity and ordering separately.
type Ring struct {
	first, limit, head, left uint64
}

// NewRing starts immediately before head in the half-open circular range
// [first,limit). A journal may reserve a prefix for labels or superblocks.
func NewRing(first, limit, head uint64) (Ring, error) {
	if first >= limit || head < first || head >= limit {
		return Ring{}, f.ErrRange
	}
	return Ring{first: first, limit: limit, head: head, left: limit - first}, nil
}

// Head returns the exclusive end required of the next older transaction.
func (r Ring) Head() uint64      { return r.head }
func (r Ring) Remaining() uint64 { return r.left }

// Prepend consumes one physically adjacent record. A rejected record does
// not advance the cursor. No sequence can use the same physical slot twice.
func (r Ring) Prepend(start, units uint64) (Ring, error) {
	if start < r.first || start >= r.limit || units == 0 {
		return r, f.ErrRange
	}
	if units > r.left {
		return r, f.ErrCorrupt
	}
	end := r.first
	if units < r.limit-start {
		end = start + units
	} else {
		end += units - (r.limit - start)
	}
	if end != r.head {
		return r, f.ErrCorrupt
	}
	r.left -= units
	r.head = start
	return r, nil
}

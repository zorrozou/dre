// Package validate describes a proposed exclusive end with its supporting evidence.
package validate

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Prepared evaluates one start using an index built for a single view,
// grant and validation pass. The index never crosses process restarts.
type Prepared func(context.Context, int64) ([]Match, error)

// Back allows a trailing record to identify an earlier start. It is
// relative to the scanner's candidate origin, not to the source volume.
// Anchor is relative to the resulting file and remains valid for both
// embedded and fixed-offset signatures.
type Match struct {
	Header c.FormatHeader
	// Revision is nonzero only for explicitly linked, complete prefixes in
	// a single chronological chain, starting at one. Ambiguous matches use zero.
	Revision int
	Back     int64
	Anchor   int64
	End      int64
	Codec    string
	Result   string
	Reason   string
}

// Alternatives preserves the conservative multi-ending rule unless the
// format has established an ordered revision chain with a common start.
func Alternatives(hits []Match) bool {
	if len(hits) < 2 {
		return false
	}
	for i, h := range hits {
		if h.Revision != i+1 || h.Back != hits[0].Back || h.End <= 0 || i > 0 && h.End <= hits[i-1].End || h.Result != "structured" && h.Result != "passed" {
			return true
		}
	}
	return false
}

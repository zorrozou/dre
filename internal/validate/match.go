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
	// MemberEnd is the exclusive end of a separately validated first
	// member of an explicitly indexed file with the same start.
	MemberEnd int64
	Back      int64
	Anchor    int64
	End       int64
	Codec     string
	Result    string
	Reason    string
}

// Alternatives preserves the conservative multi-ending rule unless the
// format establishes a revision chain or a separate indexed envelope.
func Alternatives(hits []Match) bool {
	if len(hits) < 2 {
		return false
	}
	if len(hits) == 2 && hits[1].MemberEnd != 0 {
		a, b := hits[0], hits[1]
		return a.Revision != 0 || b.Revision != 0 || a.Back != 0 || b.Back != 0 || a.Anchor != 0 || b.Anchor != 0 ||
			a.MemberEnd != 0 || a.End <= 0 || a.End != b.MemberEnd || a.End >= b.End || !a.Bounded() || !b.Bounded()
	}
	for i, h := range hits {
		if h.MemberEnd != 0 || h.Revision != i+1 || h.Back != hits[0].Back || h.End <= 0 || i > 0 && h.End <= hits[i-1].End || h.Result != "structured" && h.Result != "passed" {
			return true
		}
	}
	return false
}

// Region converts a driver marker into the bounded interval it describes.
// A trailing directory may identify a start before the marker.
func (m Match) Region(w c.Span, start, maximum int64) (c.Span, error) {
	if !w.Valid() || start < w.Offset || start >= w.End() || m.Back < 0 || m.Back > start-w.Offset || m.End <= start || m.End > w.End() {
		return c.Span{}, c.ErrRange
	}
	start -= m.Back
	if m.Anchor < m.Back || m.Anchor >= m.End-start || maximum > 0 && m.End-start > maximum {
		return c.Span{}, c.ErrRange
	}
	return c.Span{Offset: start, Length: m.End - start}, nil
}

func (m Match) Bounded() bool { return m.Result == "passed" || m.Result == "structured" }

// Grade keeps logical-stream observations and raw carving on the same
// evidence scale. A passing checksum can still exclude an unreadable field.
func (m Match) Grade(length, readable int64, alternative bool) string {
	switch {
	case alternative:
		return "ambiguous"
	case m.Bounded() && readable == length:
		if m.Result == "structured" {
			return "structured"
		}
		return "verified"
	// Known complete records may precede a lost archive terminator.
	// Only their bounded prefix is available, even without internal gaps.
	case m.Result == "prefix" && readable > 0:
		return "partial"
	case m.Result == "failed":
		return "invalid"
	case (m.Result == "unknown" || m.Bounded()) && readable > 0 && readable < length:
		return "partial"
	default:
		return "unverified"
	}
}

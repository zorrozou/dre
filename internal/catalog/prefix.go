package catalog

import (
	"fmt"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Apply the output ceiling only after checking the original boundary. It
// must never turn an unbounded or ambiguous record into a usable fragment.
func prefixLimit(f *c.CarveFilter, x *c.Candidate) error {
	n := f.PrefixFor(x.Region.Length)
	if n == 0 {
		return nil
	}
	x.PrefixLimit = &c.PrefixLimit{Bytes: n, OriginalGrade: x.Grade}
	_, count, err := PrefixCoverage(x)
	if err != nil {
		return err
	}
	x.PrefixLimit.Eligible = count
	x.Evidence = append(x.Evidence, c.Finding{Check: "output-limit", Result: "limited", Reason: fmt.Sprintf("output restricted to first %d of %d proposed bytes; missing ranges consume logical space", n, x.Region.Length)})
	if x.Grade == "verified" || x.Grade == "structured" {
		x.Grade = "partial"
	}
	return nil
}

// PrefixCoverage returns only observed spans usable for carved fragments.
// Keep logical holes in place, rather than packing later bytes into them.
func PrefixCoverage(x *c.Candidate) ([]c.Span, int64, error) {
	p := x.PrefixLimit
	if p == nil || p.Bytes <= 0 || p.Bytes >= x.Region.Length {
		return nil, 0, c.ErrCorrupt
	}
	var ranges []c.Span
	var next, available int64
	for _, e := range x.Content {
		if e.Offset != next || !e.Span.Valid() || e.End() > x.Region.Length {
			return nil, 0, c.ErrCorrupt
		}
		next = e.End()
		if e.Offset >= p.Bytes || e.State != c.Data && !content.Reconstructed(e) {
			continue
		}
		span := c.Span{Offset: e.Offset, Length: min(e.Length, p.Bytes-e.Offset)}
		available += span.Length
		if n := len(ranges); n > 0 && ranges[n-1].End() == span.Offset {
			ranges[n-1].Length += span.Length
		} else {
			ranges = append(ranges, span)
		}
	}
	if next != x.Region.Length || available > x.Readable {
		return nil, 0, c.ErrCorrupt
	}
	return ranges, available, nil
}

func ValidPrefix(f *c.CarveFilter, x *c.Candidate) bool {
	if !f.ValidPrefix(x) {
		return false
	}
	if x.PrefixLimit == nil {
		return true
	}
	_, n, e := PrefixCoverage(x)
	return e == nil && n == x.PrefixLimit.Eligible
}

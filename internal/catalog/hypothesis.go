package catalog

import (
	"encoding/hex"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// HasAssumedZero scans the source runs independently of any grade in a stored
// candidate. A forged grade cannot move an assumed interval onto the normal
// complete-file or fragment path.
func HasAssumedZero(obj c.Object) bool {
	for _, r := range obj.Runs {
		if r.State == c.AssumedZero {
			return true
		}
	}
	return false
}

func acceptsGap(q c.Request, obj c.Object) bool {
	return q.ZeroHypotheses() && obj.Status == f.Historical && obj.Unresolved == "" && obj.Fragment == nil && len(obj.Links) == 0 && obj.Size > 0
}

// ValidHypothesis checks that the recorded holes, the file map, the digest
// of the rendering and the authorized policy agree. It does not turn any
// of the proposed bytes into readable source bytes.
func ValidHypothesis(q c.Request, x c.Candidate) bool {
	if x.File == nil || !acceptsGap(q, *x.File) || x.Grade != "hypothesis" || x.Region.Offset != 0 ||
		x.Region.Length != x.File.Size || x.AssumedZero <= 0 || x.AssumedZero >= x.File.Size || x.Readable != x.File.Size-x.AssumedZero ||
		x.AssumedZero > q.PriorChain.MaxGapBytes || x.CheckedSHA256 != "" && x.CheckedSHA256 != x.HypothesisSHA256 {
		return false
	}
	if b, err := hex.DecodeString(x.HypothesisSHA256); err != nil || len(b) != 32 || hex.EncodeToString(b) != x.HypothesisSHA256 {
		return false
	}
	var declared, reported []c.Span
	at := int64(0)
	add := func(a []c.Span, s c.Span) []c.Span {
		if len(a) > 0 && a[len(a)-1].End() == s.Offset {
			a[len(a)-1].Length += s.Length
			return a
		}
		return append(a, s)
	}
	for _, r := range x.File.Runs {
		if !x.Region.Contains(r.Span) || r.Offset != at {
			return false
		}
		if r.State == c.AssumedZero {
			if r.Member != "" || r.Unit != nil || r.Physical != 0 || r.Reason == "" || r.Offset == 0 || r.End() == x.File.Size {
				return false
			}
			declared = add(declared, r.Span)
		}
		at = r.End()
	}
	if at != x.File.Size || len(declared) > q.PriorChain.MaxGaps {
		return false
	}
	at = 0
	n := int64(0)
	for _, p := range x.Content {
		if !x.Region.Contains(p.Span) || p.Offset != at {
			return false
		}
		if p.State == c.AssumedZero {
			if p.Physical != 0 || p.SourceID != "" || p.Mapping != nil || p.Decoding != nil || p.Derivation != nil || p.Reason == "" {
				return false
			}
			reported = add(reported, p.Span)
			n += p.Length
		} else if p.State != c.Zero && p.State != c.Data && !content.Reconstructed(p) && !content.Decoded(p) {
			return false
		}
		at = p.End()
	}
	return n == x.AssumedZero && at == x.File.Size && slices.Equal(declared, reported)
}

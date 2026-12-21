package catalog

import (
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
)

type origin struct {
	view, source  string
	first, length int64
}
type group struct {
	file, format   int // index+1
	files, formats int
}

// A digest alone cannot identify the source copy or its address.
// Encoded spans, mirror alternatives and shared versions need independent
// provenance and are intentionally outside this rule.
func exactOrigin(x *c.Candidate) (origin, bool) {
	if x.ID == "" || x.ViewID == "" || x.Readable <= 0 || x.Readable != x.Region.Length || len(x.Content) != 1 {
		return origin{}, false
	}
	e := x.Content[0]
	if e.State != c.Data || e.SourceID == "" || e.Offset != 0 || e.Length != x.Readable || !(c.Span{Offset: e.Physical, Length: e.Length}).Valid() {
		return origin{}, false
	}
	if x.File != nil {
		if x.File.Size != x.Readable || x.Grade != "mapped" || x.File.Unresolved != "" || x.Region.Offset != 0 {
			return origin{}, false
		}
	} else if (x.Grade != "verified" && x.Grade != "invalid") || x.Region.Offset != e.Physical {
		return origin{}, false
	}
	return origin{x.ViewID, e.SourceID, e.Physical, e.Length}, true
}

// Correlate links one conclusive format result to one mapped object only when
// the view, physical origin, range and length agree. Recompute and compare
// before every publication, including resumes. Candidate order stays stable.
func Correlate(r *c.Report, verify bool) error {
	groups := make(map[origin]group)
	for i := range r.Candidates {
		x := &r.Candidates[i]
		key, ok := exactOrigin(x)
		if !ok {
			continue
		}
		g := groups[key]
		if x.File == nil {
			g.formats++
			g.format = i + 1
		} else {
			g.files++
			g.file = i + 1
		}
		groups[key] = g
	}
	pairs, dedup, conflicts, avoided := 0, 0, 0, int64(0)
	for i := range r.Candidates {
		x := &r.Candidates[i]
		var want *c.Correlation
		key, ok := exactOrigin(x)
		if g := groups[key]; ok && g.formats == 1 && g.files == 1 {
			file, format := &r.Candidates[g.file-1], &r.Candidates[g.format-1]
			if file.ID == format.ID {
				return c.ErrCorrupt
			}
			want = &c.Correlation{Check: "format validation of the same source bytes", Result: "passed", Format: format.Driver, OtherID: format.ID}
			if format.Grade == "invalid" {
				want.Result = "failed"
				if x.File != nil {
					conflicts++
				}
			}
			if x.File == nil {
				want.OtherID = file.ID
			} else {
				pairs++
			}
			if want.Result == "passed" && file.Disposition == "mapped" && format.Disposition == "complete" {
				want.DeliverVia = file.ID
				if x.File == nil {
					if x.Readable > math.MaxInt64-avoided {
						return c.ErrRange
					}
					dedup++
					avoided += x.Readable
				}
			}
		}
		if verify {
			have := x.Correlation
			if (want == nil) != (have == nil) || want != nil && *want != *have {
				return c.ErrCorrupt
			}
		} else {
			x.Correlation = want
		}
	}
	if verify {
		if r.Summary.Conflicts != conflicts || r.Summary.Correlated != pairs || r.Summary.Coalesced != dedup || r.Summary.AvoidedBytes != avoided {
			return c.ErrCorrupt
		}
	} else {
		r.Summary.Conflicts = conflicts
		r.Summary.Correlated = pairs
		r.Summary.Coalesced = dedup
		r.Summary.AvoidedBytes = avoided
	}
	return nil
}

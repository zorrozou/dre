package engine

import (
	"slices"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

// Count candidate matches, but report missing targets by distinct digest.
// A match never authorizes a partial piece, an unchecked object or a second
// copy from the wrong directory. Verify the saved decisions again on resume.
func checkDigests(q c.Request, r *c.Report, verify bool) error {
	checked, matched := 0, 0
	seen := map[string]bool{}
	for _, a := range r.Candidates {
		if a.CheckedSHA256 == "" {
			if len(q.MatchSHA256) > 0 && a.Disposition != "withheld" {
				return c.ErrGrant
			}
			continue
		}
		hypothetical := a.File != nil && catalog.HasAssumedZero(*a.File)
		if len(q.MatchSHA256) == 0 || !job.ValidID(a.CheckedSHA256) || !hypothetical && a.Readable != a.Region.Length {
			return c.ErrCorrupt
		}
		want := "complete"
		if hypothetical {
			if !catalog.ValidHypothesis(q, a) {
				return c.ErrCorrupt
			}
			want = "hypothesis"
		} else if a.File != nil {
			if a.Grade != "mapped" || a.File.Fragment != nil || a.File.RequirePartial || a.File.Unresolved != "" {
				return c.ErrCorrupt
			}
			want = "mapped"
		} else if !a.CarvedWhole() {
			return c.ErrCorrupt
		}
		checked++
		if _, ok := slices.BinarySearch(q.MatchSHA256, a.CheckedSHA256); ok && (a.CarveSpace == nil || a.CarveSpace.State == "free") {
			// A digest on another candidate cannot satisfy this selection.
			if q.Selects(a) {
				seen[a.CheckedSHA256] = true
				matched++
			}
		} else {
			want = "withheld"
		}
		if a.Disposition != want {
			return c.ErrGrant
		}
	}
	var missing []string
	for _, h := range q.MatchSHA256 {
		if !seen[h] {
			missing = append(missing, h)
		}
	}
	s := &r.Summary
	if verify {
		if checked != s.DigestChecks || matched != s.DigestMatches || !slices.Equal(missing, s.UnmatchedSHA256) {
			return c.ErrCorrupt
		}
	} else {
		s.DigestChecks = checked
		s.DigestMatches = matched
		s.UnmatchedSHA256 = missing
	}
	return nil
}

package engine

import (
	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"math"
)

// Check conditional candidates and counters even when digest selection is
// disabled. Reusable indexes discard the summary when they are sealed.
func verifyHypotheses(q c.Request, r *c.Report) error {
	targets := map[string]*c.Candidate{}
	for i := range r.Candidates {
		item := &r.Candidates[i]
		if item.AssumedZero == 0 && item.HypothesisSHA256 == "" && item.Grade != "hypothesis" && item.Disposition != "hypothesis" && (item.File == nil || !catalog.HasAssumedZero(*item.File)) {
			continue
		}
		if !catalog.ValidHypothesis(q, *item) || item.Disposition != "withheld" && item.Disposition != "hypothesis" || targets[item.ID] != nil {
			return c.ErrCorrupt
		}
		targets[item.ID] = item
	}
	count := 0
	var total int64
	for _, a := range r.Receipts {
		item := targets[a.CandidateID]
		if item == nil && a.AssumedZero == 0 {
			continue
		}
		if item == nil || item.Disposition != "hypothesis" || item.AssumedZero != a.AssumedZero || a.Logical != item.Region ||
			a.File != item.ID+".hypothesis.bin" || a.SHA256 != item.HypothesisSHA256 || total > math.MaxInt64-a.AssumedZero {
			return c.ErrCorrupt
		}
		count++
		total += a.AssumedZero
		delete(targets, a.CandidateID)
	}
	if r.Summary.Hypotheses != count || r.Summary.AssumedZero != total {
		return c.ErrCorrupt
	}
	return nil
}

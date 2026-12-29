package catalog

import (
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
)

// CheckIndexedIDs requires each requested ID once, both in the sealed
// producer and in the fresh enumeration. No old path or mapping is reused.
func CheckIndexedIDs(q c.Request, candidates []c.Candidate) error {
	found := make([]bool, len(q.CandidateIDs))
	n := 0
	for i := range candidates {
		x := &candidates[i]
		slot, ok := slices.BinarySearch(q.CandidateIDs, x.ID)
		if !ok {
			continue
		}
		if found[slot] || !q.Selects(*x) || x.File != nil && (x.ID != FileID(x.Driver, x.File.Key) || x.StorageVersion != x.File.Key.StorageVersion) {
			return c.ErrCorrupt
		}
		found[slot] = true
		n++
	}
	if n != len(found) {
		return c.ErrIdentity
	}
	return nil
}

// IndexedDelivery records or verifies the final delivery filter. Candidate
// grades and decisions still describe the full, independently checked set.
// In particular a coalesced or nested item cannot name a substitute output.
func IndexedDelivery(p c.PlanSpec, r *c.Report, verify bool) error {
	q := p.Request
	if !p.IndexedSelection() || !strings.Contains(p.Algorithm, c.IndexedSelectionVersion) || r.Summary.ReusedIndex != q.FromIndex ||
		len(r.Summary.AmbiguousObjects) != 0 || len(r.Summary.Unmatched) != 0 {
		return c.ErrCorrupt
	}
	if err := CheckIndexedIDs(q, r.Candidates); err != nil {
		return err
	}
	excluded := len(r.Candidates) - len(q.CandidateIDs)
	for i := range r.Candidates {
		x := &r.Candidates[i]
		_, hit := slices.BinarySearch(q.CandidateIDs, x.ID)
		if verify {
			if x.SelectionExcluded == hit || !hit && x.Stream != nil {
				return c.ErrCorrupt
			}
		} else {
			x.SelectionExcluded = !hit
		}
	}
	if verify {
		if r.Summary.SelectionExcluded != excluded {
			return c.ErrCorrupt
		}
	} else {
		r.Summary.SelectionExcluded = excluded
	}
	return nil
}

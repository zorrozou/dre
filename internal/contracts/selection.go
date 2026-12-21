package contracts

import "slices"

// FastListing skips full input fingerprints except explicitly requested member checks.
func (q Request) FastListing() bool { return q.ListOnly && !q.SaveIndex }

func (q Request) Selecting() bool { return len(q.ObjectIDs)+len(q.CandidateIDs) > 0 }

// Selects operates on a normalized request. It never overrides a grant.
func (q Request) Selects(x Candidate) bool {
	if !q.Selecting() {
		return true
	}
	if x.File == nil {
		return false
	}
	if len(q.ObjectIDs) > 0 {
		_, ok := slices.BinarySearch(q.ObjectIDs, x.File.Key.Object)
		return ok && len(q.CandidateIDs) == 0
	}
	_, ok := slices.BinarySearch(q.CandidateIDs, x.ID)
	return ok
}

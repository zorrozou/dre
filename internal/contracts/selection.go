package contracts

import "slices"

// ExpectedFile restricts a targeted method to one complete incarnation.
// Object and Generation use the driver's canonical, case-sensitive spelling.
type ExpectedFile struct {
	Object     string `json:"object"`
	Generation string `json:"generation"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
}

// Matches never grants access to another stream or a partial representation.
func (t ExpectedFile) Matches(o Object) bool {
	return (o.Status == "deleted" || o.Status == "historical") && o.RequireDigest && !o.RequirePartial && o.Fragment == nil &&
		o.Size == t.Size && o.Key.Object == t.Object && o.Key.Generation == t.Generation && o.Key.Stream == ""
}

// FastListing skips full input fingerprints except explicitly requested member checks.
func (q Request) FastListing() bool { return q.ListOnly && !q.SaveIndex }

func (q Request) Selecting() bool { return len(q.ObjectIDs)+len(q.CandidateIDs) > 0 }

// Selects operates on a normalized request. It never overrides a grant.
func (q Request) Selects(x Candidate) bool {
	if t := q.ExpectedFile; t != nil && (x.File == nil || !t.Matches(*x.File)) {
		return false
	}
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

// Warnings are evidence only. They never grant delivery or verify bytes.
const (
	NTFSMappingShared     = "shared"
	NTFSMappingIncomplete = "incomplete"
)

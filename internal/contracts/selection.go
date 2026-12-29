package contracts

import (
	"fmt"
	"slices"
)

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
	if len(q.ObjectIDs) > 0 {
		if x.File == nil {
			return false
		}
		_, ok := slices.BinarySearch(q.ObjectIDs, x.File.Key.Object)
		return ok && len(q.CandidateIDs) == 0
	}
	_, ok := slices.BinarySearch(q.CandidateIDs, x.ID)
	return ok && (x.File != nil || q.FromIndex != "" && x.ValidCarveID())
}

// HasExclusions also detects inconsistent counters in ordinary jobs.
func (r *Report) HasExclusions() bool {
	if r.Summary.SelectionExcluded != 0 {
		return true
	}
	for i := range r.Candidates {
		if r.Candidates[i].SelectionExcluded {
			return true
		}
	}
	return false
}

// IndexedSelection keeps the entire inventory for ownership, conflicts,
// nesting and duplicate mappings. Only an exact reviewed ID can be delivered.
func (p PlanSpec) IndexedSelection() bool {
	q := &p.Request
	return p.HasCarvers() && q.FromIndex != "" && !q.SaveIndex && !q.ListOnly && len(q.ObjectIDs) == 0 && len(q.CandidateIDs) != 0
}

const IndexedSelectionVersion = "+index-selection/1"

// CarveID uses absolute, half-open offsets in the approved logical view.
func CarveID(driver string, region Span, version string) string {
	id := fmt.Sprintf("%s-%016x-%016x", driver, region.Offset, region.End())
	if version != "" {
		id += "-" + version
	}
	return id
}

func (x *Candidate) ValidCarveID() bool {
	return x.File == nil && x.Region.Valid() && x.Driver != "" && x.ID == CarveID(x.Driver, x.Region, x.StorageVersion)
}

// Warnings are evidence only. They never grant delivery or verify bytes.
const (
	NTFSMappingShared     = "shared"
	NTFSMappingIncomplete = "incomplete"
)

// Package usage records allocation observations independently of the bytes
// they describe. It never infers historical ownership from current free space.
package usage

import (
	"context"
	"sort"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Kind = c.AllocationKind

const (
	Free     Kind = "free"
	Used     Kind = "used"
	Shared   Kind = "shared"
	Reserved Kind = "reserved"
	Unknown  Kind = "unknown"
	Conflict Kind = "conflict"
	// Historical observations. A claim need not imply that bytes changed.
	Written  Kind = "write"
	Claimed  Kind = "claim"
	Released Kind = "release"
	// HistoryGap records an unavailable source of past events without
	// casting doubt on an independently readable current allocation map.
	HistoryGap Kind = "history_unknown"
)

// Stamp is comparable only inside the same nonempty timeline. Drivers order
// their own committed events, including wraparound, before constructing it.
type Stamp = c.AllocationStamp
type Observation = c.AllocationObservation
type Decision struct {
	f.Span
	Allocation   Kind  `json:"allocation"`
	LaterWrite   bool  `json:"later_write,omitempty"`
	LaterClaim   bool  `json:"later_claim,omitempty"`
	LaterRelease bool  `json:"later_release,omitempty"`
	Unordered    bool  `json:"unordered,omitempty"`
	Unconfirmed  bool  `json:"unconfirmed,omitempty"`
	References   []int `json:"references,omitempty"`
}

// ExcludeDeleted can only restrict a driver's already validated mapping.
// False does not establish that the original data survived.
func (d Decision) ExcludeDeleted() bool {
	return d.LaterWrite || d.LaterClaim || d.Allocation == Used || d.Allocation == Shared || d.Allocation == Reserved || d.Allocation == Conflict
}

type Index struct {
	id, version string
	bound       f.Span
	items       []Observation
	maxEnd      []int64
}

func validStamp(s Stamp) bool {
	return f.ValidText(s.Timeline, 256) && (s.Timeline != "" || s.Order == 0)
}

func validObservation(r Observation) bool {
	if !r.Valid() || r.Source == "" || !f.ValidText(r.Source, 512) || !f.ValidText(r.Owner, 256) || !validStamp(r.At) {
		return false
	}
	switch r.Kind {
	case Free, Used, Reserved, Shared:
		return r.At == (Stamp{})
	case Unknown, HistoryGap:
		return !r.Confirmed && r.At == (Stamp{})
	case Claimed, Written, Released:
		return true
	}
	return false
}

// New snapshots the observations. The balanced interval index stores the
// maximum end per subtree so irrelevant regions can be skipped.
func New(view f.Descriptor, records []Observation) (*Index, error) {
	if view.ID == "" || view.Version == "" || !view.Read.Valid() {
		return nil, f.ErrRange
	}
	if len(records) > 1<<20 {
		return nil, f.ErrBudget
	}
	idx := &Index{id: view.ID, version: view.Version, bound: view.Read, items: append([]Observation(nil), records...), maxEnd: make([]int64, len(records))}
	for _, r := range idx.items {
		if !view.Read.Contains(r.Span) || r.Source == "" || !f.ValidText(r.Source, 512) || !f.ValidText(r.Owner, 256) || !validStamp(r.At) {
			return nil, f.ErrRange
		}
		if !validObservation(r) {
			return nil, f.ErrCorrupt
		}
	}
	sort.Slice(idx.items, func(i, j int) bool {
		a, b := idx.items[i], idx.items[j]
		if a.Offset != b.Offset {
			return a.Offset < b.Offset
		}
		if a.Length != b.Length {
			return a.Length < b.Length
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.At.Timeline != b.At.Timeline {
			return a.At.Timeline < b.At.Timeline
		}
		if a.At.Order != b.At.Order {
			return a.At.Order < b.At.Order
		}
		if a.Owner != b.Owner {
			return a.Owner < b.Owner
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.Confirmed && !b.Confirmed
	})
	var build func(int, int) int64
	build = func(lo, hi int) int64 {
		if lo == hi {
			return 0
		}
		m := (lo + hi) / 2
		idx.maxEnd[m] = max(idx.items[m].End(), build(lo, m), build(m+1, hi))
		return idx.maxEnd[m]
	}
	build(0, len(idx.items))
	return idx, nil
}
func (ix *Index) Evidence(ref int) (Observation, bool) {
	if ix == nil || ref < 0 || ref >= len(ix.items) {
		return Observation{}, false
	}
	return ix.items[ref], true
}

type edge struct {
	pos   int64
	ref   int
	start bool
}

// Visit emits each overlapping observation once, clipped to w. References
// identify the original, untrimmed evidence in the same index.
func (ix *Index) Visit(ctx context.Context, view f.Descriptor, w f.Span, emit func(int, Observation) error) error {
	if ix == nil || view.ID != ix.id || view.Version != ix.version || view.Read != ix.bound || !ix.bound.Contains(w) || emit == nil {
		return f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	var visit func(int, int) error
	visit = func(lo, hi int) error {
		if lo == hi {
			return nil
		}
		mid := (lo + hi) / 2
		if ix.maxEnd[mid] <= w.Offset || ix.items[lo].Offset >= w.End() {
			return nil
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := visit(lo, mid); e != nil {
			return e
		}
		r := ix.items[mid]
		if r.Offset < w.End() && r.End() > w.Offset {
			start, end := max(w.Offset, r.Offset), min(w.End(), r.End())
			r.Span = f.Span{Offset: start, Length: end - start}
			if e := emit(mid, r); e != nil {
				return e
			}
		}
		return visit(mid+1, hi)
	}
	return visit(0, len(ix.items))
}
func (ix *Index) Assess(ctx context.Context, view f.Descriptor, w f.Span, after Stamp, owner string) ([]Decision, error) {
	if !validStamp(after) || !f.ValidText(owner, 256) {
		return nil, f.ErrRange
	}
	var edges []edge
	if e := ix.Visit(ctx, view, w, func(ref int, r Observation) error {
		if len(edges) >= 1<<18 {
			return f.ErrBudget
		}
		edges = append(edges, edge{r.Offset, ref, true}, edge{r.End(), ref, false})
		return nil
	}); e != nil {
		return nil, e
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].pos < edges[j].pos })
	at := w.Offset
	active := map[int]bool{}
	var out []Decision
	refs := 0
	emit := func(end int64) error {
		if end == at {
			return nil
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		refs += len(active)
		if len(out) >= 1<<17 || refs > 1<<20 {
			return f.ErrBudget
		}
		d := Decision{Span: f.Span{Offset: at, Length: end - at}, Allocation: Unknown}
		incomplete := false
		for ref := range active {
			d.References = append(d.References, ref)
		}
		sort.Ints(d.References)
		for _, ref := range d.References {
			r := ix.items[ref]
			if !r.Confirmed {
				d.Unconfirmed = true
				incomplete = incomplete || r.Kind == Unknown
				continue
			}
			switch r.Kind {
			case Free, Used, Reserved, Shared:
				if d.Allocation == Unknown || d.Allocation == r.Kind {
					d.Allocation = r.Kind
				} else if d.Allocation == Shared && r.Kind == Used || d.Allocation == Used && r.Kind == Shared {
					d.Allocation = Shared
				} else {
					d.Allocation = Conflict
				}
			case Written, Claimed, Released:
				if after.Timeline == "" || r.At.Timeline != after.Timeline {
					d.Unordered = true
					continue
				}
				if r.At.Order <= after.Order {
					continue
				}
				switch r.Kind {
				case Written:
					d.LaterWrite = true
				case Claimed:
					if owner == "" || r.Owner == "" || r.Owner != owner {
						d.LaterClaim = true
					}
				case Released:
					d.LaterRelease = true
				}
			}
		}
		// A broken copy or a dirty allocation map cannot certify freedom.
		if incomplete && d.Allocation == Free {
			d.Allocation = Unknown
		}
		out = append(out, d)
		at = end
		return nil
	}
	for _, point := range edges {
		if e := emit(point.pos); e != nil {
			return nil, e
		}
		if point.start {
			active[point.ref] = true
		} else {
			delete(active, point.ref)
		}
	}
	if e := emit(w.End()); e != nil {
		return nil, e
	}
	return out, nil
}

func (d Decision) Reason() string {
	var reasons []string
	if d.Allocation != Unknown && d.Allocation != Free {
		reasons = append(reasons, "current allocation "+string(d.Allocation))
	}
	if d.LaterWrite {
		reasons = append(reasons, "later write")
	}
	if d.LaterClaim {
		reasons = append(reasons, "later allocation by another or unknown owner")
	}
	return strings.Join(reasons, ", ")
}

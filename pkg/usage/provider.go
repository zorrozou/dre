package usage

import (
	"context"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Query addresses one member's zero-based byte range. This is the subject
// of the question, not a grant to read a new source. The driver can consult
// metadata elsewhere in the views already authorized by the caller.
type Query struct {
	Member string
	f.Span
}

// Provider is optional. Emit only observations clipped to q. Omissions are
// unknown, never implicitly free. A provider must stop when emit fails.
type Provider interface {
	f.Driver
	Allocation(context.Context, f.Volume, f.Probe, Query, func(Observation) error) error
}

// CarveGuard is a filesystem method that supplies exclusions only. A
// guard cannot publish objects or opt out of the normal allocation test.
// Open must check its evidence, reporting any missing proof as an issue,
// even when none of the caller's carving candidates have been accepted.
// CarveClaims emits whole or partial allocation units on the data member
// from that same scanner, independently of the caller's output filters.
type CarveGuard interface {
	Provider
	CarveClaims(context.Context, f.Scanner, func(f.Span) error) error
}

// InspectionMethod is optional. An explicitly selected recovery method
// must opt into metadata-only allocation queries. Do not inherit permission
// from an embedded driver or use the method's answer for generic carving.
type InspectionMethod interface {
	f.Driver
	AllocationInspector() Provider
}

// ForInspection binds the same provider at planning and execution time.
// A requested method cannot fall back to the default driver.
func ForInspection(d f.Driver, selected bool) (Provider, bool) {
	if !selected {
		p, ok := d.(Provider)
		return p, ok
	}
	mode, ok := d.(InspectionMethod)
	if !ok {
		return nil, false
	}
	p := mode.AllocationInspector()
	if p == nil || p.Spec() != d.Spec() {
		return nil, false
	}
	return p, true
}

// AllocationOrigin is optional. If allocation units are not aligned to
// member offset zero, supply the start of the first data unit. Recovery
// uses this only when excluding the unused tail of an identified object.
type AllocationOrigin interface {
	Provider
	AllocationOrigin(context.Context, f.Volume, f.Probe) (int64, error)
}

// MemberScope optionally limits which members can be the subject of
// allocation queries. A journal can supply historical observations about
// a data volume without sharing its allocation map. This check receives
// planned geometry only. The driver must still verify on-disk membership.
type MemberScope interface {
	Provider
	AcceptAllocation(f.Slot) bool
}

func accepts(d Provider, m f.Member) bool {
	scope, ok := d.(MemberScope)
	return !ok || scope.AcceptAllocation(f.Slot{ID: m.ID, Role: m.Role, Size: m.Size, Missing: m.View == nil})
}

// Historian can supplement current allocation with attributable past events.
// A recovered entry alone need not establish a write or a time ordering.
type Historian interface {
	Provider
	AllocationHistory(context.Context, f.Volume, f.Probe, Query, func(Observation) error) error
}

type Report = c.AllocationReport
type Segment = c.AllocationSegment

// Clip intersects an observation with the subject, preserving the evidence
// for partial units. Providers can share it for both free trees and bitmaps.
func (q Query) Clip(w f.Span) (f.Span, bool) {
	if !q.Valid() || !w.Valid() {
		return f.Span{}, false
	}
	start, end := max(q.Offset, w.Offset), min(q.End(), w.End())
	if end <= start {
		return f.Span{}, false
	}
	return f.Span{Offset: start, Length: end - start}, true
}

// Units translates a fixed grid of allocation units to byte ranges. Lookup
// receives a zero-based index relative to area. Unknown denotes a gap in
// that source, never a fabricated free bit. Conflicting observations
// should be reported separately if both origins are available.
func (q Query) Units(ctx context.Context, area f.Span, unit int64, source string, lookup func(int64) (Kind, error), emit func(Observation) error) error {
	if !q.Valid() || !area.Valid() || unit <= 0 || area.Length%unit != 0 || source == "" || lookup == nil || emit == nil {
		return f.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w, ok := q.Clip(area)
	if !ok {
		return nil
	}
	first, last := (w.Offset-area.Offset)/unit, (w.End()-1-area.Offset)/unit
	if last-first >= 1<<26 {
		return f.ErrBudget
	}
	var row Observation
	for i := first; i <= last; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		k, e := lookup(i)
		if e != nil {
			return e
		}
		switch k {
		case Used, Free, Shared, Reserved, Unknown:
		default:
			return f.ErrCorrupt
		}
		span, _ := q.Clip(f.Span{Offset: area.Offset + i*unit, Length: unit})
		if row.Kind != k {
			if row.Length > 0 {
				if e = emit(row); e != nil {
					return e
				}
			}
			row = Observation{Span: span, Kind: k, Confirmed: k != Unknown, Source: source}
		} else {
			row.Length += span.Length
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return emit(row)
}

// Collect validates the callback contract before exposing an index. A bad
// callback or an exhausted budget invalidates the entire attempt. No driver
// receives an output handle. The evidence is scoped to this member/version.
func Collect(ctx context.Context, d Provider, v f.Volume, p f.Probe, q Query, history bool, limit int) (*Index, error) {
	m, ok := v.Member(q.Member)
	if d == nil || !p.Matched || p.Unsupported != "" || p.VolumeID == "" || !ok || m.View == nil || !accepts(d, m) || !m.View.Descriptor().Read.Contains(q.Span) || limit < 1 || limit > 1<<20 {
		return nil, f.ErrRange
	}
	hist, supports := d.(Historian)
	if history && !supports {
		return nil, f.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var records []Observation
	var failed error
	past := false
	emit := func(r Observation) error {
		if failed != nil {
			return failed
		}
		switch {
		case ctx.Err() != nil:
			failed = ctx.Err()
		case !q.Contains(r.Span):
			failed = f.ErrRange
		case len(records) >= limit:
			failed = f.ErrBudget
		case past != (r.Kind == Written || r.Kind == Claimed || r.Kind == Released || r.Kind == HistoryGap):
			failed = f.ErrCorrupt
		case !validObservation(r):
			failed = f.ErrCorrupt
		default:
			records = append(records, r)
		}
		return failed
	}
	err := d.Allocation(ctx, v, p, q, emit)
	if failed != nil {
		return nil, failed
	}
	if err != nil {
		return nil, err
	}
	if history {
		past = true
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		err = hist.AllocationHistory(ctx, v, p, q, emit)
		if failed != nil {
			return nil, failed
		}
		if err != nil {
			return nil, err
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return New(m.View.Descriptor(), records)
}

// Inspect answers an allocation query without scanning or publishing files.
// The report lists current occupancy and references to historical records
// separately. A free entry never entails a surviving older payload.
func Inspect(ctx context.Context, d Provider, v f.Volume, q Query, history bool, limit int) (Report, error) {
	m, ok := v.Member(q.Member)
	if d == nil || !ok || m.View == nil || !accepts(d, m) || !m.View.Descriptor().Read.Contains(q.Span) || limit < 1 || limit > 1<<20 {
		return Report{}, f.ErrRange
	}
	if _, ok := d.(Historian); history && !ok {
		return Report{}, f.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	p, err := d.Probe(ctx, v)
	if err != nil {
		return Report{}, err
	}
	if p.Matched && p.VolumeID == "" || p.BlockSize < 0 || !f.ValidText(p.VolumeID, 1024) || !f.ValidText(p.Reason, 2048) || !f.ValidText(p.Unsupported, 2048) {
		return Report{}, f.ErrCorrupt
	}
	a := Report{Member: q.Member, Version: m.Version, Driver: d.Spec(), Probe: p, Span: q.Span, Status: "completed", History: history}
	if !p.Matched || p.Unsupported != "" {
		a.Status = "not_matched"
		if p.Matched {
			a.Status = "unsupported"
		}
		a.Unknown = q.Length
		a.Segments = []Segment{{Span: q.Span, Allocation: Unknown}}
		return a, ctx.Err()
	}
	idx, e := Collect(ctx, d, v, p, q, history, limit)
	if e != nil {
		return Report{}, e
	}
	return assessReport(ctx, a, idx, m.View.Descriptor())
}
func assessReport(ctx context.Context, a Report, idx *Index, d f.Descriptor) (Report, error) {
	parts, e := idx.Assess(ctx, d, a.Span, Stamp{}, "")
	if e != nil {
		return Report{}, e
	}
	a.Evidence = idx.items
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		a.Segments = append(a.Segments, Segment{Span: part.Span, Allocation: part.Allocation, References: part.References, Unconfirmed: part.Unconfirmed, Unordered: part.Unordered})
		switch part.Allocation {
		case Free:
			a.Free += part.Length
		case Unknown:
			a.Unknown += part.Length
		case Conflict:
			a.Conflict += part.Length
		default:
			a.Occupied += part.Length
		}
		if part.Unconfirmed || part.Allocation == Unknown || part.Allocation == Conflict {
			a.Status = "partial"
		}
	}
	return a, nil
}

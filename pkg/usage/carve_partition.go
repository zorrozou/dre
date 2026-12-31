package usage

import (
	"context"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// OrderedAllocation opts into a complete, adjacent, non-overlapping
// partition in order of increasing offset, for every clipped data query.
// This says nothing about file objects or historical claims. Implement
// it on a default file provider only when its ordinary Open can still
// enumerate all claims, independently of the requested output filters.
type OrderedAllocation interface {
	Provider
	OrderedCarveAllocation() bool
}

// ForFreeScan keeps two roles separate. An exclusion-only guard must
// be explicitly selected. A provider returning ordinary file objects
// must use its full default scanner. A restricted method cannot stand
// in for the full list of claims.
func ForFreeScan(d f.Driver, methods int) (OrderedAllocation, bool) {
	_, only := d.(CarveGuard)
	if only && methods != 1 || !only && methods != 0 {
		return nil, false
	}
	if g, ok := d.(OrderedAllocation); ok {
		if !g.OrderedCarveAllocation() {
			return nil, false
		}
		return g, true
	}
	if p, ok := d.(CarvePartitioner); ok && !only && p.CarvePartition() != nil {
		return carveProjection{p}, true
	}
	return nil, false
}

// PartitionGuard is opt-in. Its Allocation method promises a single
// ordered partition of the entire query. The generic index remains
// necessary for providers with overlapping or competing observations.
type PartitionGuard interface {
	CarveGuard
	OrderedAllocation
}

// CarvePartition is a reduction for the supplied candidate regions only.
// FirstBlocks contains each original non-free segment that is the first
// obstruction to at least one region, in increasing order, once. It is
// NOT a map of all occupied space. FreeBytes refers to the whole query.
// The independent CarveClaims pass is still required before delivery.
type CarvePartition struct {
	Observations int
	FreeBytes    int64
	FirstBlocks  []Segment
}

// CheckCarvePartition does not expose a prefix. Even after the last hit,
// it consumes and validates the suffix of the authorized query. Any hole,
// overlap or trailing error invalidates all of the answers.
func CheckCarvePartition(ctx context.Context, d PartitionGuard, v f.Volume, prior f.Probe, q Query, targets []f.Span, limit int) (CarvePartition, error) {
	return CheckOrderedCarves(ctx, d, v, prior, q, targets, limit)
}

// CheckOrderedCarves checks only allocation for carved targets. Before
// delivery, independently check all file mappings via Open (or all
// CarveClaims for a guard), even for a narrowly filtered job.
func CheckOrderedCarves(ctx context.Context, d OrderedAllocation, v f.Volume, prior f.Probe, q Query, targets []f.Span, limit int) (CarvePartition, error) {
	var empty, out CarvePartition
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if len(targets) == 0 {
		return empty, f.ErrRange
	}
	if len(targets) > 1<<17 {
		return empty, f.ErrBudget
	}
	if e := guardScope(d, v, q, limit); e != nil {
		return empty, e
	}
	subjects := append([]f.Span(nil), targets...)
	for _, w := range subjects {
		if !q.Contains(w) {
			return empty, f.ErrRange
		}
	}
	sort.Slice(subjects, func(i, j int) bool { return subjects[i].Offset < subjects[j].Offset })
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	p, err := guardProbe(ctx, d, v, prior)
	if err != nil {
		return empty, err
	}
	apply := func(r Observation) error {
		out.Observations++
		cursor := r.End()
		if r.Confirmed && r.Kind == Free {
			out.FreeBytes += r.Length
			return nil
		}
		// Every subject starting before this end has either already ended
		// in confirmed free space or meets its first obstruction right here.
		// No later obstruction can precede it, even for nested subjects.
		keep := false
		for len(subjects) > 0 && subjects[0].Offset < cursor {
			keep = keep || subjects[0].End() > r.Offset
			subjects = subjects[1:]
		}
		if keep {
			kind := r.Kind
			if !r.Confirmed {
				kind = Unknown
			}
			out.FirstBlocks = append(out.FirstBlocks, Segment{Span: r.Span, Allocation: kind, Unconfirmed: !r.Confirmed})
		}
		return nil
	}
	if err := walkPartition(ctx, d, v, p, q, limit, apply); err != nil {
		return empty, err
	}
	return out, nil
}

// The reducer only sees validated, adjacent, present-day observations.
// It must keep its work private until the full pass returns successfully.
func walkPartition(ctx context.Context, d Provider, v f.Volume, p f.Probe, q Query, limit int, reduce func(Observation) error) error {
	seen := 0
	cursor := q.Offset
	var failed error
	emit := func(r Observation) error {
		if failed != nil {
			return failed
		}
		switch {
		case ctx.Err() != nil:
			failed = ctx.Err()
		case seen >= limit:
			failed = f.ErrBudget
		case !q.Contains(r.Span):
			failed = f.ErrRange
		case r.Offset != cursor || !validObservation(r):
			failed = f.ErrCorrupt
		case r.Kind != Free && r.Kind != Used && r.Kind != Shared && r.Kind != Reserved && r.Kind != Unknown:
			failed = f.ErrCorrupt
		}
		if failed != nil {
			return failed
		}

		seen++
		cursor = r.End()
		failed = reduce(r)
		return failed
	}
	err := d.Allocation(ctx, v, p, q, emit)
	if failed != nil {
		return failed
	}
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if cursor != q.End() {
		return f.ErrCorrupt
	}
	return nil
}

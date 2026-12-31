package usage

import (
	"context"
	"encoding/hex"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// AllocationFunc emits current allocation observations for a query.
type AllocationFunc func(context.Context, f.Volume, f.Probe, Query, func(Observation) error) error

// CarvePartitioner is an opt-in for ordinary file providers whose
// diagnostic map can include overlapping sources. Return nil unless
// the active configuration can emit one complete ordered partition.
// This function never replaces the scanner, probe, spec, member scope,
// or the evidence returned by ordinary allocation queries.
type CarvePartitioner interface {
	Provider
	CarvePartition() AllocationFunc
}

type carveProjection struct{ CarvePartitioner }

func (p carveProjection) OrderedCarveAllocation() bool { return p.CarvePartition() != nil }
func (p carveProjection) AcceptAllocation(s f.Slot) bool {
	scope, ok := p.CarvePartitioner.(MemberScope)
	return !ok || scope.AcceptAllocation(s)
}
func (p carveProjection) Allocation(ctx context.Context, v f.Volume, probe f.Probe, q Query, emit func(Observation) error) error {
	resolve := p.CarvePartition()
	if resolve == nil {
		return f.ErrRange
	}
	return resolve(ctx, v, probe, q, emit)
}

type carveEvent struct {
	pos   int64
	class int8
	delta int8
}

const (
	gapClass int8 = iota
	freeClass
	usedClass
	sharedClass
	reservedClass
	classCount
)

func classifyCarve(r Observation) (int8, error) {
	if !validObservation(r) {
		return 0, f.ErrCorrupt
	}
	var class int8
	switch r.Kind {
	case Free:
		class = freeClass
	case Used:
		class = usedClass
	case Shared:
		class = sharedClass
	case Reserved:
		class = reservedClass
	case Unknown:
		class = gapClass
	default:
		return 0, f.ErrCorrupt
	}
	if !r.Confirmed {
		return gapClass, nil
	}
	return class, nil
}

func carveDecision(active [classCount]int) Kind {
	if active[gapClass] > 0 {
		return Unknown
	}
	free, used, shared, reserved := active[freeClass] > 0, active[usedClass] > 0, active[sharedClass] > 0, active[reservedClass] > 0
	switch {
	case free && (used || shared || reserved) || reserved && (used || shared):
		return Conflict
	case free:
		return Free
	case reserved:
		return Reserved
	case shared:
		return Shared
	case used:
		return Used
	default:
		return Unknown
	}
}

// OverlayCarveMap resolves one bounded region of potentially overlapping
// current observations into a partition for marker search and exclusion.
// Only confirmed, uncontested free bytes authorize a search. Missing,
// disputed and unconfirmed bytes are reported as unknown. The source
// binds the original evidence sequence, including owners and duplicates.
// A driver's detailed Allocation method should expose the original records.
// The producer must complete before any output, and the caller must discard
// all output on error. Never interpret absent required evidence as a
// positive assertion: read must report it as Unknown or return an error.
func OverlayCarveMap(ctx context.Context, area f.Span, label string, budget int, read func(func(Observation) error) error, emit func(Observation) error) error {
	if ctx == nil || !area.Valid() || label == "" || !f.ValidText(label, 400) || budget < 1 || budget > 1<<20 || read == nil || emit == nil {
		return f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	t, e := newTally(area, 1)
	if e != nil {
		return e
	}
	var events []carveEvent
	var failed error
	add := func(r Observation) error {
		if failed != nil {
			return failed
		}
		if failed = ctx.Err(); failed != nil {
			return failed
		}
		if len(events) >= 2*budget {
			failed = f.ErrBudget
			return failed
		}
		if !area.Contains(r.Span) {
			failed = f.ErrRange
			return failed
		}
		class, err := classifyCarve(r)
		if err != nil {
			failed = err
			return err
		}
		t.evidence(r)
		events = append(events, carveEvent{r.Offset, class, 1}, carveEvent{r.End(), class, -1})
		return nil
	}
	e = read(add)
	if failed != nil {
		return failed
	}
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	source := label + " evidence " + hex.EncodeToString(t.sum.Sum(nil))
	conflict := source + " conflict"
	sort.Slice(events, func(i, j int) bool { return events[i].pos < events[j].pos })
	var active [classCount]int
	cursor := area.Offset
	send := func(end int64) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if end == cursor {
			return nil
		}
		if cursor > end {
			return f.ErrCorrupt
		}
		k, s := carveDecision(active), source
		if k == Conflict {
			k, s = Unknown, conflict
		}
		r := Observation{Span: f.Span{Offset: cursor, Length: end - cursor}, Kind: k, Confirmed: k != Unknown, Source: s}
		if e := emit(r); e != nil {
			return e
		}
		cursor = end
		return ctx.Err()
	}
	for _, event := range events {
		if e = send(event.pos); e != nil {
			return e
		}
		active[event.class] += int(event.delta)
		if active[event.class] < 0 {
			return f.ErrCorrupt
		}
	}
	if active != ([classCount]int{}) {
		return f.ErrCorrupt
	}
	return send(area.End())
}

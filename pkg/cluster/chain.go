package cluster

import (
	"context"
	"errors"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Grid maps consecutive allocation IDs starting at First to fixed-size
// units in one member. Area contains only complete units.
type Grid struct {
	First uint64
	Area  f.Span
	Unit  int64
}

func (g Grid) Count() uint64 {
	if !g.Area.Valid() || g.Unit < 1 || g.Area.Length%g.Unit != 0 {
		return 0
	}
	n := uint64(g.Area.Length / g.Unit)
	if n-1 > math.MaxUint64-g.First {
		return 0
	}
	return n
}
func (g Grid) Range(first, count uint64) (f.Span, error) {
	if g.Count() == 0 || first < g.First {
		return f.Span{}, f.ErrRange
	}
	return f.Block(g.Area, first-g.First, count, g.Unit)
}

type Status string

const (
	Next     Status = "next"
	End      Status = "end"
	Free     Status = "free"
	Bad      Status = "bad"
	Reserved Status = "reserved"
	Gap      Status = "gap"
	Conflict Status = "conflict"
	Cycle    Status = "cycle"
	Outside  Status = "outside"
	Limit    Status = "limit"
)

type Link struct {
	Status Status
	Target uint64
}
type Lookup func(context.Context, uint64) (Link, error)
type Step struct {
	ID       uint64
	Physical f.Span
	Link     Link
}
type Stop struct {
	Status  Status
	At      uint64
	Visited int
}

// Walk visits each in-range ID once, including the cluster whose outgoing
// link is unavailable, conflicting, free or terminal. A visit by itself says
// nothing about allocation or recoverability. Only End means normal EOF.
// Callback errors, cancellation and the independent budget stop traversal.
func (g Grid) Walk(ctx context.Context, first uint64, budget int, read Lookup, visit func(Step) error) (Stop, error) {
	var st Stop
	if read == nil || visit == nil || g.Count() == 0 || budget < 1 || budget > 1<<20 {
		return st, f.ErrRange
	}
	guard := f.NewWalkGuard(budget)
	for id := first; ; {
		st.At = id
		if err := ctx.Err(); err != nil {
			return st, err
		}
		span, err := g.Range(id, 1)
		if err != nil {
			st.Status = Outside
			return st, nil
		}
		if err = guard.Visit(id); err != nil {
			if errors.Is(err, f.ErrCorrupt) {
				st.Status = Cycle
				return st, nil
			}
			st.Status = Limit
			return st, err
		}
		link, err := read(ctx, id)
		if errors.Is(err, f.ErrGap) {
			link = Link{Status: Gap}
		} else if err != nil {
			return st, err
		}
		if err := ctx.Err(); err != nil {
			return st, err
		}
		switch link.Status {
		case Next, End, Free, Bad, Reserved, Gap, Conflict:
		default:
			return st, f.ErrCorrupt
		}
		if err := visit(Step{ID: id, Physical: span, Link: link}); err != nil {
			return st, err
		}
		st.Visited++
		if link.Status != Next {
			st.Status = link.Status
			return st, nil
		}
		id = link.Target
	}
}

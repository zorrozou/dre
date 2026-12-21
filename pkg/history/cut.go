package history

import (
	"cmp"
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Position addresses one event in one incarnation of a journal slot.
// A slot that has been reassigned must get a new Incarnation. The driver
// must normalize local ranks separately within each uninterrupted window.
type Position struct {
	Domain, Slot, Incarnation string
	At                        Stamp
}

// Fence is an independently authenticated, offline synchronization point.
// Heads is the complete membership and exact expected per-journal cut.
// The library cannot establish a fence by reading arbitrary log tails.
type Fence struct {
	Domain, ID, Source string
	Heads              []Position
}

// Journal is the driver's separate evidence for the requested prefix.
// The journal can extend beyond Head, but the later records must not be
// used for this view. State is Present only for an intact confirmed prefix.
type Journal struct {
	Head            Position
	FenceID, Source string
	Window          Window
	State           State
}

// Precedence certifies that Before happened strictly before After in a
// different journal. Both events must be in the approved prefixes. A
// dependency leaving those prefixes invalidates the proposed cut.
type Precedence struct {
	Before, After Position
	Source        string
}

type eventPoint struct {
	lane  int
	order uint64
}
type cutVertex struct {
	eventPoint
	next  int
	after []int
}

// Cut is an immutable sparse ordering graph. Events between known
// synchronization points are ordered only within their own journal.
type Cut struct {
	fence Fence
	logs  []Journal
	lane  map[string]int
	nodes []cutVertex
	first []int
	topo  []int
	edges []Precedence
}

func (c *Cut) Fence() Fence        { v := c.fence; v.Heads = slices.Clone(v.Heads); return v }
func (c *Cut) Journals() []Journal { return slices.Clone(c.logs) }
func (c *Cut) Links() []Precedence { return slices.Clone(c.edges) }

func checkedLabel(x string) bool { return x != "" && f.ValidText(x, 256) }
func cursorOrder(a, b Position) int {
	return cmp.Or(cmp.Compare(a.Slot, b.Slot), cmp.Compare(a.At.Order, b.At.Order))
}

// NewCut verifies the independent membership, journal heads, incarnations,
// timing windows and supplied cross-journal dependencies. It never derives
// global order from sorted slot names, local sequence numbers or clocks.
func NewCut(ctx context.Context, p Fence, logs []Journal, edges []Precedence) (*Cut, error) {
	if ctx == nil || !checkedLabel(p.Domain) || !checkedLabel(p.ID) || !checkedLabel(p.Source) || len(p.Heads) == 0 {
		return nil, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if len(p.Heads) > 1024 || len(logs) > 1024 || len(edges) > 65536 {
		return nil, f.ErrBudget
	}
	if len(logs) < len(p.Heads) {
		return nil, f.ErrGap
	}
	if len(logs) > len(p.Heads) {
		return nil, f.ErrCorrupt
	}
	c := &Cut{fence: p, logs: slices.Clone(logs), edges: slices.Clone(edges), lane: map[string]int{}}
	c.fence.Heads = slices.Clone(p.Heads)
	slices.SortFunc(c.fence.Heads, cursorOrder)
	slices.SortFunc(c.logs, func(a, b Journal) int { return cursorOrder(a.Head, b.Head) })
	slices.SortFunc(c.edges, func(a, b Precedence) int {
		return cmp.Or(cursorOrder(a.Before, b.Before), cursorOrder(a.After, b.After), cmp.Compare(a.Source, b.Source))
	})
	timelines := map[string]bool{}
	points := make([]eventPoint, 0, len(logs)+2*len(edges))
	for i, l := range c.logs {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		pos := l.Head
		if pos != c.fence.Heads[i] || pos.Domain != p.Domain || l.FenceID != p.ID {
			return nil, f.ErrCorrupt
		}
		if !checkedLabel(pos.Slot) || !checkedLabel(pos.Incarnation) || !checkedLabel(pos.At.Timeline) || !checkedLabel(l.Source) {
			return nil, f.ErrRange
		}
		if _, dup := c.lane[pos.Slot]; dup || timelines[pos.At.Timeline] {
			return nil, f.ErrCorrupt
		}
		if l.State == Unavailable || l.State == Absent {
			return nil, f.ErrGap
		}
		if l.State != Present || pos.At.Timeline != l.Window.Timeline || pos.At.Order < l.Window.Start || pos.At.Order > l.Window.End {
			return nil, f.ErrCorrupt
		}
		timelines[pos.At.Timeline] = true
		c.lane[pos.Slot] = i
		points = append(points, eventPoint{i, pos.At.Order})
	}
	locate := func(pos Position) (eventPoint, bool) {
		i, ok := c.lane[pos.Slot]
		if !ok {
			return eventPoint{}, false
		}
		log := c.logs[i]
		target := log.Head
		target.At.Order = pos.At.Order
		return eventPoint{i, pos.At.Order}, pos == target && pos.At.Order >= log.Window.Start && pos.At.Order <= log.Head.At.Order
	}
	for i, e := range c.edges {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a, ok := locate(e.Before)
		b, valid := locate(e.After)
		if !ok || !valid || a.lane == b.lane || !checkedLabel(e.Source) {
			return nil, f.ErrCorrupt
		}
		if i > 0 && e.Before == c.edges[i-1].Before && e.After == c.edges[i-1].After {
			return nil, f.ErrCorrupt
		}
		points = append(points, a, b)
	}
	slices.SortFunc(points, func(a, b eventPoint) int { return cmp.Or(cmp.Compare(a.lane, b.lane), cmp.Compare(a.order, b.order)) })
	points = slices.Compact(points)
	ids := make(map[eventPoint]int, len(points))
	incoming := make([]int, len(points))
	c.first = make([]int, len(logs)+1)
	c.first[len(logs)] = len(points)
	for i, pt := range points {
		if i == 0 || points[i-1].lane != pt.lane {
			c.first[pt.lane] = i
		}
		v := cutVertex{eventPoint: pt, next: -1}
		if i+1 < len(points) && points[i+1].lane == pt.lane {
			v.next = i + 1
			incoming[i+1]++
		}
		c.nodes = append(c.nodes, v)
		ids[pt] = i
	}
	for _, e := range c.edges {
		a, _ := locate(e.Before)
		b, _ := locate(e.After)
		i, j := ids[a], ids[b]
		c.nodes[i].after = append(c.nodes[i].after, j)
		incoming[j]++
	}
	for i, n := range incoming {
		if n == 0 {
			c.topo = append(c.topo, i)
		}
	}
	remove := func(j int) {
		incoming[j]--
		if incoming[j] == 0 {
			c.topo = append(c.topo, j)
		}
	}
	for i := 0; i < len(c.topo); i++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		v := c.nodes[c.topo[i]]
		if v.next >= 0 {
			remove(v.next)
		}
		for _, j := range v.after {
			remove(j)
		}
	}
	if len(c.topo) != len(c.nodes) {
		return nil, f.ErrCorrupt
	}
	return c, nil
}

// Observation is the last record for one complete key at one checked Head.
// Even when a key is absent, the corresponding head must be returned.
type Observation[K comparable, V any] struct {
	Head   Position
	Record Record[K, V]
}

// Resolution reports all non-dominated observations. A value is usable
// only if State is Present. Equal values do not establish a common order.
type Resolution[K comparable, V any] struct {
	State  State
	Latest []Observation[K, V]
}

// ResolveCut asks every verified prefix for its last local record. A
// missing answer blocks selection. Among known updates, select a unique
// latest only when the supplied order proves all others precede it.
func ResolveCut[K comparable, V any](ctx context.Context, c *Cut, key K, read func(context.Context, Position, K) (Observation[K, V], error)) (Resolution[K, V], error) {
	var none Resolution[K, V]
	if ctx == nil || c == nil || len(c.logs) == 0 || !stable(key) || read == nil {
		return none, f.ErrRange
	}
	obs := make([]Observation[K, V], len(c.logs))
	var blocked State
	for i, l := range c.logs {
		if e := ctx.Err(); e != nil {
			return none, e
		}
		o, e := read(ctx, l.Head, key)
		if err := ctx.Err(); err != nil {
			return none, err
		}
		if e == f.ErrGap {
			o = Observation[K, V]{Head: l.Head, Record: Record[K, V]{Key: key, State: Unavailable, Order: l.Head.At.Order}}
		} else if e != nil {
			return none, e
		}
		r := o.Record
		if o.Head != l.Head || !stable(r.Key) || r.Key != key || r.State > Conflict || r.Order > l.Head.At.Order || r.State != Absent && r.Order < l.Window.Start {
			return none, f.ErrCorrupt
		}
		if r.State != Present {
			var zero V
			o.Record.Value = zero
		}
		if r.State == Unavailable || r.State == Conflict {
			blocked = max(blocked, r.State)
		}
		obs[i] = o
	}
	if blocked != Absent {
		out := Resolution[K, V]{State: blocked}
		for _, o := range obs {
			if o.Record.State == Unavailable || o.Record.State == Conflict {
				out.Latest = append(out.Latest, o)
			}
		}
		return out, nil
	}

	// A record is dominated iff some path from its first event at or
	// after that rank crosses a journal boundary and reaches another
	// visible record. Propagate these two facts in reverse topological
	// order. Unobserved local ranks need no vertices.
	crosses := make([]bool, len(c.nodes))
	reaches := make([]bool, len(c.nodes))
	for i := len(c.topo) - 1; i >= 0; i-- {
		if e := ctx.Err(); e != nil {
			return none, e
		}
		k := c.topo[i]
		n := c.nodes[k]
		if n.next >= 0 {
			crosses[k] = crosses[n.next]
		}
		for _, j := range n.after {
			if reaches[j] {
				crosses[k] = true
				break
			}
		}
		r := obs[n.lane].Record
		reaches[k] = crosses[k] || r.State != Absent && r.Order >= n.order
	}
	var out Resolution[K, V]
	for i, o := range obs {
		if o.Record.State == Absent {
			continue
		}
		k := c.first[i]
		for k < c.first[i+1] && c.nodes[k].order < o.Record.Order {
			k++
		}
		if k >= c.first[i+1] {
			return none, f.ErrCorrupt
		}
		if !crosses[k] {
			out.Latest = append(out.Latest, o)
		}
	}
	if len(out.Latest) == 1 {
		out.State = out.Latest[0].Record.State
	}
	if len(out.Latest) > 1 {
		out.State = Conflict
		for i := range out.Latest {
			var zero V
			out.Latest[i].Record.Value = zero
		}
	}
	if e := ctx.Err(); e != nil {
		return none, e
	}
	return out, nil
}

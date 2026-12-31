package engine

import (
	"errors"
	"fmt"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type orderedObjects struct {
	u.Provider
	ordered bool
}

func (d orderedObjects) OrderedCarveAllocation() bool { return d.ordered }

func TestOrderedFilesMask(t *testing.T) {
	ctx := t.Context()
	const n = 100008
	g, v, p, m := partitionModel(t, n)
	g.ordered = true
	d := orderedObjects{g, true}
	b := g.unit
	area := f.Span{Length: n * b}
	targets := []c.Span{
		{Offset: 0, Length: 1}, {Offset: b - 1, Length: 2},
		{Offset: 2*b + 5000, Length: 8}, {Offset: (n - 2) * b, Length: b + 8192},
		{Offset: 4*b + 557, Length: 1024}, {Offset: 4*b + 101, Length: 10},
	}
	hits := partitionCandidates(m, targets)
	obj := c.Object{Runs: []c.Run{{Span: c.Span{Length: 11}, Member: "data", Physical: 4*b + 11, State: c.Data}}}
	items := append([]c.Candidate{{File: &obj, Region: c.Span{Length: 11}}}, hits...)
	if _, e := m.current(ctx, d, v, p, area, items); !errors.Is(e, c.ErrBudget) || len(m.blocked) != 0 {
		t.Fatal("unexpected opt-in", e)
	}
	m.orderedFiles = true
	for i, provider := range []u.Provider{g, orderedObjects{g, false}, struct{ u.Provider }{g}} {
		a := m
		if _, e := a.current(ctx, provider, v, p, area, items); !errors.Is(e, c.ErrIdentity) || len(a.blocked) != 0 {
			t.Fatal("changed role", i, e)
		}
	}
	g.extra = true
	if _, e := m.current(ctx, d, v, p, area, items); e == nil || len(m.blocked) != 0 {
		t.Fatal("late overlap")
	}
	g.extra = false
	ok, e := m.current(ctx, d, v, p, area, items)
	if e != nil || !ok || len(m.blocked) != 2 {
		t.Fatal(m.blocked, e)
	}
	if e = m.mapped(ctx, []c.Object{obj}, 4096, 0); e != nil {
		t.Fatal(e)
	}
	for i, expected := range []string{"free", "used", "free", "used", "claimed", "claimed"} {
		x := m.assess(hits[i].Region)
		if x.State != expected || x.State != "free" && !hits[i].Region.Contains(x.Blocker) {
			t.Fatal(i, x)
		}
	}
	fmt.Println("FC07a.6 mixed", n, len(hits), len(m.blocked), len(m.claims), 3)
}

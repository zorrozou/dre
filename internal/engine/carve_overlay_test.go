package engine

import (
	"context"
	"errors"
	"fmt"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"testing"
)

type overlapFiles struct {
	u.Provider
	disabled, dispute bool
}

func (o overlapFiles) CarvePartition() u.AllocationFunc {
	if o.disabled {
		return nil
	}
	return func(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
		return u.OverlayCarveMap(ctx, q.Span, "overlap", 1<<18, func(add func(u.Observation) error) error {
			if o.dispute {
				if e := add(u.Observation{Span: f.Span{Offset: 2 << 20, Length: 4096}, Kind: u.Shared, Confirmed: true, Source: "independent"}); e != nil {
					return e
				}
			}
			return o.Allocation(ctx, v, p, q, add)
		}, emit)
	}
}

func TestCarveOverlayRecovery(t *testing.T) {
	const n = 150008
	ctx := t.Context()
	g, v, p, m := partitionModel(t, n)
	d := overlapFiles{Provider: g, dispute: true}
	area := f.Span{Length: n * g.unit}
	subjects := []c.Span{{Offset: 0, Length: 1}, {Offset: g.unit - 1, Length: 2}, {Offset: 2*g.unit + 7, Length: 3}, {Offset: 2*g.unit + 4096, Length: 9}}
	hits := partitionCandidates(m, subjects)
	if _, e := m.current(ctx, d, v, p, area, hits); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
	m.orderedFiles = true
	d.disabled = true
	if _, e := m.current(ctx, d, v, p, area, hits); !errors.Is(e, c.ErrIdentity) || len(m.blocked) != 0 {
		t.Fatal(e)
	}
	d.disabled = false
	ok, e := m.current(ctx, d, v, p, area, hits)
	if e != nil || !ok || len(m.blocked) != 2 {
		t.Fatal(ok, e, m.blocked)
	}
	for i, want := range []string{"free", "used", "unknown", "free"} {
		x := m.assess(hits[i].Region)
		if x.State != want {
			t.Fatal(i, x, want)
		}
	}
	fmt.Println("FC07a.9 mask", n+1, len(hits), len(m.blocked))
}

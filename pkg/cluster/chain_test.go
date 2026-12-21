package cluster

import (
	"context"
	"errors"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestChainStops(t *testing.T) {
	g := Grid{First: 2, Unit: 100, Area: f.Span{Offset: 50, Length: 700}}
	if w, e := g.Range(8, 1); e != nil || w.Offset != 650 || w.Length != 100 {
		t.Fatal(w, e)
	}
	for _, v := range []Grid{
		{First: math.MaxUint64, Unit: 1, Area: f.Span{Length: 2}},
		{First: 1, Unit: 2, Area: f.Span{Length: 3}},
		{Unit: 0, Area: f.Span{Length: 1}},
	} {
		if _, e := v.Range(1, 1); !errors.Is(e, f.ErrRange) {
			t.Fatal(v, e)
		}
	}
	injected := errors.New("reader failed")
	for _, test := range []struct {
		link   Link
		err    error
		budget int
		status Status
		want   uint64
		cause  error
	}{
		{Link{Status: End}, nil, 3, End, 8, nil},
		{Link{Status: Free}, nil, 3, Free, 8, nil},
		{Link{Status: Reserved}, nil, 3, Reserved, 8, nil},
		{Link{Status: Bad}, nil, 3, Bad, 8, nil},
		{Link{Status: Conflict}, nil, 3, Conflict, 8, nil},
		{Link{}, f.ErrGap, 3, Gap, 8, nil},
		{Link{Status: Next, Target: 2}, nil, 3, Cycle, 2, nil},
		{Link{Status: Next, Target: 7}, nil, 2, Limit, 7, f.ErrBudget},
		{Link{Status: Next, Target: 9}, nil, 2, Outside, 9, nil},
		{Link{}, injected, 2, "", 8, injected},
		{Link{}, nil, 2, "", 8, f.ErrCorrupt},
	} {
		var visited int
		stop, e := g.Walk(t.Context(), 2, test.budget, func(ctx context.Context, id uint64) (Link, error) {
			switch id {
			case 2:
				return Link{Next, 8}, nil
			case 8:
				return test.link, test.err
			default:
				t.Fatal(id)
			}
			return Link{}, nil
		}, func(s Step) error {
			if visited == 0 && s.ID != 2 || visited == 1 && s.ID != 8 {
				t.Fatal(s)
			}
			visited++
			return nil
		})
		if !errors.Is(e, test.cause) || stop.Status != test.status || stop.At != test.want || stop.Visited != visited || visited < 1 || visited > 2 {
			t.Fatal(test, stop, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	if _, e := g.Walk(ctx, 4, 3, func(context.Context, uint64) (Link, error) { cancel(); return Link{Status: End}, nil }, func(Step) error { t.Fatal("visit after cancel"); return nil }); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := g.Walk(t.Context(), 2, 2, func(context.Context, uint64) (Link, error) { return Link{Status: End}, nil }, func(Step) error { return injected }); !errors.Is(e, injected) {
		t.Fatal(e)
	}
}
func TestMapOwnership(t *testing.T) {
	g := Grid{First: 2, Area: f.Span{Offset: 1024, Length: 32768}, Unit: 4096}
	segs := []Segment{{2, 1, f.Data, ""}, {3, 1, f.Data, ""}, {0, 1, f.Missing, "owner changed"}, {8, 1, f.Inferred, "possible adjacency"}}
	runs, e := g.Map("member", 20500, 17000, segs)
	if e != nil || len(runs) != 5 || runs[0].Length != 8192 || runs[2].Physical != 1024+6*4096 || runs[3].Offset != 16384 || runs[3].Length != 616 || runs[4].Length != 3500 {
		t.Fatal(runs, e)
	}
	for i, kind := range []f.State{f.Data, f.Missing, f.Inferred, f.Missing, f.Zero} {
		if kind != runs[i].State {
			t.Fatal(i, runs)
		}
	}
	empty, e := g.Map("member", 0, 0, nil)
	if e != nil || len(empty) != 0 {
		t.Fatal(empty, e)
	}
	for _, bad := range []Segment{{1, 1, f.Data, ""}, {2, 0, f.Data, ""}, {9, 2, f.Data, ""}, {2, 1, f.Missing, "no"}, {2, 1, f.Inferred, ""}, {0, 1, f.Zero, ""}, {0, 1, f.Decoded, "bad"}, {0, math.MaxUint64, f.Missing, "huge"}} {
		if _, e := g.Map("data", 8192, 10, []Segment{bad}); e == nil {
			t.Fatal(bad)
		}
	}
}

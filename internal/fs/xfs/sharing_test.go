package xfs

import (
	"context"
	"errors"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestShareAgreement(t *testing.T) {
	ctx := t.Context()
	rows := []reverseExtent{
		{region{20, 30}, 80, 0},
		{region{21, 26}, 80, 20},
		{region{21, 23}, 81, 0},
		{region{22, 23}, 82, 7},
		{region{23, 24}, 80, 50},
		{region{24, 25}, 82, 12},
		{region{32, 34}, stagingOwner, 0},
		{region{35, 37}, 80, attrMap},
		{region{38, 39}, 81, treeMap},
		{region{40, 41}, 82, unwrittenMap},
	}
	normal := []refExtent{{region{21, 22}, 3}, {region{22, 23}, 4}, {region{23, 25}, 3}, {region{25, 26}, 2}, {region{32, 34}, 1}}
	run := func(rows []reverseExtent, refs []refExtent, want ...shareMismatch) ag {
		t.Helper()
		g := ag{spaceOK: true, pendingRefs: &refs}
		if e := g.compareRefs(ctx, rows); e != nil || g.pendingRefs != nil || !slices.Equal(g.mismatches, want) {
			t.Fatal(e, g.mismatches, want)
		}
		return g
	}
	run(rows, normal)
	run(rows, normal[:4], shareMismatch{region{32, 34}, 0, 1, 0})
	run(rows[:6], normal, shareMismatch{region{32, 34}, 0, 0, 1})
	run(rows, nil, shareMismatch{region{21, 22}, 3, 0, 0}, shareMismatch{region{22, 23}, 4, 0, 0}, shareMismatch{region{23, 25}, 3, 0, 0}, shareMismatch{region{25, 26}, 2, 0, 0}, shareMismatch{region{32, 34}, 0, 1, 0})
	run(nil, []refExtent{{region{9, 10}, 2}}, shareMismatch{region{9, 10}, 0, 0, 2})
	run(rows, append(slices.Clone(normal), refExtent{region{40, 41}, 2}), shareMismatch{region{40, 41}, 0, 0, 2})
	run(rows, append(slices.Clone(normal), refExtent{region{35, 37}, 2}), shareMismatch{region{35, 37}, 0, 0, 2})
	wrong := slices.Clone(normal)
	wrong[2].refs = 4
	g := run(rows, wrong, shareMismatch{region{23, 25}, 3, 0, 4})
	for _, c := range []struct {
		at, end int64
		ok      bool
	}{{20, 23, true}, {22, 23, true}, {23, 25, false}, {24, 25, false}, {25, 40, true}} {
		if stop, ok := g.agreement(c.at, 40); stop != c.end || ok != c.ok {
			t.Fatal(c, stop, ok)
		}
	}
	if _, e := g.unused(23); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
	var unknown ag
	if e := unknown.compareRefs(ctx, rows); e != nil || len(unknown.mismatches) != 0 {
		t.Fatal(e)
	}
	d := disk{geometry: geometry{block: 4096, agblocks: 128}, groups: []ag{{}, g}}
	q := u.Query{Member: "data", Span: f.Span{Offset: (128+24)*4096 + 10, Length: 8192}}
	var seen []u.Observation
	if e := d.reportMismatches(ctx, 1, q, func(r u.Observation) error { seen = append(seen, r); return nil }); e != nil || len(seen) != 1 || seen[0].Kind != u.Unknown || seen[0].Confirmed || seen[0].Offset != q.Offset || seen[0].Length != 4086 {
		t.Fatal(e, seen)
	}
	if e := d.reportMismatches(ctx, 1, q, func(u.Observation) error { return f.ErrBudget }); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	g.pendingRefs = &normal
	if e := g.compareRefs(cancelled, rows); !errors.Is(e, context.Canceled) || len(g.mismatches) > 0 {
		t.Fatal(e)
	}
	huge := make([]refExtent, (1<<18)+1)
	g.pendingRefs = &huge
	if e := g.compareRefs(ctx, rows); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}

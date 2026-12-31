package usage_test

import (
	"context"
	"errors"
	"fmt"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"reflect"
	"testing"
)

// Restrict the method set to the ordinary provider. It cannot supply
// CarveClaims. Adding an opt-in must not change its role.
type filesOnly struct {
	u.Provider
	enabled bool
}

func (d filesOnly) OrderedCarveAllocation() bool { return d.enabled }
func TestOrderedFilesPartition(t *testing.T) {
	ctx := t.Context()
	v := partitionVolume(t, 50)
	q := u.Query{Member: "data", Span: f.Span{Offset: 3, Length: 40}}
	g := exactGuard{probe: probe{obs: []u.Observation{
		part(3, 6, u.Free), part(9, 8, u.Used), part(17, 6, u.Shared), part(23, 2, u.Unknown), part(25, 6, u.Free), part(31, 2, u.Free), part(33, 6, u.Reserved), part(39, 4, u.Free),
	}}}
	g.obs[5].Confirmed = false
	d := filesOnly{&g, true}
	p, _ := g.Probe(ctx, v)
	for _, tc := range []struct {
		driver f.Driver
		n      int
		ok     bool
	}{
		{nil, 0, false}, {d, 0, true}, {d, 1, false}, {d, 2, false}, {d, -1, false}, {filesOnly{&g, false}, 0, false},
		{g, 1, true}, {g, 0, false}, {g, 2, false}, {g, -1, false}, {exactGuard{disabled: true}, 1, false}, {probe{}, 0, false},
	} {
		v, ok := u.ForFreeScan(tc.driver, tc.n)
		if ok != tc.ok || (v != nil) != ok {
			t.Fatal(tc.n, ok)
		}
	}
	a, e := u.CollectFreeRanges(ctx, g, v, p, q, 8)
	if e != nil {
		t.Fatal(e)
	}
	b, e := u.CollectOrderedFreeRanges(ctx, d, v, p, q, 8)
	if e != nil || a.Stats() != b.Stats() {
		t.Fatal(e)
	}
	items := []f.Span{{Offset: 32, Length: 11}, {Offset: 4, Length: 3}, {Offset: 8, Length: 1}, {Offset: 8, Length: 25}, {Offset: 34, Length: 1}}
	before, e := u.CheckCarvePartition(ctx, g, v, p, q, items, 8)
	if e != nil {
		t.Fatal(e)
	}
	after, e := u.CheckOrderedCarves(ctx, d, v, p, q, items, 8)
	if e != nil || !reflect.DeepEqual(before, after) {
		t.Fatal(after, e)
	}
	bad := func(ctx context.Context, limit int) {
		t.Helper()
		if b, e := u.CollectOrderedFreeRanges(ctx, d, v, p, q, limit); e == nil || b != nil {
			t.Fatal("partial index", e)
		}
		if r, e := u.CheckOrderedCarves(ctx, d, v, p, q, items, limit); e == nil || r.Observations != 0 || len(r.FirstBlocks) != 0 {
			t.Fatal("partial mask", e)
		}
	}
	bad(ctx, 7)
	g.stop = f.ErrGap
	bad(ctx, 8)
	g.stop = nil
	g.obs[7].Offset--
	bad(ctx, 8)
	g.obs[7].Offset++
	g.obs = g.obs[:7]
	bad(ctx, 8)
	g.obs = append(g.obs, part(39, 4, u.Free))
	d.enabled = false
	bad(ctx, 8)
	d.enabled = true
	stopped, stop := context.WithCancel(ctx)
	stop()
	bad(stopped, 8)
	if _, e := u.CollectOrderedFreeRanges(stopped, d, v, p, q, 8); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	fmt.Println("FC07a.6 roles", 12, 2, 12)
}

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type alternatingGuard struct {
	guardTestMethod
	ordered bool
	unit    int64
	extra   bool
}

func (g *alternatingGuard) Spec() f.Spec { return f.Spec{Name: "model", Version: "1"} }
func (g *alternatingGuard) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "test", BlockSize: 4096}, nil
}
func (g *alternatingGuard) OrderedCarveAllocation() bool { return g.ordered }
func (g *alternatingGuard) Allocation(ctx context.Context, _ f.Volume, _ f.Probe, q u.Query, emit func(u.Observation) error) error {
	for at := q.Offset; at < q.End(); {
		k := u.Free
		if at/g.unit%2 == 1 {
			k = u.Used
		}
		n := min(g.unit-at%g.unit, q.End()-at)
		if e := emit(u.Observation{Span: f.Span{Offset: at, Length: n}, Kind: k, Confirmed: true, Source: "alternating"}); e != nil {
			return e
		}
		at += n
	}
	if g.extra {
		_ = emit(u.Observation{Span: f.Span{Offset: q.End() - 1, Length: 1}, Kind: u.Free, Confirmed: true, Source: "late overlap"})
	}
	return ctx.Err()
}

func partitionModel(t testing.TB, n int64) (*alternatingGuard, f.Volume, f.Probe, carveMask) {
	t.Helper()
	const unit = 1 << 20
	size := n * unit
	view, err := f.ReaderView("rebased", "v1", bytes.NewReader(nil), size, nil)
	if err != nil {
		t.Fatal(err)
	}
	vol, err := f.NewVolume("volume", "v1", []f.Member{{ID: "data", Role: "data", Size: size, Version: "v1", View: view}})
	if err != nil {
		t.Fatal(err)
	}
	g := &alternatingGuard{guardTestMethod: guardTestMethod{batch: f.Batch{Done: true}}, unit: unit, ordered: true}
	p, _ := g.Probe(t.Context(), vol)
	m := carveMask{driver: g.Spec(), view: c.ViewDescriptor{ID: "striped", Read: c.Span{Offset: 513, Length: size}}}
	return g, vol, p, m
}

func partitionCandidates(m carveMask, subjects []f.Span) []c.Candidate {
	items := make([]c.Candidate, len(subjects))
	for i, s := range subjects {
		s.Offset += m.view.Read.Offset
		items[i] = c.Candidate{ViewID: m.view.ID, Region: s}
	}
	return items
}

func TestCarvePartitionMask(t *testing.T) {
	ctx := t.Context()
	g, v, p, m := partitionModel(t, 17)
	b := g.unit
	area := f.Span{Offset: 177, Length: 17*b - 417}
	g.list = []f.Span{{Offset: 364, Length: 30}, {Offset: 3 * b, Length: b}, {Offset: 8*b + 513, Length: 375}}
	var subjects []f.Span
	for i := int64(16); i >= 0; i-- {
		for _, off := range []int64{-5, 0, 9, b - 1} {
			for _, n := range []int64{1, 4, 6, b / 2, b, 2*b + 173, 7 * b} {
				x := f.Span{Offset: max(i*b+off, area.Offset), Length: n}
				if area.Contains(x) {
					subjects = append(subjects, x)
				}
			}
		}
	}
	items := partitionCandidates(m, subjects)
	get := func(ordered bool) carveMask {
		x := m
		g.ordered = ordered
		ok, e := x.current(ctx, g, v, p, area, items)
		if e != nil || !ok {
			t.Fatal(e)
		}
		if e = x.claimMap(ctx, g, v, p); e != nil {
			t.Fatal(e)
		}
		return x
	}
	normal, stream := get(false), get(true)
	for i := range items {
		w := items[i].Region
		if a, b := normal.assess(w), stream.assess(w); a != b {
			t.Fatal(i, w, a, b)
		}
	}
	at := func(off, n int64) f.Span { return f.Span{Offset: off + 513, Length: n} }
	if a := stream.assess(at(3*b, 21)); a.State != "used" || a.Blocker != at(3*b, 21) {
		t.Fatal("equal claim tie", a)
	}
	if a := stream.assess(at(8*b, 2*b)); a.State != "claimed" || a.Blocker != at(8*b, 4096) {
		t.Fatal("whole block", a)
	}
	dirty := m
	g.extra = true
	if _, e := dirty.current(ctx, g, v, p, area, items); e == nil || len(dirty.blocked) != 0 {
		t.Fatal("late failure")
	}
	g.extra = false
	for i := 0; i < 4; i++ {
		bad := items[0]
		switch i {
		case 0:
			bad.ViewID = "wrong"
		case 1:
			bad.File = &c.Object{}
		case 2:
			bad.Region.Offset = 0
		case 3:
			bad.Region.Offset = 513
		}
		if _, e := dirty.current(ctx, g, v, p, area, []c.Candidate{bad}); e == nil || len(dirty.blocked) != 0 {
			t.Fatal("candidate", i)
		}
	}
	fmt.Println("FC07a.3 joined", len(items), len(stream.blocked), len(stream.claims), "offset", m.view.Read.Offset)
}

func TestCarvePartitionScale(t *testing.T) {
	const n = 2500000
	ctx := t.Context()
	g, v, p, m := partitionModel(t, n)
	b := g.unit
	area := f.Span{Length: n * b}
	subjects := []f.Span{
		{Offset: (n - 2) * b, Length: b + 1}, {Offset: 0, Length: b}, {Offset: b - 1, Length: 2},
		{Offset: 17, Length: n*b - 17}, {Offset: 2 * b, Length: b}, {Offset: (n - 1) * b, Length: b},
	}
	hits := partitionCandidates(m, subjects)
	g.ordered = false
	if _, e := m.current(ctx, g, v, p, area, hits); !errors.Is(e, c.ErrBudget) || len(m.blocked) != 0 {
		t.Fatal("old observation budget", e)
	}
	g.ordered = true
	ok, e := m.current(ctx, g, v, p, area, hits)
	if e != nil || !ok || len(m.blocked) != 2 {
		t.Fatal(e, m.blocked)
	}
	for i, want := range []string{"used", "free", "used", "used", "free", "used"} {
		a := m.assess(hits[i].Region)
		if a.State != want {
			t.Fatal(i, a)
		}
		if (i == 2 || i == 0) && a.Blocker.Length != 1 {
			t.Fatal("one byte obstruction", i, a)
		}
	}
	fmt.Println("FC07a.3 scale", n, n/2, area.Length, len(hits), len(m.blocked), "legacy budget")
}

func BenchmarkCarvePartitionScale(b *testing.B) {
	const n = 2500000
	g, v, p, m := partitionModel(b, n)
	unit := g.unit
	area := f.Span{Length: n * unit}
	samples := partitionCandidates(m, []f.Span{{Offset: 0, Length: unit}, {Offset: unit - 1, Length: 2}, {Offset: (n - 1) * unit, Length: 13}})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		x := m
		if ok, e := x.current(b.Context(), g, v, p, area, samples); e != nil || !ok || len(x.blocked) != 2 {
			b.Fatal(e, len(x.blocked))
		}
	}
}

package fsdriver_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type byteClaim struct {
	kind     f.ChainKind
	physical int64
}

func explode(a []f.ChainExtent) []byteClaim {
	var out []byteClaim
	for _, x := range a {
		for i := int64(0); i < x.Length; i++ {
			b := byteClaim{kind: x.Kind}
			if x.Kind == f.ChainData || x.Kind == f.ChainUnwritten {
				b.physical = x.Physical + i
			}
			out = append(out, b)
		}
	}
	return out
}

func bruteForce(pages []f.ChainPage, gaps bool) map[string][]byteClaim {
	answers := make(map[string][]byteClaim)
	var walk func([]uint64, []byteClaim, map[int64]bool)
	walk = func(ids []uint64, a []byteClaim, used map[int64]bool) {
		for _, p := range pages {
			start := int(p.Extents[0].Offset)
			cells := explode(p.Extents)
			if start+len(cells) <= len(a) || start > len(a) && (!gaps || len(a) == 0) {
				continue
			}
			out := slices.Clone(a)
			for len(out) < start {
				out = append(out, byteClaim{kind: f.ChainAssumedZero})
			}
			reserved := map[int64]bool{}
			for k := range used {
				reserved[k] = true
			}
			conflict := false
			for i := p.Metadata.Offset; i < p.Metadata.End(); i++ {
				if reserved[i] {
					conflict = true
				}
				reserved[i] = true
			}
			for i, b := range cells {
				at := i + start
				if at < len(out) {
					if out[at] != b {
						conflict = true
					}
					continue
				}
				if b.kind == f.ChainData || b.kind == f.ChainUnwritten {
					if reserved[b.physical] {
						conflict = true
					}
					reserved[b.physical] = true
				}
				out = append(out, b)
			}
			if conflict {
				continue
			}
			keys := append(slices.Clone(ids), p.ID)
			answers[fmt.Sprint(keys)] = out
			walk(keys, out, reserved)
		}
	}
	walk(nil, nil, nil)
	return answers
}

func TestChainsAgainstByteEnumeration(t *testing.T) {
	r := rand.New(rand.NewPCG(106, 713))
	count := 0
	for round := range 10000 {
		var pages []f.ChainPage
		for i, n := 0, r.IntN(6)+1; i < n; i++ {
			p := f.ChainPage{ID: uint64(i), Metadata: f.Span{Offset: 64 + int64(i), Length: 1}}
			lo := r.Int64N(9)
			if i == 0 {
				lo = 0
			}
			for at, hi := lo, lo+1+r.Int64N(6); at < hi; {
				k := f.ChainKind(1 + r.IntN(3))
				if r.IntN(2) == 0 {
					k = f.ChainData
				}
				length := min(1+r.Int64N(3), hi-at)
				x := f.ChainExtent{Span: f.Span{Offset: at, Length: length}, Kind: k}
				if k != f.ChainHole {
					x.Physical = at
					if r.IntN(3) == 0 {
						x.Physical += 16
					}
				}
				p.Extents = append(p.Extents, x)
				at += length
			}
			if i > 0 && r.IntN(4) == 0 {
				// Metadata or data can collide with an earlier page.
				if r.IntN(2) == 0 {
					p.Metadata.Offset = 64
				} else {
					p.Metadata.Offset = 63 - int64(i)
				}
			}
			pages = append(pages, p)
		}
		gaps := round%2 == 1
		limits := f.ChainLimits{MaxDepth: 7, MaxStates: 1000, MaxWork: 1000000}
		if gaps {
			limits.MaxGaps = 5000
			limits.MaxGapBytes = 100000
		}
		want := bruteForce(pages, gaps)
		check := func() []string {
			got := map[string][]byteClaim{}
			var order []string
			stats, err := f.WalkChains(context.Background(), pages, limits, func(c f.Chain) (bool, error) {
				key := fmt.Sprint(c.Pages)
				got[key] = explode(c.Extents)
				order = append(order, key)
				// Callers may keep or mutate their own snapshots.
				clear(c.Extents)
				clear(c.Pages)
				return true, nil
			})
			if err != nil || !reflect.DeepEqual(want, got) || stats.States != len(order) || stats.States != len(got) || stats.Edges != stats.States+stats.Rejected {
				t.Fatalf("round %d, pages %+v, want %v got %v, stats %+v err %v", round, pages, want, got, stats, err)
			}
			return order
		}
		first := check()
		r.Shuffle(len(pages), func(i, j int) { pages[i], pages[j] = pages[j], pages[i] })
		if !slices.Equal(first, check()) {
			t.Fatal("order drift", round)
		}
		count += len(first)
	}
	t.Logf("10000 tiny fragment sets, %d legal paths, checked twice", count)
}

func TestChainBudgetsAndInterruption(t *testing.T) {
	run := func(offset, physical, length int64) f.ChainExtent {
		return f.ChainExtent{Span: f.Span{Offset: offset, Length: length}, Physical: physical, Kind: f.ChainData}
	}
	first := f.ChainPage{ID: 8, Metadata: f.Span{Offset: 5, Length: 1}, Extents: []f.ChainExtent{run(0, 10, 12)}}
	second := f.ChainPage{ID: 9, Metadata: f.Span{Offset: 6, Length: 1}, Extents: []f.ChainExtent{run(10, 20, 8)}}
	pages := []f.ChainPage{first, second}
	lim := f.ChainLimits{MaxDepth: 2, MaxStates: 2, MaxWork: 10000}
	yes := func(f.Chain) (bool, error) { return true, nil }
	ctx := context.Background()
	all, e := f.WalkChains(ctx, pages, lim, yes)
	if e != nil || all.States != 2 {
		t.Fatal(e, all)
	}
	for i := 1; i <= all.Work; i++ {
		q := lim
		q.MaxWork = i
		s, e := f.WalkChains(ctx, pages, q, yes)
		if i == all.Work {
			if e != nil || s != all {
				t.Fatal(i, s, e)
			}
		} else if !errors.Is(e, f.ErrBudget) || s.Work > i {
			t.Fatal(i, s, e)
		}
	}
	for _, q := range []f.ChainLimits{{MaxDepth: 1, MaxStates: 2, MaxWork: 10000}, {MaxDepth: 2, MaxStates: 1, MaxWork: 10000}} {
		if _, e = f.WalkChains(ctx, pages, q, yes); !errors.Is(e, f.ErrBudget) {
			t.Fatal(q, e)
		}
		s, e := f.WalkChains(ctx, pages, q, func(f.Chain) (bool, error) { return false, nil })
		if e != nil || s.States != 1 {
			t.Fatal(q, e, s)
		}
		bad := second
		bad.Extents = []f.ChainExtent{run(10, 30, 8)}
		if s, e = f.WalkChains(ctx, []f.ChainPage{first, bad}, q, yes); e != nil || s.Rejected != 1 || s.States != 1 {
			t.Fatal(e, s)
		}
	}
	halt := errors.New("visitor failed")
	if _, e = f.WalkChains(ctx, pages, lim, func(f.Chain) (bool, error) { return true, halt }); e != halt {
		t.Fatal(e)
	}
	stopped, cancel := context.WithCancel(ctx)
	defer cancel()
	if _, e = f.WalkChains(stopped, pages, lim, func(f.Chain) (bool, error) { cancel(); return false, nil }); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	bad := []f.ChainPage{first, first}
	if _, e = f.WalkChains(ctx, bad, lim, yes); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	for _, runs := range [][]f.ChainExtent{
		nil, {run(0, 5, 1)}, {run(0, math.MaxInt64, 1)}, {run(math.MaxInt64, 0, 2)},
		{run(0, 0, 4), run(6, 10, 1)}, {run(0, 10, 3), run(3, 12, 1)},
		{{Span: f.Span{Length: 1}, Kind: f.ChainAssumedZero}},
		{{Span: f.Span{Length: 1}, Kind: f.ChainHole, Physical: 9}},
	} {
		p := first
		p.Extents = runs
		if _, e = f.WalkChains(ctx, []f.ChainPage{p}, lim, yes); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(runs, e)
		}
	}
	tail := second
	tail.Extents = []f.ChainExtent{run(math.MaxInt64-1, math.MaxInt64-1, 1)}
	q := lim
	q.MaxGaps = 1
	q.MaxGapBytes = math.MaxInt64 - 13
	s, e := f.WalkChains(ctx, []f.ChainPage{first, tail}, q, yes)
	if e != nil || s.Gaps != 1 || s.GapBytes != q.MaxGapBytes || s.States != 2 {
		t.Fatal(s, e)
	}
	q.MaxGapBytes--
	if _, e = f.WalkChains(ctx, []f.ChainPage{first, tail}, q, yes); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	q.MaxGapBytes = 0
	if _, e = f.WalkChains(ctx, pages, q, yes); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
}

func TestChainCatalogScale(t *testing.T) {
	// 65536 independent one-byte roots. No page can extend any other.
	// A linear rescan of the entire catalog per root would be quadratic.
	const total = 65536
	pages := make([]f.ChainPage, total)
	for i := range pages {
		pages[i] = f.ChainPage{ID: uint64(i), Metadata: f.Span{Offset: 1<<20 + int64(i), Length: 1},
			Extents: []f.ChainExtent{{Span: f.Span{Length: 1}, Physical: int64(i), Kind: f.ChainData}}}
	}
	limits := f.ChainLimits{MaxDepth: 1, MaxStates: total, MaxWork: 128 * total}
	var expected uint64
	yes := func(c f.Chain) (bool, error) {
		if len(c.Pages) != 1 || c.Pages[0] != expected {
			t.Fatal(expected, c)
		}
		expected++
		return true, nil
	}
	stats, e := f.WalkChains(context.Background(), pages, limits, yes)
	if e != nil || expected != total || stats.States != total || stats.Edges != total {
		t.Fatal(stats, e)
	}
	t.Logf("%d starts, %d proposed edges, %d units", expected, stats.Edges, stats.Work)
	if _, e = f.WalkChains(context.Background(), append(pages, pages[0]), limits, yes); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}

func TestChainRejectsConflictsWithEarlierPages(t *testing.T) {
	p := func(id uint64, at, length, physical int64) f.ChainPage {
		return f.ChainPage{ID: id, Metadata: f.Span{Offset: 100 + int64(id), Length: 1},
			Extents: []f.ChainExtent{{Span: f.Span{Offset: at, Length: length}, Kind: f.ChainData, Physical: physical}}}
	}
	pages := []f.ChainPage{p(1, 0, 4, 20), p(2, 4, 2, 24), p(3, 2, 2, 34)}
	// The new page agrees with 2 but contradicts 1, at positions 2-3.
	pages[2].Extents = append(pages[2].Extents, p(5, 4, 3, 24).Extents...)
	limits := f.ChainLimits{MaxDepth: 3, MaxStates: 3, MaxWork: 4096}
	s, e := f.WalkChains(context.Background(), pages, limits, func(f.Chain) (bool, error) { return true, nil })
	if e != nil || s.States != 2 || s.Rejected != 2 {
		t.Fatal(s, e)
	}
	// Distinguish a postulated gap from a later observation of a real hole.
	pages[1] = p(2, 6, 2, 26)
	pages[2] = p(3, 6, 3, 26)
	pages[2].Extents = append([]f.ChainExtent{{Span: f.Span{Offset: 4, Length: 2}, Kind: f.ChainHole}}, pages[2].Extents...)
	limits.MaxGaps = 1
	limits.MaxGapBytes = 2
	s, e = f.WalkChains(context.Background(), pages, limits, func(c f.Chain) (bool, error) {
		if len(c.Pages) == 3 {
			t.Fatalf("inferred interval was treated as a known hole %+v", c)
		}
		return true, nil
	})
	if e != nil || s.States != 3 || s.Rejected != 1 || s.Gaps != 1 {
		t.Fatal(s, e)
	}
}

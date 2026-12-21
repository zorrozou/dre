package ext4

import (
	"context"
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestDetachedPageBoundaries(t *testing.T) {
	ctx := context.Background()
	l := rawLayout{block: 1024, blocks: 128, nodes: map[int64]*rawNode{
		1: {id: 1, level: 1, children: []rawReference{{2, 0, 0}, {3, 5, 0}}},
		2: {id: 2, leaf: []leafExtent{{0, 11, 3, false}, {3, 14, 1, false}}},
		3: {id: 3, first: 5, leaf: []leafExtent{{5, 22, 1, true}, {6, 17, 2, false}}},
	}}
	budget := 9
	m, err := l.tree(ctx, 1, &budget)
	if err != nil || len(m.pages) != 3 || budget != 0 {
		t.Fatal(m, err, budget)
	}
	// A hole after a leaf and an unwritten extent must retain different
	// reasons. Each truncated mapping must cover exactly the chosen prefix.
	for n := int64(1); n <= 9*l.block; n++ {
		got, e := m.runs(l.block, "first", n)
		if e != nil {
			t.Fatal(n, e)
		}
		end := int64(0)
		for i, p := range got {
			if !p.Valid() || p.Offset != end || i > 3 {
				t.Fatal(n, got)
			}
			switch i {
			case 0:
				if p.Physical != 11*l.block || p.State != f.Data || p.Length != min(n, 4*l.block) {
					t.Fatal(n, got)
				}
			case 1, 2:
				if p.State != f.Zero || p.Reason == "" || p.Reason == got[i-1].Reason {
					t.Fatal(n, got)
				}
			case 3:
				if p.Physical != 17*l.block || p.State != f.Data {
					t.Fatal(n, got)
				}
			}
			end = p.End()
		}
		if end != min(n, 8*l.block) {
			t.Fatal(n, end)
		}
	}
	for j := 0; j < 9; j++ {
		available := j
		bad, e := l.tree(ctx, 1, &available)
		if !errors.Is(e, f.ErrBudget) || len(bad.extents) > 0 || len(bad.pages) > 0 {
			t.Fatal(j, bad, e)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	budget = 32
	if _, e := l.tree(ctx, 1, &budget); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestPriorCursorAndBounds(t *testing.T) {
	ctx := context.Background()
	s := rawSearch{objects: []f.Object{{Size: 1}, {Size: 2}, {Size: 3}}, issues: []f.Finding{{Check: "sample"}}}
	for _, tc := range []struct {
		cursor uint64
		limit  int
	}{{4, 1}, {1, 0}, {0, 129}, {^uint64(0), 64}} {
		if _, e := s.Next(ctx, tc.cursor, tc.limit); !errors.Is(e, f.ErrRange) {
			t.Fatal(tc, e)
		}
	}
	for n := uint64(0); n <= 3; n++ {
		b, e := s.Next(ctx, n, 2)
		more, err := s.Next(ctx, n, 2)
		if e != nil || err != nil || !reflect.DeepEqual(b, more) || b.Next != min(n+2, 3) || b.Done != (n >= 1) || (n == 0) != (len(b.Issues) > 0) {
			t.Fatal(n, b, e)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := s.Next(ctx, 0, 1); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestPriorPhysicalIntervalOracle(t *testing.T) {
	r := rand.New(rand.NewPCG(51, 57))
	for round := 0; round < 25000; round++ {
		var taken [128]bool
		valid := true
		take := func(b int64) {
			if taken[b] {
				valid = false
			}
			taken[b] = true
		}
		var m rawMapping
		for n := 1 + r.IntN(5); n > 0; n-- {
			b := 1 + r.Int64N(127)
			take(b)
			m.pages = append(m.pages, &rawNode{id: b})
		}
		at := int64(0)
		for n := 1 + r.IntN(12); n > 0; n-- {
			b, length := 1+r.Int64N(118), 1+r.Int64N(8)
			for j := range length {
				take(b + j)
			}
			m.extents = append(m.extents, leafExtent{at, b, length, r.IntN(2) == 0})
			at += length + r.Int64N(3)
		}
		if e := m.checkPhysical(context.Background()); (e == nil) != valid {
			t.Fatal(round, valid, e, m)
		}
	}
}

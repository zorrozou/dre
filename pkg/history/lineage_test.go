package history_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

func snap(n int) h.Revision {
	return h.Revision{Domain: "set", ID: strconv.Itoa(n), At: h.Stamp{Timeline: "epoch", Order: uint64(n + 7)}}
}
func branch(n int, p int) h.Branch {
	b := h.Branch{Ref: snap(n), State: h.Present, Source: "checked"}
	if p >= 0 {
		b.Parent = snap(p)
	}
	return b
}

type reply = h.Local[int, int]

func local(_ context.Context, r h.Revision, k int) (reply, error) {
	s := h.Absent
	if r.ID == "0" {
		s = h.Present
	}
	return reply{Ref: r, Record: h.Record[int, int]{Key: k, Order: r.At.Order, State: s, Value: 17}}, nil
}
func TestLineageStops(t *testing.T) {
	ctx := t.Context()
	for _, barrier := range []h.State{h.Present, h.Revoked, h.Unavailable, h.Conflict} {
		for _, fromNode := range []bool{true, false} {
			if fromNode && barrier == h.Present {
				continue
			}
			nodes := []h.Branch{branch(2, 1), branch(1, 0), branch(0, -1)}
			if fromNode {
				nodes[1].Parent = h.Revision{}
				nodes[1].State = barrier
			}
			l, e := h.NewLineage(ctx, nodes, 3)
			if e != nil {
				t.Fatal(e)
			}
			clear(nodes)
			var called int
			read := func(ctx context.Context, r h.Revision, k int) (reply, error) {
				called++
				if r == snap(0) {
					t.Fatal("ancestor exposed")
				}
				rec, _ := local(ctx, r, k)
				if r == snap(1) {
					rec.Record.State = barrier
				}
				return rec, nil
			}
			answer, e := h.Inherit(ctx, l, snap(2), 5, read)
			if e != nil || answer.Ref != snap(1) || answer.Record.State != barrier || len(answer.Path) != 2 || fromNode != (called == 1) {
				t.Fatal(answer, e)
			}
			if (barrier == h.Present) != (answer.Record.Value == 17) {
				t.Fatal(answer)
			}
			answer.Path[0].Ref = snap(8)
			if a, e := h.Inherit(ctx, l, snap(2), 5, read); e != nil || a.Path[0].Ref != snap(2) {
				t.Fatal(e)
			}
		}
	}
	l, e := h.NewLineage(ctx, []h.Branch{branch(3, 2), branch(0, -1)}, 3)
	if e != nil {
		t.Fatal(e)
	}
	a, e := h.Inherit(ctx, l, snap(3), 5, local)
	if e != nil || a.Record.State != h.Unavailable || a.Ref != snap(2) || len(a.Path) != 2 {
		t.Fatal(a, e)
	}
	l, e = h.NewLineage(ctx, []h.Branch{branch(3, -1)}, 1)
	if e != nil {
		t.Fatal(e)
	}
	a, e = h.Inherit(ctx, l, snap(3), 5, local)
	if e != nil || a.Record.State != h.Absent || a.Record.Value != 0 {
		t.Fatal(a, e)
	}
}
func TestLineageValidation(t *testing.T) {
	ctx := t.Context()
	bad := func(nodes []h.Branch, d int, cause error) {
		t.Helper()
		if l, e := h.NewLineage(ctx, nodes, d); l != nil || !errors.Is(e, cause) {
			t.Fatal(e, cause)
		}
	}
	bad([]h.Branch{}, 1, f.ErrRange)
	bad([]h.Branch{branch(3, 4)}, 0, f.ErrRange)
	bad([]h.Branch{branch(3, 4)}, 1025, f.ErrBudget)
	bad([]h.Branch{branch(3, 4)}, 1, f.ErrBudget)
	bad([]h.Branch{branch(1, -1), branch(3, 1)}, 1, f.ErrBudget)
	bad([]h.Branch{branch(3, 4), branch(4, 3)}, 3, f.ErrCorrupt)
	bad([]h.Branch{branch(3, 3)}, 1, f.ErrCorrupt)
	bad([]h.Branch{branch(3, 4), branch(3, 5)}, 3, f.ErrCorrupt)
	bad(make([]h.Branch, 65537), 1, f.ErrBudget)
	for _, fn := range []func(*h.Branch){
		func(b *h.Branch) { b.Ref.Domain = "" }, func(b *h.Branch) { b.Ref.At.Timeline = "" }, func(b *h.Branch) { b.Source = "" }, func(b *h.Branch) { b.State = h.Unavailable }, func(b *h.Branch) { b.Parent.ID = "" }, func(b *h.Branch) { b.State = h.Absent }, func(b *h.Branch) { b.State = 98 },
	} {
		b := branch(2, 0)
		fn(&b)
		bad([]h.Branch{b}, 2, f.ErrRange)
	}
	l, e := h.NewLineage(ctx, []h.Branch{branch(1, 0), branch(0, -1)}, 2)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.Inherit(ctx, l, snap(9), 1, local); e != f.ErrRange {
		t.Fatal(e)
	}
	for _, fn := range []func(*reply){
		func(v *reply) { v.Record.Key++ }, func(v *reply) { v.Ref.At.Order++ }, func(v *reply) { v.Ref.Domain = "different" }, func(v *reply) { v.Record.State = 99 }, func(v *reply) { v.Record.Order++ },
	} {
		_, e = h.Inherit(ctx, l, snap(1), 7, func(ctx context.Context, r h.Revision, k int) (reply, error) {
			a, _ := local(ctx, r, k)
			fn(&a)
			return a, nil
		})
		if e != f.ErrCorrupt {
			t.Fatal(e)
		}
	}
	for _, k := range []any{[]byte{}, math.NaN(), map[int]int{}} {
		if _, e = h.Inherit(ctx, l, snap(1), k, func(context.Context, h.Revision, any) (h.Local[any, int], error) { panic("unexpected call") }); e != f.ErrRange {
			t.Fatal(e)
		}
	}
	for _, cause := range []error{f.ErrGap, f.ErrBudget, context.Canceled} {
		a, e := h.Inherit(ctx, l, snap(1), 3, func(context.Context, h.Revision, int) (reply, error) { return reply{}, cause })
		if cause == f.ErrGap {
			if e != nil || a.Record.State != h.Unavailable || len(a.Path) != 1 {
				t.Fatal(a, e)
			}
		} else if e != cause || len(a.Path) != 0 {
			t.Fatal(a, e)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	_, e = h.Inherit(ctx, l, snap(1), 2, func(ctx context.Context, r h.Revision, k int) (reply, error) { cancel(); return local(ctx, r, k) })
	if e != context.Canceled {
		t.Fatal(e)
	}
	bad([]h.Branch{branch(1, 0)}, 3, context.Canceled)
}
func TestLineageDeep(t *testing.T) {
	nodes := make([]h.Branch, 1024)
	for i := range nodes {
		nodes[i] = branch(i, i-1)
	}
	slices.Reverse(nodes)
	l, e := h.NewLineage(t.Context(), nodes, 1024)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			a, e := h.Inherit(t.Context(), l, snap(1023), i, local)
			if e != nil || a.Record.Key != i || a.Ref != snap(0) || len(a.Path) != 1024 || a.Record.Value != 17 {
				t.Errorf("%d %v", len(a.Path), e)
			}
		})
	}
	wg.Wait()
}
func FuzzLineage(fz *testing.F) {
	fz.Add([]byte{0, 0, 5, 3, 6, 0})
	fz.Add([]byte{7, 4, 2, 8, 5, 1, 0, 0, 0, 5, 1})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 || len(b) > 80 {
			return
		}
		var nodes []h.Branch
		for i, n := range b {
			nodes = append(nodes, branch(i, int(n)%(i+1)-1))
		}
		start := len(b) - 1
		want := start
		hops := 1
		state := func(i int) h.State { return h.State(b[i]>>4) % 5 }
		for state(want) == h.Absent {
			parent := int(b[want])%(want+1) - 1
			if parent < 0 {
				break
			}
			want = parent
			hops++
		}
		slices.Reverse(nodes)
		l, e := h.NewLineage(t.Context(), nodes, len(nodes))
		if e != nil {
			t.Fatal(e)
		}
		a, e := h.Inherit(t.Context(), l, snap(start), 22, func(ctx context.Context, r h.Revision, k int) (reply, error) {
			i, _ := strconv.Atoi(r.ID)
			v, _ := local(ctx, r, k)
			v.Record.State = state(i)
			return v, nil
		})
		if e != nil || len(a.Path) != hops || a.Ref != snap(want) || a.Record.State != state(want) {
			t.Fatal(b, a, e)
		}
	})
}

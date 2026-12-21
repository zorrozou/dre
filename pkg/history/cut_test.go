package history_test

import (
	"context"
	"slices"
	"strconv"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

type obs = h.Observation[int, int]

func pt(lane int, rank uint64) h.Position {
	slot := strconv.Itoa(lane)
	return h.Position{Domain: "cluster", Slot: slot, Incarnation: "a", At: h.Stamp{Timeline: "log" + slot, Order: rank}}
}
func ahead(a int, n uint64, b int, m uint64) h.Precedence {
	return h.Precedence{Before: pt(a, n), After: pt(b, m), Source: "barrier record"}
}
func setupCut(count int, end uint64) (h.Fence, []h.Journal) {
	fence := h.Fence{Domain: "cluster", ID: "sync", Source: "offline fence"}
	var logs []h.Journal
	for i := range count {
		a := pt(i, end)
		fence.Heads = append(fence.Heads, a)
		logs = append(logs, h.Journal{Head: a, FenceID: fence.ID, Window: h.Window{Timeline: a.At.Timeline, End: end + 3}, Source: "journal " + a.Slot, State: h.Present})
	}
	return fence, logs
}
func sample(_ context.Context, p h.Position, k int) (obs, error) {
	return obs{Head: p, Record: h.Record[int, int]{Key: k, State: h.Present, Order: 5, Value: 18}}, nil
}

func TestCutOrders(t *testing.T) {
	ctx := t.Context()
	fence, logs := setupCut(3, 100)
	edges := []h.Precedence{ahead(0, 8, 1, 0), ahead(1, 5, 2, 3)}
	slices.Reverse(logs)
	c, e := h.NewCut(ctx, fence, logs, edges)
	if e != nil {
		t.Fatal(e)
	}
	clear(fence.Heads)
	clear(logs)
	clear(edges)
	a, b, d := c.Fence(), c.Journals(), c.Links()
	clear(a.Heads)
	clear(b)
	clear(d)
	if c.Fence().Heads[0] != pt(0, 100) || c.Journals()[1].Head != pt(1, 100) || c.Links()[0] != ahead(0, 8, 1, 0) {
		t.Fatal("mutable graph")
	}
	for _, s := range []h.State{h.Present, h.Revoked, h.Absent, h.Unavailable, h.Conflict} {
		out, e := h.ResolveCut(ctx, c, 17, func(ctx context.Context, pos h.Position, k int) (obs, error) {
			a, _ := sample(ctx, pos, k)
			if pos.Slot == "2" {
				a.Record.State = s
			}
			if pos.Slot == "1" {
				a.Record.State = h.Absent
			}
			return a, nil
		})
		want := s
		winner := "2"
		if s == h.Absent {
			want = h.Present
			winner = "0"
		}
		if e != nil || out.State != want || len(out.Latest) != 1 || out.Latest[0].Head.Slot != winner || (out.Latest[0].Record.Value == 18) != (want == h.Present) {
			t.Fatal(out, e)
		}
	}
	// An event after the last edge is not ordered with another lane.
	out, e := h.ResolveCut(ctx, c, 4, func(ctx context.Context, p h.Position, k int) (obs, error) {
		a, _ := sample(ctx, p, k)
		if p.Slot == "0" {
			a.Record.Order = 9
		}
		return a, nil
	})
	if e != nil || out.State != h.Conflict || len(out.Latest) != 2 || out.Latest[0].Record.Value != 0 {
		t.Fatal(out, e)
	}
}

func TestCutRefusals(t *testing.T) {
	ctx := t.Context()
	bad := func(p h.Fence, j []h.Journal, links []h.Precedence, want error) {
		t.Helper()
		if got, e := h.NewCut(ctx, p, j, links); e != want || got != nil {
			t.Fatal(got, e, want)
		}
	}
	p, j := setupCut(3, 10)
	bad(p, j[:2], nil, f.ErrGap)
	bad(p, append(j, j[2]), nil, f.ErrCorrupt)
	bad(p, j, make([]h.Precedence, 65537), f.ErrBudget)
	for _, links := range [][]h.Precedence{
		{ahead(0, 4, 1, 8), ahead(1, 9, 0, 2)},
		{ahead(0, 1, 1, 1), ahead(1, 1, 2, 2), ahead(2, 2, 0, 1)},
		{ahead(1, 5, 1, 6)}, {ahead(3, 0, 2, 4)}, {ahead(1, 4, 2, 11)},
		{ahead(0, 2, 1, 1), ahead(0, 2, 1, 1)},
	} {
		bad(p, j, links, f.ErrCorrupt)
	}
	for _, fn := range []func(j *h.Journal){
		func(j *h.Journal) { j.FenceID = "foreign" }, func(j *h.Journal) { j.Head.Incarnation = "b" },
		func(j *h.Journal) { j.Head.Domain = "different" }, func(j *h.Journal) { j.Head.At.Order++ },
		func(j *h.Journal) { j.Window.Timeline = "other" }, func(j *h.Journal) { j.Window.End = 8 },
		func(j *h.Journal) { j.State = h.Revoked },
	} {
		logs := slices.Clone(j)
		fn(&logs[1])
		bad(p, logs, nil, f.ErrCorrupt)
	}
	p2, j2 := setupCut(2, 10)
	p2.Heads[0] = p2.Heads[1]
	j2[0] = j2[1]
	bad(p2, j2, nil, f.ErrCorrupt)
	j[0].State = h.Unavailable
	bad(p, j, nil, f.ErrGap)
	j[0].State = h.Present
	j[0].Window.Start = 3
	bad(p, j, []h.Precedence{ahead(0, 1, 2, 5)}, f.ErrCorrupt)
	c, e := h.NewCut(ctx, p, j, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, fn := range []func(*obs){
		func(o *obs) { o.Head.Incarnation = "b" }, func(o *obs) { o.Record.Key++ }, func(o *obs) { o.Record.Order = 11 },
		func(o *obs) { o.Record.Order = 1 }, func(o *obs) { o.Record.State = 9 },
	} {
		if _, e := h.ResolveCut(ctx, c, 1, func(ctx context.Context, p h.Position, k int) (obs, error) {
			a, _ := sample(ctx, p, k)
			fn(&a)
			return a, nil
		}); e != f.ErrCorrupt {
			t.Fatal(e)
		}
	}
	if a, e := h.ResolveCut(ctx, c, 1, func(context.Context, h.Position, int) (obs, error) { return obs{}, f.ErrGap }); e != nil || a.State != h.Unavailable {
		t.Fatal(a, e)
	}
	ctx, cancel := context.WithCancel(ctx)
	if _, e := h.ResolveCut(ctx, c, 1, func(ctx context.Context, p h.Position, k int) (obs, error) {
		cancel()
		return sample(ctx, p, k)
	}); e != context.Canceled {
		t.Fatal(e)
	}
	bad(p, j, nil, context.Canceled)
}
func TestCutLimits(t *testing.T) {
	p, j := setupCut(1024, 1<<62)
	var links []h.Precedence
	for i := 0; i < 1023; i++ {
		links = append(links, ahead(i, 5, i+1, 5))
	}
	c, e := h.NewCut(t.Context(), p, j, links)
	if e != nil {
		t.Fatal(e)
	}
	a, e := h.ResolveCut(t.Context(), c, 8, sample)
	if e != nil || a.State != h.Present || len(a.Latest) != 1 || a.Latest[0].Head.Slot != "1023" {
		t.Fatal(e)
	}
}

// Explicitly construct all fifteen time points and compute a dense
// transitive closure, independent of the sparse reverse propagation.
func FuzzCut(fz *testing.F) {
	fz.Add([]byte{1, 2, 3, 0, 5, 5, 10})
	fz.Add([]byte{0, 0, 0, 1, 6, 7, 1})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 3 || len(b) > 48 {
			return
		}
		var graph [15][15]bool
		var edges []h.Precedence
		for i := range 15 {
			if i%5 < 4 {
				graph[i][i+1] = true
			}
		}
		for i := 3; i+1 < len(b); i += 2 {
			a, z := int(b[i]%15), int(b[i+1]%15)
			if a/5 == z/5 || graph[a][z] {
				continue
			}
			graph[a][z] = true
			edges = append(edges, ahead(a/5, uint64(a%5), z/5, uint64(z%5)))
		}
		for k := range 15 {
			for i := range 15 {
				if graph[i][k] {
					for j := range 15 {
						graph[i][j] = graph[i][j] || graph[k][j]
					}
				}
			}
		}
		cycle := false
		for i := range 15 {
			cycle = cycle || graph[i][i]
		}
		p, j := setupCut(3, 4)
		slices.Reverse(p.Heads)
		c, e := h.NewCut(t.Context(), p, j, edges)
		if cycle {
			if e != f.ErrCorrupt {
				t.Fatal(e, b)
			}
			return
		}
		if e != nil {
			t.Fatal(e, b)
		}
		at := func(i int) int { return 5*i + int(b[i]%5) }
		var maximal []string
		for i := range 3 {
			if b[i] > 170 {
				continue
			}
			old := false
			for j := range 3 {
				if b[j] <= 170 && graph[at(i)][at(j)] {
					old = true
				}
			}
			if !old {
				maximal = append(maximal, strconv.Itoa(i))
			}
		}
		a, e := h.ResolveCut(t.Context(), c, 7, func(ctx context.Context, p h.Position, k int) (obs, error) {
			x, _ := sample(ctx, p, k)
			i, _ := strconv.Atoi(p.Slot)
			x.Record.Order = uint64(b[i] % 5)
			if b[i] > 170 {
				x.Record.State = h.Absent
			}
			return x, nil
		})
		if e != nil || len(a.Latest) != len(maximal) {
			t.Fatal(a, maximal, e, b)
		}
		for i, s := range maximal {
			if a.Latest[i].Head.Slot != s {
				t.Fatal(a, maximal, b)
			}
		}
		want := h.Conflict
		if len(maximal) == 0 {
			want = h.Absent
		}
		if len(maximal) == 1 {
			want = h.Present
		}
		if a.State != want {
			t.Fatal(a, b)
		}
	})
}

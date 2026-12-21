package flash_test

import (
	"context"
	"slices"
	"testing"

	m "github.com/zorrozou/dre/pkg/flash"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var owner = m.Key{Image: "epoch-1", Volume: "7", Logical: 1}

func copyAt(n int64, s m.State) m.Candidate {
	return m.Candidate{Key: owner, Physical: n, Order: uint64(n), State: s, Source: "header"}
}
func TestChoice(t *testing.T) {
	a := copyAt(1, m.Present)
	b := copyAt(2, m.Present)
	same := copyAt(3, m.Present)
	same.Order = 2
	for _, w := range []struct {
		in       []m.Candidate
		state    m.State
		phys     int64
		fallback bool
	}{
		{nil, m.Absent, 0, false}, {[]m.Candidate{a, b}, m.Present, 2, false},
		{[]m.Candidate{a, b, same}, m.Conflict, 0, false},
		{[]m.Candidate{copyAt(2, m.FailedMove), a}, m.Present, 1, true},
		{[]m.Candidate{copyAt(2, m.Unavailable), a}, m.Unavailable, 0, false},
		{[]m.Candidate{copyAt(2, m.Revoked), a}, m.Revoked, 0, false},
		{[]m.Candidate{copyAt(2, m.FailedMove)}, m.Unavailable, 0, false},
		{[]m.Candidate{copyAt(2, m.FailedMove), copyAt(1, m.Unavailable), copyAt(0, m.Present)}, m.Unavailable, 0, false},
	} {
		for range 2 {
			got, e := m.Choose(t.Context(), owner, w.in)
			if e != nil || got.State != w.state || got.Winner.Physical != w.phys || got.Reverted != w.fallback {
				t.Fatal(got, e)
			}
			clear(got.Observed)
			slices.Reverse(w.in)
		}
	}
	if _, e := m.Choose(t.Context(), owner, []m.Candidate{a, a}); e != f.ErrCorrupt {
		t.Fatal(e)
	}
	b.Key.Image = "wrong"
	if _, e := m.Choose(t.Context(), owner, []m.Candidate{a, b}); e != f.ErrCorrupt {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := m.Choose(ctx, owner, nil); e != context.Canceled {
		t.Fatal(e)
	}
}

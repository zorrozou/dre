// Package history demonstrates how disk-specific identities and counters
// are translated to the common commit order. No journal I/O is performed.
package history_test

import (
	"context"
	h "github.com/zorrozou/dre/pkg/history"
	"testing"
)

type page struct{ tree, object uint64 }
type ref struct {
	member string
	offset int64
}

func TestAsOf(t *testing.T) {
	// These ranks could come from validated commits 0xfffffffe, 0xffffffff,
	// 0, 1, 2. Raw 32-bit sequence numbers would sort incorrectly.
	ctx := context.Background()
	w := h.Window{Timeline: "job-7/volume-A/log-B", Start: 1, End: 5}
	k := page{tree: 2, object: 7}
	changes := []h.Record[page, ref]{
		{Key: k, Order: 1, State: h.Present, Value: ref{"journal", 4096}},
		{Key: k, Order: 3, State: h.Revoked},
		{Key: k, Order: 5, State: h.Present, Value: ref{"journal", 65536}},
		{Key: page{tree: 3, object: 7}, Order: 2, State: h.Present, Value: ref{"second", 0}},
	}
	index, e := h.New(ctx, w, changes)
	if e != nil {
		t.Fatal(e)
	}
	for i, want := range []int64{4096, 4096, -1, -1, 65536} {
		r, e := index.At(ctx, k, h.Stamp{Timeline: w.Timeline, Order: uint64(i + 1)})
		if e != nil {
			t.Fatal(e)
		}
		if want < 0 {
			if r.State != h.Revoked || r.Value != (ref{}) {
				t.Fatal(r)
			}
		} else if r.State != h.Present || r.Value != (ref{"journal", want}) {
			t.Fatal(r)
		}
	}
}

func TestCircularLog(t *testing.T) {
	// The first two slots are reserved. The next unused slot is 5.
	r, e := h.NewRing(2, 12, 5)
	if e != nil {
		t.Fatal(e)
	}
	newer, e := r.Prepend(10, 5) // 10,11,2,3,4
	if e != nil || newer.Head() != 10 || newer.Remaining() != 5 {
		t.Fatal(newer, e)
	}
	if changed, e := newer.Prepend(7, 2); e == nil || changed != newer {
		t.Fatal("gap")
	}
	if _, e := newer.Prepend(4, 6); e == nil {
		t.Fatal("reusing a slot")
	}
	full, e := newer.Prepend(5, 5)
	if e != nil || full.Remaining() != 0 {
		t.Fatal(full, e)
	}
	if _, e := full.Prepend(4, 1); e == nil {
		t.Fatal("second pass")
	}
	if r.Remaining() != 10 {
		t.Fatal("original cursor changed")
	}
}

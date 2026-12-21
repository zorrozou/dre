// Package checkpoints_test builds an object map with two committed roots.
// It needs only the published Go interfaces, not DRE's internal packages.
package checkpoints_test

import (
	h "github.com/zorrozou/dre/pkg/history"
	"testing"
)

func TestResolve(t *testing.T) {
	ctx := t.Context()
	type root struct{ objectMap, addressTable int64 }
	type object struct{ volume, number uint64 }
	type address struct {
		member string
		offset uint64
	}
	w := h.Window{Timeline: "container-A/commit-log", Start: 10, End: 16}
	at := func(n uint64) h.Stamp { return h.Stamp{Timeline: w.Timeline, Order: n} }
	copies := []h.Checkpoint[root]{
		{At: at(15), Source: "secondary", State: h.Unavailable},
		{At: at(10), Source: "before", State: h.Present, Root: root{8, 9}},
		{At: at(15), Source: "primary", State: h.Present, Root: root{20, 21}},
	}
	oid := object{4, 73}
	// The format decoder must validate every record before assigning a rank.
	ix, err := h.New(ctx, w, []h.Record[object, address]{
		{Key: oid, Order: 10, State: h.Present, Value: address{"data", 1024}},
		{Key: oid, Order: 13, State: h.Present, Value: address{"data", 4096}},
		{Key: oid, Order: 16, State: h.Unavailable},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ target, chosen, offset uint64 }{{10, 10, 1024}, {14, 10, 1024}, {16, 15, 4096}} {
		pin, err := h.Select(ctx, w, at(tc.target), copies)
		if err != nil || pin.Stamp() != at(tc.chosen) {
			t.Fatal(pin, err)
		}
		view, err := h.Bind(pin, ix)
		if err != nil {
			t.Fatal(err)
		}
		r, err := view.Lookup(ctx, oid)
		if err != nil || r.State != h.Present || r.Value.offset != tc.offset {
			t.Fatal(err, r)
		}
	}
	copies = append(copies, h.Checkpoint[root]{At: at(15), Source: "third", State: h.Present, Root: root{20, 99}})
	conflict, err := h.Select(ctx, w, at(16), copies)
	if err != nil || conflict.State() != h.Conflict {
		t.Fatal(conflict, err)
	}
	if _, e := h.Bind(conflict, ix); e == nil {
		t.Fatal("mixed roots")
	}
}

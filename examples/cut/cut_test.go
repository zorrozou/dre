package cut_test

import (
	"context"
	"testing"

	h "github.com/zorrozou/dre/pkg/history"
)

// An export provides an independently verified barrier and membership.
// Journal A at order 94 is before B at order 2 only when the transfer
// evidence exists. The ranks are deliberately incomparable as integers.
func TestTwoWriters(t *testing.T) {
	ctx := t.Context()
	a := h.Position{Domain: "vol", Slot: "A", Incarnation: "session 7", At: h.Stamp{Timeline: "A7", Order: 100}}
	b := h.Position{Domain: "vol", Slot: "B", Incarnation: "session 4", At: h.Stamp{Timeline: "B4", Order: 5}}
	receipt := h.Fence{Domain: "vol", ID: "offline-4", Source: "barrier file", Heads: []h.Position{a, b}}
	logs := []h.Journal{
		{Head: b, Source: "B header", FenceID: receipt.ID, Window: h.Window{Timeline: "B4", End: 10}, State: h.Present},
		{Head: a, Source: "A header", FenceID: receipt.ID, Window: h.Window{Timeline: "A7", Start: 91, End: 105}, State: h.Present},
	}
	before, after := a, b
	before.At.Order = 95
	after.At.Order = 1
	proof := h.Precedence{Before: before, After: after, Source: "verified handoff"}
	read := func(ctx context.Context, target h.Position, key string) (h.Observation[string, int], error) {
		r := h.Record[string, int]{Key: key, Order: 94, Value: 200, State: h.Present}
		if target == b {
			r.Order = 2
			r.Value = 211
		}
		return h.Observation[string, int]{Head: target, Record: r}, ctx.Err()
	}
	for _, links := range [][]h.Precedence{nil, {proof}} {
		cut, e := h.NewCut(ctx, receipt, logs, links)
		if e != nil {
			t.Fatal(e)
		}
		r, e := h.ResolveCut(ctx, cut, "directory 8, entry 12", read)
		if e != nil {
			t.Fatal(e)
		}
		if links == nil {
			if r.State != h.Conflict || len(r.Latest) != 2 {
				t.Fatal(r)
			}
		} else if r.State != h.Present || r.Latest[0].Head != b || r.Latest[0].Record.Value != 211 {
			t.Fatal(r)
		}
	}
}

package lineage_test

import (
	"context"
	"testing"

	h "github.com/zorrozou/dre/pkg/history"
)

// This example starts after the driver has checked the snapshot tree,
// its per-root commits and the coverage of each complete key index.
func TestChildClone(t *testing.T) {
	type key struct {
		inode int
		name  string
	}
	type record = h.Record[key, string]
	ctx := t.Context()
	base := h.Revision{Domain: "pool-A", ID: "30", At: h.Stamp{Timeline: "base", Order: 5}}
	other := h.Revision{Domain: "pool-B", ID: "30", At: h.Stamp{Timeline: "base", Order: 5}}
	child := h.Revision{Domain: "pool-B", ID: "20", At: h.Stamp{Timeline: "child", Order: 10}}
	grand := h.Revision{Domain: "pool-B", ID: "9", At: h.Stamp{Timeline: "grand", Order: 1}}
	l, e := h.NewLineage(ctx, []h.Branch{
		{Ref: base, State: h.Present, Source: "root A"},
		{Ref: other, State: h.Present, Source: "root B"},
		{Ref: child, Parent: base, State: h.Present, Source: "clone points to A at commit 5"},
		{Ref: grand, Parent: child, State: h.Present, Source: "branch 9"},
	}, 4)
	if e != nil {
		t.Fatal(e)
	}

	k := func(name string) key { return key{2, name} }
	present := func(name, value string, order uint64) record {
		return record{Key: k(name), Order: order, State: h.Present, Value: value}
	}
	indexes := map[h.Revision]*h.Index[key, string]{}
	for view, records := range map[h.Revision][]record{
		base:  {present("keep", "A", 3), present("keep", "future", 6), present("delete", "old", 1), present("lost", "old", 1)},
		other: {present("keep", "B", 3)},
		child: {{Key: k("delete"), Order: 2, State: h.Revoked}, {Key: k("lost"), Order: 5, State: h.Unavailable}},
		grand: {present("own", "local", 1)},
	} {
		ix, e := h.New(ctx, h.Window{Timeline: view.At.Timeline, End: 20}, records)
		if e != nil {
			t.Fatal(e)
		}
		indexes[view] = ix
	}
	calls := 0
	read := func(ctx context.Context, r h.Revision, q key) (h.Local[key, string], error) {
		calls++
		v, e := indexes[r].At(ctx, q, r.At)
		return h.Local[key, string]{Ref: r, Record: v}, e
	}
	for _, c := range []struct {
		name  string
		from  h.Revision
		state h.State
		value string
		count int
	}{
		{"keep", base, h.Present, "A", 3},
		{"own", grand, h.Present, "local", 1},
		{"delete", child, h.Revoked, "", 2},
		{"lost", child, h.Unavailable, "", 2},
		{"missing", base, h.Absent, "", 3},
	} {
		calls = 0
		a, e := h.Inherit(ctx, l, grand, k(c.name), read)
		if e != nil || a.Ref != c.from || a.Record.Value != c.value || a.Record.State != c.state || len(a.Path) != c.count || calls != c.count {
			t.Fatal(c, a, e)
		}
	}
}

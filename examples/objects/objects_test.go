package objects_test

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

func fixture(t *testing.T) (f.Volume, []h.ObjectRecord) {
	t.Helper()
	view, e := f.ReaderView("data", "copy", bytes.NewReader([]byte("AAAABBBBCCCCDDDD")), 16, []f.Span{{Offset: 10, Length: 1}})
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("test", "copy", []f.Member{{ID: "data", Role: "data", Version: "copy", Size: 16, View: view}, {ID: "other", Role: "peer", Version: "copy", Size: 16}})
	if e != nil {
		t.Fatal(e)
	}
	return v, []h.ObjectRecord{
		{Key: one, Order: 4, State: h.Revoked},
		{Key: one, Order: 3, State: h.Present, Value: dest(1)},
		{Key: one, Order: 1, State: h.Present, Value: dest(0)},
		{Key: two, Order: 2, State: h.Present, Value: h.Destination{Member: "data", Block: 3, Count: 1, Until: 4}},
		{Key: temp, Order: 3, State: h.Present, Value: dest(3)},
		{Key: two, Order: 5, State: h.Unavailable},
		{Key: two, Order: 6, State: h.Present, Value: dest(0)},
		{Key: two, Order: 6, State: h.Present, Value: dest(1)},
	}
}

var (
	one  = h.ObjectID{Space: "container", Kind: h.Virtual, Number: 1}
	two  = h.ObjectID{Space: "volume", Kind: h.Virtual, Number: 1}
	temp = h.ObjectID{Space: "container", Kind: h.Ephemeral, Number: 1}
)

func dest(b uint64) h.Destination { return h.Destination{Member: "data", Block: b, Count: 1} }
func pin(t *testing.T, order uint64) h.Pin[string] {
	t.Helper()
	s := h.Stamp{Timeline: "example", Order: order}
	p, e := h.Select(t.Context(), h.Window{Timeline: s.Timeline, End: 8}, h.Stamp{Timeline: "example", Order: order + 1},
		[]h.Checkpoint[string]{{At: s, State: h.Present, Source: "A", Root: "root"}})
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func TestLookup(t *testing.T) {
	v, rows := fixture(t)
	for _, test := range []struct {
		at    uint64
		k     h.ObjectID
		state h.State
		want  string
	}{
		{0, one, h.Absent, ""}, {1, one, h.Present, "AAAA"}, {2, one, h.Present, "AAAA"},
		{3, one, h.Present, "BBBB"}, {3, two, h.Present, "DDDD"}, {3, temp, h.Present, "DDDD"},
		{4, temp, h.Absent, ""}, {4, one, h.Revoked, ""}, {4, two, h.Revoked, ""},
		{5, two, h.Unavailable, ""}, {6, two, h.Conflict, ""}, {7, two, h.Conflict, ""},
		{5, h.ObjectID{Kind: h.Physical, Member: "data", Number: 0, Count: 2}, h.Present, "AAAABBBB"},
	} {
		m, e := h.NewObjectMap(t.Context(), v, 4, pin(t, test.at), rows)
		if e != nil {
			t.Fatal(e)
		}
		calls := 0
		a, b, e := m.Read(t.Context(), test.k, func(_ context.Context, a h.Address, b []byte) error {
			calls++
			if a.At.Order != test.at || a.Key != test.k || string(b) != test.want {
				return f.ErrCorrupt
			}
			return nil
		})
		if e != nil || a.State != test.state || string(b) != test.want || a.At.Order != test.at || a.Key != test.k {
			t.Fatal(test, a, e)
		}
		if test.state != h.Present && (a.Bytes.Length != 0 || a.Value != (h.Destination{}) || b != nil || calls != 0) || test.state == h.Present && calls != 1 {
			t.Fatal(test, a)
		}
	}
}
func TestLimits(t *testing.T) {
	v, rows := fixture(t)
	p := pin(t, 3)
	m, e := h.NewObjectMap(t.Context(), v, 4, p, rows)
	if e != nil {
		t.Fatal(e)
	}
	rows[1].Value = dest(3)
	for _, bad := range []h.ObjectRecord{
		{}, {Key: one, Order: 9, State: h.Present, Value: dest(1)},
		{Key: one, State: h.Unavailable, Value: dest(0)},
		{Key: one, Order: 2, State: h.Present, Value: h.Destination{Member: "data", Count: 1, Until: 2}},
		{Key: one, State: h.Present, Value: dest(^uint64(0))},
		{Key: one, State: h.Present, Value: h.Destination{Member: "unknown", Count: 1}},
		{Key: one, State: h.Present, Value: h.Destination{Member: "data", Block: 2, Count: 3}},
		{Key: temp, State: h.Present, Value: h.Destination{Member: "data", Count: 1, Until: 1}},
		{Key: h.ObjectID{Kind: h.Physical, Number: 1}, State: h.Present, Value: dest(0)},
	} {
		if _, e := h.NewObjectMap(t.Context(), v, 4, p, []h.ObjectRecord{bad}); e == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []h.ObjectID{
		{}, {Kind: h.Virtual, Space: "a", Member: "data"}, {Kind: h.Virtual, Space: "a", Count: 1},
		{Kind: h.Physical, Space: "a", Count: 1, Member: "data"},
		{Kind: h.Physical, Count: 1, Member: "invalid"}, {Kind: h.Physical, Member: "data"},
		{Kind: h.Physical, Count: 1, Member: "data", Number: ^uint64(0)},
	} {
		if _, e := m.Resolve(t.Context(), bad); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := h.NewObjectMap(t.Context(), v, 4, h.Pin[string]{}, rows); e == nil {
		t.Fatal("no pin")
	}
	fail := func(context.Context, h.Address, []byte) error { return f.ErrCorrupt }
	if _, b, e := m.Read(t.Context(), one, fail); !errors.Is(e, f.ErrCorrupt) || b != nil {
		t.Fatal(e)
	}
	if _, b, e := m.Read(t.Context(), one, nil); !errors.Is(e, f.ErrRange) || b != nil {
		t.Fatal(e)
	}
	for _, id := range []h.ObjectID{{Kind: h.Physical, Member: "data", Number: 2, Count: 1}, {Kind: h.Physical, Member: "other", Number: 2, Count: 1}} {
		if a, b, e := m.Read(t.Context(), id, fail); a.State != h.Present || a.Bytes.Offset != 8 || !errors.Is(e, f.ErrGap) || b != nil {
			t.Fatal(a, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	if _, b, e := m.Read(ctx, one, func(context.Context, h.Address, []byte) error { cancel(); return nil }); !errors.Is(e, context.Canceled) || b != nil {
		t.Fatal(e)
	}
	if _, e := h.NewObjectMap(ctx, v, 4, p, rows); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := m.Resolve(ctx, one); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			for range 100 {
				a, e := m.Resolve(t.Context(), one)
				if e != nil || a.Value.Block != 1 || a.Order != 3 {
					t.Error(a, e)
					return
				}
			}
		})
	}
	group.Wait()
}

// A tiny exhaustive-per-query reference scans the unordered input.
func FuzzObjects(fz *testing.F) {
	fz.Add([]byte{3, 1, 1, 4, 6, 0, 1, 0, 2, 1, 1, 2, 0, 3, 4, 7, 7})
	fz.Add([]byte{2, 0, 0, 2, 0, 0, 1, 3, 0, 0, 2, 0, 1, 0, 0})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 2 || len(b) > 128 {
			return
		}
		v, _ := fixture(t)
		ids := [3]h.ObjectID{one, two, temp}
		k, rank := ids[b[1]%3], uint64(b[0]%8)
		var rows []h.ObjectRecord
		state := h.Absent
		var order uint64
		var selected h.Destination
		for i := 2; i+4 < len(b); i += 5 {
			key := ids[b[i]%3]
			n := uint64(b[i+1] % 9)
			st := h.Present + h.State(b[i+2]%3)
			var d h.Destination
			if st == h.Present {
				d = dest(uint64(b[i+3] % 4))
				if key.Kind == h.Virtual && b[i+4]%2 != 0 {
					d.Until = n + uint64(1+b[i+4]%5)
				}
			}
			rows = append(rows, h.ObjectRecord{Key: key, Order: n, State: st, Value: d})
			if key != k || n > rank || n < order || k.Kind == h.Ephemeral && n != rank {
				continue
			}
			if n == order && state != h.Absent {
				state = h.Conflict
				continue
			}
			selected, state, order = d, st, n
		}
		if state == h.Present && selected.Until != 0 && selected.Until <= rank {
			state = h.Revoked
		}
		if state != h.Present {
			selected = h.Destination{}
		}
		m, e := h.NewObjectMap(t.Context(), v, 4, pin(t, rank), rows)
		if e != nil {
			t.Fatal(e)
		}
		a, e := m.Resolve(t.Context(), k)
		if e != nil || a.Order != order || a.Value != selected || a.State != state || a.Key != k || a.At.Order != rank {
			t.Fatal(rows, k, rank, a, order, state, e)
		}
	})
}

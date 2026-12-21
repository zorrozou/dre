package history_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

func TestPin(t *testing.T) {
	ctx := t.Context()
	at := func(n uint64) h.Stamp { return h.Stamp{Timeline: "t", Order: n} }
	w := h.Window{Timeline: "t", End: math.MaxUint64}
	base := h.Checkpoint[int]{Source: "a", At: at(0), State: h.Present, Root: 10}
	p := h.Checkpoint[int]{Source: "b", At: at(20), State: h.Present, Root: 20}
	missing := h.Checkpoint[int]{Source: "c", At: at(20), State: h.Unavailable, Root: 30}
	gone := h.Checkpoint[int]{Source: "d", At: at(20), State: h.Revoked, Root: 40}
	other := h.Checkpoint[int]{Source: "e", At: at(20), State: h.Present, Root: 21}
	same := p
	same.Source = "f"
	max := at(math.MaxUint64)
	for _, tc := range []struct {
		in   []h.Checkpoint[int]
		want h.State
		root int
	}{
		{nil, h.Absent, 0},
		{[]h.Checkpoint[int]{base, missing}, h.Unavailable, 0},
		{[]h.Checkpoint[int]{gone, missing, base}, h.Revoked, 0},
		{[]h.Checkpoint[int]{base, p, missing, gone}, h.Conflict, 0},
		{[]h.Checkpoint[int]{base, p, other, same}, h.Conflict, 0},
		{[]h.Checkpoint[int]{missing, base, same, p}, h.Present, 20},
	} {
		pin, e := h.Select(ctx, w, max, tc.in)
		if e != nil || pin.State() != tc.want || pin.Window() != w {
			t.Fatal(pin, e)
		}
		root, ok := pin.Root()
		if root != tc.root || ok != (tc.want == h.Present) {
			t.Fatal(pin)
		}
		if ok {
			originals, lost := pin.Sources(), pin.Unavailable()
			if !slices.Equal(originals, []string{"b", "f"}) || !slices.Equal(lost, []string{"c"}) {
				t.Fatal(pin)
			}
			originals[0] = "fake"
			lost[0] = "fake"
			if pin.Sources()[0] != "b" || pin.Unavailable()[0] != "c" {
				t.Fatal("mutated evidence")
			}
		}
		if len(tc.in) > 0 {
			older, e := h.Select(ctx, w, at(19), tc.in)
			if e != nil || older.Stamp() != at(0) || older.State() != h.Present {
				t.Fatal(e, older)
			}
		}
	}
	none, e := h.Select(ctx, w, at(19), []h.Checkpoint[int]{p})
	if e != nil || none.State() != h.Absent {
		t.Fatal(none, e)
	}
	if _, e = h.Select(ctx, w, max, []h.Checkpoint[int]{p, p}); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	invalid := base
	invalid.At.Timeline = "wrong"
	if _, e = h.Select(ctx, w, max, []h.Checkpoint[int]{base, invalid}); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	if _, e = h.Select(ctx, w, max, make([]h.Checkpoint[int], 65537)); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, e = h.Select(cancelled, w, max, []h.Checkpoint[int]{p}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestBindAddressBarriers(t *testing.T) {
	ctx := t.Context()
	w := h.Window{Timeline: "member/1", Start: 4, End: 9}
	pin, e := h.Select(ctx, w, h.Stamp{Timeline: w.Timeline, Order: 9}, []h.Checkpoint[int]{{Source: "a", At: h.Stamp{Timeline: w.Timeline, Order: 7}, State: h.Present, Root: 200}})
	if e != nil {
		t.Fatal(e)
	}
	for _, bad := range []h.Window{{Timeline: "member/2", Start: 4, End: 9}, {Timeline: w.Timeline, Start: 5, End: 9}} {
		ix, e := h.New[int, int](ctx, bad, nil)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = h.Bind(pin, ix); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
	}
	ix, e := h.New(ctx, w, []h.Record[int, string]{
		{Key: 1, Order: 4, State: h.Present, Value: "old"}, {Key: 1, Order: 7, State: h.Revoked},
		{Key: 2, Order: 6, State: h.Unavailable}, {Key: 2, Order: 8, State: h.Present, Value: "new"},
		{Key: 3, Order: 7, State: h.Present, Value: "x"}, {Key: 3, Order: 7, State: h.Present, Value: "y"},
	})
	if e != nil {
		t.Fatal(e)
	}
	view, e := h.Bind(pin, ix)
	if e != nil || view.Stamp().Order != 7 {
		t.Fatal(e)
	}
	for i, want := range []h.State{h.Absent, h.Revoked, h.Unavailable, h.Conflict} {
		out, e := view.Lookup(ctx, i)
		if e != nil || out.State != want || out.Value != "" {
			t.Fatal(e, out)
		}
	}
	for _, bad := range []any{[]byte{}, math.NaN(), map[string]int{}} {
		if _, e := h.Select(ctx, w, pin.Stamp(), []h.Checkpoint[any]{{Source: "a", At: pin.Stamp(), State: h.Present, Root: bad}}); e == nil {
			t.Fatal("unsafe equality")
		}
		if _, e := h.New(ctx, w, []h.Record[any, int]{{Key: bad, Order: 7, State: h.Present}}); e == nil {
			t.Fatal("unsafe map key")
		}
	}
}

func FuzzPin(fz *testing.F) {
	fz.Add([]byte{1, 0, 2, 6, 0, 1, 6, 1, 0}, byte(6))
	fz.Add([]byte{1, 0, 3, 1, 0, 4}, byte(8))
	fz.Fuzz(func(t *testing.T, b []byte, target byte) {
		if len(b) > 144 {
			return
		}
		ctx := t.Context()
		w := h.Window{Timeline: "test", End: 255}
		at := func(n byte) h.Stamp { return h.Stamp{Timeline: w.Timeline, Order: uint64(n)} }
		var in []h.Checkpoint[byte]
		var ref [256][]int
		for i := 0; i+3 <= len(b); i += 3 {
			r := h.Checkpoint[byte]{Source: fmt.Sprint(i), At: at(b[i]), State: h.State(b[i+1]%3 + 1), Root: b[i+2]}
			in = append(in, r)
			value := int(r.Root)
			if r.State == h.Revoked {
				value = 256
			} else if r.State == h.Unavailable {
				value = 257
			}
			ref[b[i]] = append(ref[b[i]], value)
		}
		want := h.Absent
		var root byte
		for i := int(target); i >= 0; i-- {
			if len(ref[i]) == 0 {
				continue
			}
			values := map[int]bool{}
			for _, v := range ref[i] {
				if v != 257 {
					values[v] = true
				}
			}
			switch {
			case len(values) == 0:
				want = h.Unavailable
			case len(values) > 1:
				want = h.Conflict
			case values[256]:
				want = h.Revoked
			default:
				want = h.Present
				for v := range values {
					root = byte(v)
				}
			}
			break
		}
		for range 2 {
			p, e := h.Select(ctx, w, at(target), in)
			got, ok := p.Root()
			if e != nil || p.State() != want || got != root || ok != (want == h.Present) {
				t.Fatal(e, p, want, root)
			}
			slices.Reverse(in)
		}
	})
}

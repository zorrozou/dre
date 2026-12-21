package pointers_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

func guard(t *testing.T, ok bool) {
	t.Helper()
	if !ok {
		t.Fatal("unexpected pointer evidence")
	}
}
func pinned(t *testing.T, domain string, tx uint64) h.Pin[uint64] {
	t.Helper()
	w := h.Window{Timeline: domain, End: tx}
	s := h.Stamp{Timeline: domain, Order: tx}
	p, e := h.Select(t.Context(), w, s, []h.Checkpoint[uint64]{{At: s, Source: "test", Root: tx, State: h.Present}})
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func expect(s string) func(context.Context, []byte) (string, error) {
	return func(ctx context.Context, b []byte) (string, error) {
		if !bytes.Equal(b, []byte(s)) {
			return "wrong checksum", nil
		}
		return "", ctx.Err()
	}
}
func anywhere(ctx context.Context, b []byte) (string, error) { return "", ctx.Err() }
func setup(t *testing.T) (f.Volume, h.Pin[uint64], *h.Pointer) {
	t.Helper()
	src := []byte("BBxxAAABBBABzzBB")
	view, e := f.ReaderView("a", "one", bytes.NewReader(src), int64(len(src)), []f.Span{{Offset: 1, Length: 1}})
	guard(t, e == nil)
	v, e := f.NewVolume("image", "one", []f.Member{{ID: "a", Role: "data", Version: "one", Size: int64(len(src)), View: view}})
	guard(t, e == nil)
	p := pinned(t, "a", 12)
	node := func(name string, at int64, want string, offsets ...int64) *h.Pointer {
		r := &h.Pointer{ID: name, Span: f.Span{Offset: at, Length: int64(len(want))}, Birth: p.Stamp(), Check: expect(want)}
		for _, off := range offsets {
			r.Copies = append(r.Copies, f.Run{Span: r.Span, State: f.Data, Member: "a", Physical: off})
		}
		return r
	}
	left := node("a", 40, "AA", 2, 4)
	right := node("b", 42, "BB", 0, 8)
	root := node("group", 40, "AABB")
	sub := node("nested", 40, "AABB")
	sub.Routes = [][]*h.Pointer{{left, right}}
	root.Routes = [][]*h.Pointer{{node("other", 40, "AABB", 10)}, {sub}}
	return v, p, root
}
func TestNested(t *testing.T) {
	v, p, r := setup(t)
	r.Routes[0][0].Check = anywhere
	a, e := h.ReadPointer(t.Context(), v, p, r)
	guard(t, e == nil && a.Proof.Choice == 1 && a.Proof.State == h.Present && string(a.Bytes) == "AABB" && len(a.Runs) == 2 && a.Runs[0].Physical == 4 && a.Runs[1].Physical == 8)
	guard(t, a.Proof.Routes[0].Reason == "wrong checksum" && a.Proof.Routes[0].Parts[0].State == h.Present)
	parts := a.Proof.Routes[1].Parts[0].Routes[0].Parts
	guard(t, parts[0].Copies[0].Verdict == f.ReplicaRejected && parts[1].Copies[0].Verdict == f.ReplicaUnavailable)
	r.Check = anywhere
	a, e = h.ReadPointer(t.Context(), v, p, r)
	guard(t, e == nil && a.Bytes == nil && a.Runs == nil && a.Proof.State == h.Conflict && a.Proof.Choice == -1)
	r.Routes[1][0].Routes[0][0].Check = anywhere
	a, e = h.ReadPointer(t.Context(), v, p, r)
	guard(t, e == nil && a.Proof.State == h.Conflict && a.Proof.Routes[1].State == h.Conflict && a.Bytes == nil)
	r.Routes[1][0].Routes[0][0].Check = expect("no")
	r.Routes[0][0].Check = expect("no")
	a, e = h.ReadPointer(t.Context(), v, p, r)
	guard(t, e == nil && a.Proof.State == h.Unavailable && a.Bytes == nil && a.Runs == nil)
}

func TestPreflight(t *testing.T) {
	for i, change := range []func(*h.Pointer, *h.Pointer){
		func(r, c *h.Pointer) { c.Birth.Order++ },
		func(r, c *h.Pointer) { r.Birth.Order++ },
		func(r, c *h.Pointer) { c.Birth.Timeline = "other" },
		func(r, c *h.Pointer) { c.ID = r.ID },
		func(r, c *h.Pointer) { c.Span.Offset++ },
		func(r, c *h.Pointer) { r.Routes[1] = []*h.Pointer{r} },
		func(r, c *h.Pointer) { r.Routes[1] = nil },
		func(r, c *h.Pointer) { r.Routes[1][0] = nil },
		func(r, c *h.Pointer) { c.Copies[0].Physical = 9 },
		func(r, c *h.Pointer) { c.Copies[0].Physical = 13 },
		func(r, c *h.Pointer) { c.Copies[0].Physical = 1 << 62 },
		func(r, c *h.Pointer) { c.Copies[0].Member = "bad" },
		func(r, c *h.Pointer) { r.Check = nil },
		func(r, c *h.Pointer) { c.Check = nil },
		func(r, c *h.Pointer) { c.Copies = nil },
		func(r, c *h.Pointer) { r.Copies = c.Copies },
		func(r, c *h.Pointer) { c.Copies = make([]f.Run, 65) },
		func(r, c *h.Pointer) { r.Routes = make([][]*h.Pointer, 65) },
		func(r, c *h.Pointer) { r.Span.Length = 1 << 62 },
		func(r, c *h.Pointer) { r.Routes[1][0].Birth.Order-- },
	} {
		v, p, r := setup(t)
		called := false
		r.Routes[0][0].Check = func(context.Context, []byte) (string, error) { called = true; return "", nil }
		change(r, r.Routes[1][0].Routes[0][0])
		a, e := h.ReadPointer(t.Context(), v, p, r)
		if e == nil || called || a.Bytes != nil {
			t.Fatal(i, a, e)
		}
	}
}
func TestIsolation(t *testing.T) {
	v, p, r := setup(t)
	r.Routes[0][0].Check = func(ctx context.Context, b []byte) (string, error) {
		clear(b)
		r.Routes[1] = nil
		r.Check = nil
		return "first", nil
	}
	a, e := h.ReadPointer(t.Context(), v, p, r)
	guard(t, e == nil && string(a.Bytes) == "AABB")
	for i := range 3 {
		v, p, r := setup(t)
		ctx, cancel := context.WithCancel(t.Context())
		r.Routes[1][0].Check = func(context.Context, []byte) (string, error) {
			if i == 0 {
				cancel()
				return "", nil
			}
			if i == 1 {
				return "", f.ErrBudget
			}
			return string([]byte{0}), nil
		}
		a, e := h.ReadPointer(ctx, v, p, r)
		cancel()
		guard(t, errors.Is(e, []error{context.Canceled, f.ErrBudget, f.ErrCorrupt}[i]) && a.Bytes == nil && a.Proof.ID == "")
	}
}
func TestDepth(t *testing.T) {
	v, p, r := setup(t)
	for i := range 62 {
		r = &h.Pointer{ID: fmt.Sprint(i), Span: r.Span, Birth: p.Stamp(), Check: expect("AABB"), Routes: [][]*h.Pointer{{r}}}
		_, e := h.ReadPointer(t.Context(), v, p, r)
		if i < 61 {
			guard(t, e == nil)
		} else {
			guard(t, errors.Is(e, f.ErrBudget))
		}
	}
}

// Compare a two-level mirror to a flat enumeration of every physical byte.
func FuzzPointer(fz *testing.F) {
	fz.Add([]byte("xyzxyzxc"), byte('x'))
	fz.Add([]byte("mmmmmmm"), byte(0))
	fz.Fuzz(func(t *testing.T, b []byte, want byte) {
		if len(b) == 0 || len(b) > 64 {
			return
		}
		n := int64(len(b))
		view, e := f.ReaderView("a", "x", bytes.NewReader(b), n, nil)
		guard(t, e == nil)
		v, e := f.NewVolume("a", "x", []f.Member{{ID: "a", Version: "x", Role: "data", Size: n, View: view}})
		guard(t, e == nil)
		p := pinned(t, "domain", 3)
		s := f.Span{Length: 1}
		root := &h.Pointer{ID: "p", Span: s, Birth: p.Stamp(), Check: anywhere}
		state := h.Unavailable
		var value byte
		for i, bv := range b {
			if i%4 == 0 {
				child := &h.Pointer{ID: fmt.Sprint(i), Span: s, Birth: p.Stamp(), Check: anywhere}
				if want != 0 {
					child.Check = expect(string([]byte{want}))
				}
				root.Routes = append(root.Routes, []*h.Pointer{child})
			}
			c := root.Routes[i/4][0]
			c.Copies = append(c.Copies, f.Run{Span: s, Physical: int64(i), Member: "a", State: f.Data})
			if want != 0 && bv != want {
				continue
			}
			if state == h.Unavailable {
				state, value = h.Present, bv
			} else if bv != value {
				state = h.Conflict
			}
		}
		a, e := h.ReadPointer(t.Context(), v, p, root)
		guard(t, e == nil && a.Proof.State == state)
		if state == h.Present {
			guard(t, len(a.Bytes) == 1 && a.Bytes[0] == value && len(a.Runs) == 1 && b[a.Runs[0].Physical] == value)
		} else {
			guard(t, a.Bytes == nil && a.Runs == nil)
		}
	})
}

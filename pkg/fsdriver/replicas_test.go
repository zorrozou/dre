package fsdriver_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type observedView struct {
	f.View
	reads int
	fail  bool
}

func (v *observedView) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	v.reads++
	if v.fail && w.Offset >= 4 {
		return f.ErrBudget
	}
	return v.View.Read(ctx, w, emit)
}
func replicaVolume(t *testing.T, v f.View) f.Volume {
	t.Helper()
	m := f.Member{ID: "data", Role: "data", Size: v.Descriptor().Read.Length, Version: "first", View: v}
	vol, e := f.NewVolume("set", "1", []f.Member{m, {ID: "gone", Role: "data", Version: "second", Size: m.Size}})
	if e != nil {
		t.Fatal(e)
	}
	return vol
}

func TestReplicaComparison(t *testing.T) {
	raw := []byte("passpassbad!passpass")
	view, e := f.ReaderView("data", "one", bytes.NewReader(raw), 20, []f.Span{{Offset: 12, Length: 2}, {Offset: 18, Length: 2}})
	if e != nil {
		t.Fatal(e)
	}
	vol := replicaVolume(t, view)
	w := f.Span{Offset: 4096, Length: 4}
	var copies []f.Run
	for i := range 5 {
		copies = append(copies, f.Run{Span: w, Member: "data", Physical: 4 * int64(i), State: f.Data})
	}
	copies = append(copies, f.Run{Span: w, Member: "gone", State: f.Data}, f.Run{Span: w, State: f.Missing, Reason: "third disk missing"})
	original := slices.Clone(copies)
	checked := 0
	check := func(_ context.Context, _ f.Run, data []byte) (string, error) {
		checked++
		copies[1].Physical = 16
		prev := string(data)
		clear(data)
		if prev != "pass" {
			return "expected other owner", nil
		}
		return "", nil
	}
	result, e := vol.ReadReplicas(t.Context(), w, copies, check)
	if e != nil || checked != 3 || result.Conflict || string(result.Bytes) != "pass" || result.Source != original[0] || result.Usable != 2 {
		t.Fatal(result, e)
	}
	for i, z := range []f.ReplicaVerdict{f.ReplicaChecked, f.ReplicaChecked, f.ReplicaRejected, f.ReplicaUnavailable, f.ReplicaUnavailable, f.ReplicaUnavailable, f.ReplicaUnavailable} {
		p := result.Proofs[i]
		if p.Verdict != z || p.Source != original[i] || i >= 2 && p.Reason == "" {
			t.Fatal(i, p)
		}
	}
	if result.Proofs[5].Version != "second" || result.Proofs[0].Version != "first" {
		t.Fatal(result)
	}
	// Two agreeing copies do not outvote a disagreement. Check all copies
	// after a conflict, even if one was explicitly missing.
	for _, cb := range []f.ReplicaCheck{nil, func(context.Context, f.Run, []byte) (string, error) { return "", nil }} {
		for i := range original {
			candidates := append(slices.Clone(original[i:]), original[:i]...)
			r, e := vol.ReadReplicas(t.Context(), w, candidates, cb)
			if e != nil || !r.Conflict || r.Usable != 3 || r.Bytes != nil || r.Source != (f.Run{}) || len(r.Proofs) != 7 {
				t.Fatal(i, r, e)
			}
		}
	}
	// Complementary short reads cannot fabricate one complete sector.
	empty, e := vol.ReadReplicas(t.Context(), w, original[3:], nil)
	if e != nil || empty.Conflict || empty.Usable != 0 || empty.Bytes != nil || empty.Source != (f.Run{}) {
		t.Fatal(empty, e)
	}
	// Read-only views can be used concurrently. Each result owns its copy.
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			r, e := vol.ReadReplicas(t.Context(), w, original[:2], nil)
			if e != nil || r.Usable != 2 || r.Conflict || string(r.Bytes) != "pass" || r.Proofs[0].Verdict != f.ReplicaUnchecked {
				t.Error(r, e)
				return
			}
			clear(r.Bytes)
			clear(r.Proofs)
		})
	}
	group.Wait()
	if string(raw) != "passpassbad!passpass" || original[0].State != f.Data {
		t.Fatal("caller-owned memory changed")
	}
}

func TestReplicaBoundaries(t *testing.T) {
	base, e := f.ReaderView("data", "1", bytes.NewReader([]byte("goodgood")), 8, nil)
	if e != nil {
		t.Fatal(e)
	}
	src := &observedView{View: base}
	v := replicaVolume(t, src)
	w := f.Span{Length: 4}
	a := f.Run{Span: w, Member: "data", State: f.Data}
	b := a
	b.Physical = 4
	for _, r := range []f.Run{a, {Span: w, Member: "data", Physical: 3, State: f.Data}, {Span: w, Member: "data", Physical: math.MaxInt64, State: f.Data}, {Span: w, Member: "other", State: f.Data}, {Span: f.Span{Length: 3}, Member: "data", State: f.Data}, {Span: w, State: f.Zero, Reason: "sparse"}, {Span: w, State: f.Missing}, {Span: w, State: f.Unreadable, Reason: "bad", Member: "data"}, {Span: w, State: f.Data, Member: "data", Unit: &f.Unit{}}, {Span: w, State: f.Data, Member: "data", Reason: "conflict"}} {
		q, e := v.ReadReplicas(t.Context(), w, []f.Run{a, r}, nil)
		if e == nil || q.Bytes != nil || q.Proofs != nil || src.reads != 0 {
			t.Fatal(r, q, e, src.reads)
		}
	}
	for _, args := range []struct {
		size int64
		n    int
	}{{4, 65}, {16<<20 + 1, 1}, {16 << 20, 5}} {
		if _, e := v.ReadReplicas(t.Context(), f.Span{Length: args.size}, make([]f.Run, args.n), nil); !errors.Is(e, f.ErrBudget) {
			t.Fatal(args, e)
		}
	}
	for _, mode := range []string{"pre", "read", "check", "reason", "post"} {
		ctx, cancel := context.WithCancel(t.Context())
		src.reads = 0
		src.fail = mode == "read"
		if mode == "pre" {
			cancel()
		}
		pick, e := v.ReadReplicas(ctx, w, []f.Run{a, b}, func(_ context.Context, r f.Run, _ []byte) (string, error) {
			if r == a {
				return "", nil
			}
			switch mode {
			case "check":
				return "", f.ErrRange
			case "reason":
				return "bad\x00name", nil
			case "post":
				cancel()
			}
			return "", nil
		})
		cancel()
		expected := map[string]error{"pre": context.Canceled, "read": f.ErrBudget, "check": f.ErrRange, "reason": f.ErrCorrupt, "post": context.Canceled}
		if !errors.Is(e, expected[mode]) || pick.Bytes != nil || pick.Source != (f.Run{}) || pick.Proofs != nil || (mode == "pre") != (src.reads == 0) {
			t.Fatal(mode, e, pick, src.reads)
		}
	}
}

func FuzzReadReplicas(fz *testing.F) {
	fz.Add([]byte{1, 1, 2, 4, 8}, true)
	fz.Add([]byte{1, 1, 2}, false)
	fz.Add([]byte{9, 9, 8, 4}, true)
	fz.Fuzz(func(t *testing.T, b []byte, verify bool) {
		if len(b) < 1 || len(b) > 32 {
			return
		}
		w := f.Span{Offset: 37, Length: 2}
		var raw []byte
		var gaps []f.Span
		var copies []f.Run
		accepted := map[byte]int{}
		n := 0
		for i, code := range b {
			raw = append(raw, code, code)
			pos := int64(i) * 2
			copies = append(copies, f.Run{Span: w, Member: "data", Physical: pos, State: f.Data})
			if code&4 != 0 {
				gaps = append(gaps, f.Span{Offset: pos + int64(code%2), Length: 1})
				continue
			}
			if verify && code&8 != 0 {
				continue
			}
			accepted[code]++
			n++
		}
		view, e := f.ReaderView("data", "1", bytes.NewReader(raw), int64(len(raw)), gaps)
		if e != nil {
			t.Fatal(e)
		}
		v := replicaVolume(t, view)
		var cb f.ReplicaCheck
		if verify {
			cb = func(_ context.Context, _ f.Run, p []byte) (string, error) {
				if p[0]&8 != 0 {
					return "invalid tag", nil
				}
				return "", nil
			}
		}
		for range 2 {
			pick, e := v.ReadReplicas(t.Context(), w, copies, cb)
			if e != nil || pick.Usable != n || pick.Conflict != (len(accepted) > 1) || len(pick.Proofs) != len(b) {
				t.Fatal(b, pick, e)
			}
			if len(accepted) == 1 {
				if len(pick.Bytes) != 2 || pick.Bytes[0] != pick.Bytes[1] || accepted[pick.Bytes[0]] != n || raw[pick.Source.Physical] != pick.Bytes[0] {
					t.Fatal(pick)
				}
			} else if pick.Bytes != nil || pick.Source != (f.Run{}) {
				t.Fatal(pick)
			}
			slices.Reverse(copies)
		}
	})
}

package usage_test

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestEvidenceVisitsAndBarriers(t *testing.T) {
	ctx := context.Background()
	view := f.Descriptor{ID: "X", Version: "1", Read: f.Span{Length: 40}}
	ix, e := u.New(view, []u.Observation{observation(6, 18, u.Used, 0), observation(15, 7, u.Free, 0), observation(24, 16, u.Free, 0)})
	if e != nil {
		t.Fatal(e)
	}
	var seen int
	if e = ix.Visit(ctx, view, f.Span{Offset: 9, Length: 15}, func(i int, r u.Observation) error {
		if i != seen || r.Offset < 9 || r.End() > 24 {
			t.Fatal(i, r)
		}
		seen++
		return nil
	}); e != nil || seen != 2 {
		t.Fatal(e, seen)
	}
	if o, ok := ix.Evidence(0); !ok || o.Offset != 6 {
		t.Fatal(o)
	}
	if e = ix.Visit(ctx, view, view.Read, func(int, u.Observation) error { return f.ErrBudget }); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	for _, bad := range [][]f.Span{{{Offset: 6, Length: 35}}, {{Length: 2}, {Offset: 1, Length: 2}}, {{Length: 0}}} {
		if e = u.DiffFree(ctx, view.Read, nil, bad, func(f.Span, u.Kind) error { panic("invalid data escaped") }); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(e)
		}
	}
}
func FuzzFreeTransitions(t *testing.F) {
	t.Add([]byte{1, 1, 0, 3, 3, 2, 1, 0})
	t.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 1 || len(b) > 4096 {
			return
		}
		area := f.Span{Offset: 17, Length: int64(len(b))}
		free := func(bit byte) []f.Span {
			var spans []f.Span
			for i, x := range b {
				if x&bit != 0 {
					spans = append(spans, f.Span{Offset: area.Offset + int64(i), Length: 1})
				}
			}
			return spans
		}
		out := make([]u.Kind, len(b))
		var last u.Kind
		var end int64
		e := u.DiffFree(context.Background(), area, free(1), free(2), func(w f.Span, k u.Kind) error {
			if !area.Contains(w) || w.Offset < end || w.Offset == end && k == last {
				t.Fatal("bad transition extent", w, k)
			}
			for at := w.Offset; at < w.End(); at++ {
				out[at-area.Offset] = k
			}
			end, last = w.End(), k
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
		for i, x := range b {
			if want := []u.Kind{"", u.Claimed, u.Released, ""}[x&3]; out[i] != want {
				t.Fatal(i, out[i], want)
			}
		}
	})
}

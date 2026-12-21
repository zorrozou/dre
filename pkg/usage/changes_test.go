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

func TestEnumerateSpaceTransitions(t *testing.T) {
	// All 256 x 256 pairs, coalesced ranges ending exactly at MaxInt64.
	const end int64 = 1<<63 - 1
	q := f.Span{Offset: end - 8, Length: 8}
	var maps [256][]f.Span
	for x := range maps {
		for i := 0; i < 8; {
			if x&(1<<i) == 0 {
				i++
				continue
			}
			j := i + 1
			for j < 8 && x&(1<<j) != 0 {
				j++
			}
			maps[x] = append(maps[x], f.Span{Offset: q.Offset + int64(i), Length: int64(j - i)})
			i = j
		}
	}
	for a, before := range maps {
		for b, after := range maps {
			touched := 0
			err := u.DiffFree(context.Background(), q, before, after, func(w f.Span, k u.Kind) error {
				if !q.Contains(w) {
					t.Fatal(w)
				}
				for at := w.Offset; at < w.End(); at++ {
					bit := 1 << uint(at-q.Offset)
					if touched&bit != 0 || (a^b)&bit == 0 || a&bit != 0 && k != u.Claimed || b&bit != 0 && k != u.Released {
						t.Fatal(a, b, w, k)
					}
					touched |= bit
				}
				return nil
			})
			if err != nil || touched != a^b {
				t.Fatal(a, b, touched, err)
			}
		}
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	stop := func(f.Span, u.Kind) error { return f.ErrBudget }
	if e := u.DiffFree(cancelCtx, q, maps[3], nil, stop); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := u.DiffFree(context.Background(), q, maps[3], nil, stop); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}

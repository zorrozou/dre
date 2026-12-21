package usage_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func reference(t *testing.T, claims []u.Claim) {
	t.Helper()
	slots := []f.Slot{{ID: "log", Size: math.MaxInt64, Missing: true}, {ID: "data", Size: math.MaxInt64}}
	saved := slices.Clone(claims)
	got, e := u.FindOverlaps(t.Context(), slots, claims)
	if e != nil || !slices.Equal(saved, claims) {
		t.Fatal(e)
	}
	// Quadratic oracle independent of the sorted sweep.
	var p int
	for i, a := range claims {
		any := false
		overlaps := func(j int) bool {
			b := claims[j]
			return i != j && a.Member == b.Member && a.Offset < b.End() && b.Offset < a.End() && !(a.Share != "" && a.Share == b.Share && a.Span == b.Span)
		}
		for j := range claims {
			if overlaps(j) {
				any = true
				break
			}
		}
		if !any {
			continue
		}
		if p >= len(got) || got[p].Index != i || got[p].Other < 0 || got[p].Other >= len(claims) || !overlaps(got[p].Other) {
			t.Fatalf("missing or bad witness %d %v %v", i, claims, got)
		}
		b := claims[got[p].Other]
		if got[p].Offset != max(a.Offset, b.Offset) || got[p].End() != min(a.End(), b.End()) || !got[p].Valid() {
			t.Fatal(got[p])
		}
		p++
	}
	if p != len(got) {
		t.Fatal(got)
	}
}

func TestExtentClaims(t *testing.T) {
	var all []u.Claim
	for _, span := range []f.Span{{Offset: 20, Length: 10}, {Length: 200}, {Offset: 190, Length: 60}, {Offset: 250, Length: 1}, {Offset: math.MaxInt64 - 2, Length: 2}, {Offset: math.MaxInt64 - 1, Length: 1}} {
		for _, id := range []string{"data", "log"} {
			all = append(all, u.Claim{Span: span, Member: id})
		}
	}
	reference(t, all)
	slots := []f.Slot{{ID: "data", Size: 10}}
	for _, invalid := range []u.Claim{{Member: "data"}, {Member: "x", Span: f.Span{Length: 1}}, {Member: "data", Span: f.Span{Length: 11}}, {Member: "data", Span: f.Span{Offset: math.MaxInt64, Length: 1}}, {Member: "data", Span: f.Span{Length: 1}, Share: "\x00"}} {
		if _, e := u.FindOverlaps(t.Context(), slots, []u.Claim{invalid}); !errors.Is(e, f.ErrRange) {
			t.Fatal(invalid, e)
		}
	}
	if _, e := u.FindOverlaps(t.Context(), append(slots, slots...), nil); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := u.FindOverlaps(ctx, slots, nil); e != context.Canceled {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if got, e := u.FindOverlaps(t.Context(), []f.Slot{{ID: "data", Size: math.MaxInt64}, {ID: "log", Size: math.MaxInt64}}, all); e != nil || len(got) != 10 {
				t.Error(got, e)
			}
		})
	}
	wg.Wait()
}

func TestDenseClaims(t *testing.T) {
	slots := []f.Slot{{ID: "data", Size: 1 << 20}}
	set := make([]u.Claim, 65536)
	for i := range set {
		set[i] = u.Claim{Member: "data", Span: f.Span{Length: 1 << 20}, Share: "valid"}
		if i >= len(set)/2 {
			set[i].Share = ""
			set[i].Span = f.Span{Offset: int64(i), Length: 1}
		}
	}
	hits, e := u.FindOverlaps(t.Context(), slots, set)
	if e != nil || len(hits) != len(set) {
		t.Fatal(e, len(hits))
	}
	for _, x := range hits {
		if x.Length != 1 {
			t.Fatal(x)
		}
	}
}
func FuzzOverlap(fz *testing.F) {
	fz.Add([]byte{0, 1, 8, 4, 0, 1, 8, 4, 0, 2, 1, 4, 1, 0, 2, 3})
	fz.Add([]byte{1, 1, 1, 1, 1, 1, 1, 1})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 192 {
			return
		}
		var list []u.Claim
		for len(b) >= 4 {
			list = append(list, u.Claim{Member: []string{"data", "log"}[b[0]&1], Span: f.Span{Offset: int64(b[1] % 32), Length: int64(b[2]%32) + 1}, Share: []string{"", "x", "y", ""}[b[3]%4]})
			b = b[4:]
		}
		reference(t, list)
		slices.Reverse(list)
		reference(t, list)
	})
}

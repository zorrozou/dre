package fsdriver_test

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestSliceEncoded(t *testing.T) {
	type physical struct {
		member string
		at     int64
	}
	expand := func(in []f.EncodedRange) []physical {
		var list []physical
		for _, p := range in {
			for i := int64(0); i < p.Length; i++ {
				list = append(list, physical{p.Member, p.Physical + i})
			}
		}
		return list
	}
	rng := rand.New(rand.NewPCG(2026, 1221))
	for i := 0; i < 10000; i++ {
		in := make([]f.EncodedRange, rng.IntN(18)+1)
		for j := range in {
			in[j] = f.EncodedRange{Member: string(rune('a' + rng.IntN(3))), Physical: rng.Int64N(1000), Length: rng.Int64N(32) + 1}
		}
		original := slices.Clone(in)
		full := expand(in)
		lo := rng.IntN(len(full))
		n := 1 + rng.IntN(len(full)-lo)
		ret, e := f.SliceEncoded(in, f.Span{Offset: int64(lo), Length: int64(n)})
		if e != nil || !slices.Equal(expand(ret), full[lo:lo+n]) {
			t.Fatal(i, lo, n, in, ret, e)
		}
		ret[0].Member = "changed"
		if !slices.Equal(original, in) {
			t.Fatal(i, "alias")
		}
	}
	valid := f.EncodedRange{Member: "A", Length: 1}
	span := f.Span{Length: 1}
	for _, bad := range []f.EncodedRange{
		{Member: "", Length: 1}, {Member: "A"}, {Member: "A", Length: -1}, {Member: "A", Length: 1, Physical: -1},
		{Member: "A", Length: 1, Physical: math.MaxInt64}, {Member: "A", Length: f.MaxUnitBytes},
	} {
		if out, e := f.SliceEncoded([]f.EncodedRange{valid, bad}, span); out != nil || e != f.ErrCorrupt {
			t.Fatal(bad, e)
		}
	}
	for _, q := range []f.Span{{}, {Offset: -1, Length: 1}, {Offset: 1, Length: 1}, {Length: 2}, {Offset: math.MaxInt64, Length: 1}} {
		if out, e := f.SliceEncoded([]f.EncodedRange{valid}, q); out != nil || e != f.ErrRange {
			t.Fatal(q, e)
		}
	}
	for _, n := range []int{0, 257} {
		if out, e := f.SliceEncoded(make([]f.EncodedRange, n), span); out != nil || e != f.ErrRange {
			t.Fatal(n, e)
		}
	}
}

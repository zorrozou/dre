package catalog

import (
	"math"
	"slices"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestJoinFragments(t *testing.T) {
	one := func(i int64, s c.State) c.Extent { return c.Extent{Span: c.Span{Offset: i, Length: 3}, State: s} }
	x := c.Candidate{Region: c.Span{Length: 24}, File: &c.Object{Size: 24}, Content: []c.Extent{
		one(0, c.Data), one(3, c.Zero), one(6, c.Missing), one(9, c.Data), one(12, c.Data), one(15, c.AssumedZero), one(18, c.Rebuilt), one(21, c.Data),
	}}
	check := func(join bool, want ...c.Span) {
		t.Helper()
		got, e := FragmentRanges(&x, 7, join)
		if e != nil || !slices.Equal(got, want) {
			t.Fatal(got, want, e)
		}
	}
	check(false, c.Span{Offset: 7, Length: 3}, c.Span{Offset: 10, Length: 3}, c.Span{Offset: 16, Length: 3}, c.Span{Offset: 19, Length: 3}, c.Span{Offset: 28, Length: 3})
	check(true, c.Span{Offset: 7, Length: 6}, c.Span{Offset: 16, Length: 6}, c.Span{Offset: 28, Length: 3})
	x.File = nil
	x.PrefixLimit = &c.PrefixLimit{Bytes: 13}
	check(true, c.Span{Offset: 7, Length: 3}, c.Span{Offset: 16, Length: 4})
	x.Driver = "text"
	check(false, c.Span{Offset: 7, Length: 3}, c.Span{Offset: 16, Length: 4})
	if _, e := FragmentRanges(&x, math.MaxInt64-20, true); e == nil {
		t.Fatal("overflow")
	}
	x.Content[2].Offset = 5
	if _, e := FragmentRanges(&x, 0, true); e == nil {
		t.Fatal("crossed gap")
	}
}

func FuzzJoinFragments(fz *testing.F) {
	fz.Add([]byte{0, 2, 3, 4, 6, 1, 2, 2}, uint8(6), true)
	fz.Add([]byte{0, 0, 0, 0, 1, 1, 0, 0}, uint8(0), false)
	fz.Fuzz(func(t *testing.T, raw []byte, ceiling uint8, file bool) {
		if len(raw) > 512 {
			return
		}
		var x c.Candidate
		if file {
			x.File = &c.Object{}
		}
		var want []c.Span
		const base = 33
		for _, b := range raw {
			state := []c.State{c.Data, c.Zero, c.Missing, c.Unreadable, c.Decoded, c.Rebuilt, c.AssumedZero, c.Data}[b%8]
			n := int64(1 + b/8)
			begin := x.Region.Length
			x.Content = append(x.Content, c.Extent{State: state, Span: c.Span{Offset: begin, Length: n}})
			x.Region.Length += n
			if state != c.Data && !(file && state == c.Zero) {
				continue
			}
			for i := begin; i < begin+n && (file || ceiling == 0 || i < int64(ceiling)); i++ {
				if len(want) > 0 && want[len(want)-1].End() == base+i {
					want[len(want)-1].Length++
				} else {
					want = append(want, c.Span{Offset: base + i, Length: 1})
				}
			}
		}
		if !file && ceiling > 0 {
			x.PrefixLimit = &c.PrefixLimit{Bytes: int64(ceiling)}
		}
		got, e := FragmentRanges(&x, base, true)
		if e != nil || !slices.Equal(want, got) {
			t.Fatal(want, got, e)
		}
	})
}

package contracts

import (
	"math"
	"testing"
)

func TestCarveFilterLimits(t *testing.T) {
	f := CarveFilter{BlockSize: 512, From: 1, Limit: math.MaxInt64, MinSize: 1, MaxSize: 1200}
	w := Span{Offset: math.MaxInt64 - 1025, Length: 1025}
	starts, e := f.Starts(w)
	if e != nil || starts != (Span{Offset: w.Offset + 512, Length: 513}) {
		t.Fatal(starts, e)
	}
	f.From = 2
	if got, e := f.Starts(w); e != nil || got.Length != 1 || got.End() != math.MaxInt64 {
		t.Fatal(got, e)
	}
	full := Span{Length: math.MaxInt64}
	f.From = math.MaxInt64 / 512
	if got, e := f.Starts(full); e != nil || got.Length != 511 || got.End() != math.MaxInt64 {
		t.Fatal(got, e)
	}
	f.From++
	if _, e := f.Starts(full); e == nil {
		t.Fatal("wrapped block start")
	}
	w = Span{Length: 2048}
	f = CarveFilter{BlockSize: 512, From: 1, To: 2, MinSize: 10, MaxSize: 1000}
	if !f.Allows(w, Span{Offset: 1023, Length: 1000}) || !f.Allows(w, Span{Offset: 512, Length: 10}) {
		t.Fatal("clipped file or excluded exact endpoint")
	}
	for _, s := range []Span{{Offset: 511, Length: 10}, {Offset: 1024, Length: 10}, {Offset: 550, Length: 9}, {Offset: 550, Length: 1001}, {Offset: 513, Length: math.MaxInt64}} {
		if f.Allows(w, s) {
			t.Fatal(s)
		}
	}
}

// Use a tiny enumeration of blocks independent of the multiplication and
// ceiling arithmetic of Starts. Windows ending in the middle of a block
// are common with truncated images.
func FuzzCarveFilter(f *testing.F) {
	f.Add(uint16(0), byte(0), byte(1), byte(0), byte(2))
	f.Add(uint16(8191), byte(0), byte(0), byte(0), byte(0))
	f.Add(uint16(4097), byte(3), byte(1), byte(2), byte(1))
	f.Fuzz(func(t *testing.T, n uint16, p, from, to, limit byte) {
		size := int64(n%16384) + 1
		bs := int64(512) << (p % 8)
		a := int64(from % 34)
		b := int64(to % 34)
		k := int64(limit % 34)
		w := Span{Offset: int64(n), Length: size}
		sel := CarveFilter{BlockSize: bs, From: a, To: b, Limit: k}
		actual, e := sel.Starts(w)
		first, stop := int64(-1), int64(0)
		last := (size - 1) / bs
		if b == 0 || b-1 <= last {
			for i := int64(0); i < size; i += bs {
				block := i / bs
				if block < a || b != 0 && block >= b || k != 0 && block-a >= k {
					continue
				}
				if first < 0 {
					first = i
				}
				stop = min(size, i+bs)
			}
		}
		if first < 0 {
			if e == nil {
				t.Fatal(sel, w, actual)
			}
		} else if e != nil || actual.Offset != first+w.Offset || actual.Length != stop-first {
			t.Fatal(sel, w, actual, e, first, stop)
		}
	})
}

package history

import (
	"math"
	"math/big"
	"testing"
)

func FuzzRing(f *testing.F) {
	f.Add(uint64(0), uint64(math.MaxUint64), uint64(0), uint64(math.MaxUint64-1), uint64(1))
	f.Add(uint64(1), uint64(8), uint64(4), uint64(6), uint64(5))
	f.Add(uint64(4), uint64(5), uint64(4), uint64(4), uint64(1))
	f.Fuzz(func(t *testing.T, first, limit, head, start, n uint64) {
		r, e := NewRing(first, limit, head)
		if first >= limit || head < first || head >= limit {
			if e == nil {
				t.Fatal(r)
			}
			return
		}
		if e != nil {
			t.Fatal(e)
		}
		want := false
		if start >= first && start < limit && n > 0 && n <= limit-first {
			end := new(big.Int).SetUint64(start - first)
			end.Add(end, new(big.Int).SetUint64(n))
			end.Mod(end, new(big.Int).SetUint64(limit-first))
			want = end.Uint64()+first == head
		}
		got, e := r.Prepend(start, n)
		if (e == nil) != want || e != nil && got != r || e == nil && (got.Remaining() != limit-first-n || got.Head() != start) {
			t.Fatal(r, start, n, got, want, e)
		}
	})
}

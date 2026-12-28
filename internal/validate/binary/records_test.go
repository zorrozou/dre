package binary

import (
	"math"
	"math/rand/v2"
	"testing"
)

func TestMemberLimits(t *testing.T) {
	r := rand.New(rand.NewPCG(525, 867))
	for n := 0; n < 80; n++ {
		m := memberLimits{starts: make([]int64, n)}
		want := make([]int64, n)
		for i := range m.starts {
			m.starts[i] = math.MaxInt64 - 1000 + int64(i*7)
			want[i] = math.MaxInt64
		}
		for range 160 {
			a := int64(math.MaxInt64-1100) + r.Int64N(800)
			b := a + r.Int64N(300)
			m.include(a, b)
			for i, at := range m.starts {
				if at >= a && at < b {
					want[i] = min(want[i], b)
				}
				if m.end(at, math.MaxInt64) != want[i] || m.end(at, at+1) != at+1 {
					t.Fatal(n, i, a, b, m.end(at, math.MaxInt64), want[i])
				}
			}
		}
	}
}

package cluster_test

import (
	g "github.com/zorrozou/dre/pkg/cluster"
	"math"
	"testing"
)

func TestFieldLimits(t *testing.T) {
	raw := make([]byte, 12)
	for _, x := range []struct {
		at    uint64
		width int
		order g.Order
	}{{0, 0, g.LSB0}, {0, 65, g.LSB0}, {0, 1, 0}, {math.MaxUint64, 8, g.LSB0}, {95, 2, g.MSB0}, {96, 1, g.LSB0}} {
		if _, e := g.ExtractBits(raw, x.at, x.width, x.order); e == nil {
			t.Fatal(x)
		}
	}
}
func FuzzExtractBits(fz *testing.F) {
	fz.Add([]byte("bits and 9 bytes"), uint16(5), uint8(63))
	fz.Fuzz(func(t *testing.T, b []byte, start uint16, w uint8) {
		if len(b) == 0 || len(b) > 512 {
			return
		}
		pos, n := int(start)%(len(b)*8), int(w%64)+1
		for _, order := range []g.Order{g.LSB0, g.MSB0} {
			got, e := g.ExtractBits(b, uint64(pos), n, order)
			if pos+n > len(b)*8 {
				if e == nil {
					t.Fatal(pos, n)
				}
				continue
			}
			var want uint64
			for i := 0; i < n; i++ {
				at := i + pos
				if order == g.LSB0 {
					want |= uint64((b[at/8]>>(at%8))&1) << i
				} else {
					want = 2*want + uint64((b[at/8]>>(7-at%8))&1)
				}
			}
			if e != nil || got != want {
				t.Fatal(got, want, e)
			}
		}
	})
}

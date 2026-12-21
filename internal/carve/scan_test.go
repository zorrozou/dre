package carve_test

import (
	"bytes"
	"context"
	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/testkit"
	"testing"
)

func TestWindowIndependence(t *testing.T) {
	for _, pos := range []int{0, 1, 3, 4093, 4094, 4095, 4096} {
		data := append(make([]byte, pos), testkit.Envelope(4272)...)
		for _, chunk := range []int64{1, 2, 3, 4, 17, 511, 4096, 8192} {
			for _, gapped := range []bool{false, true} {
				n := int64(len(data))
				var gaps []c.Span
				if gapped {
					gaps = []c.Span{{Offset: int64(pos + 2), Length: 1}}
				}
				s, err := content.NewSource(bytes.NewReader(data), "a", c.ViewDescriptor{ID: "d", Read: c.Span{Length: n}}, gaps, chunk, 0)
				if err != nil {
					t.Fatal(err)
				}
				ds, _ := driver.Select(nil)
				var heads, feet []int64
				for off := int64(0); off < n; off += 4096 {
					r, e := carve.Batch(context.Background(), s, c.Span{Offset: off, Length: min(n-off, 4096)}, 32, ds...)
					if e != nil {
						t.Fatal(e)
					}
					heads = append(heads, r.Groups[0].Headers...)
					feet = append(feet, r.Groups[0].Footers...)
				}
				if len(feet) != 1 || feet[0] != n-16 || (!gapped && (len(heads) != 1 || heads[0] != int64(pos))) || (gapped && len(heads) != 0) {
					t.Fatal(pos, chunk, gapped, heads, feet)
				}
			}
		}
	}
}

package cluster

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestVersionedGroups(t *testing.T) {
	raw := make([]byte, 5120)
	raw[27] = 0x83
	raw[28] = 0xbe
	raw[29] = 0x79
	view := source(t, raw, []f.Span{{Offset: 28, Length: 1}})
	area := f.Span{Offset: 4096, Length: 48 * 7}
	for _, order := range []Order{MSB0, LSB0} {
		bits, e := NewTable(view, f.Span{Offset: 27, Length: 3}, 1, order)
		if e != nil {
			t.Fatal(e)
		}
		for _, width := range []uint64{1, 2, 3, 4, 6, 8, 12, 24} {
			pages, e := NewPairTable(view, area, 7, width, bits)
			if e != nil {
				t.Fatal(e)
			}
			for i := range 24 {
				p, e := pages.Select(t.Context(), uint64(i))
				if i >= 8 && i < 16 {
					if !errors.Is(e, f.ErrGap) || p != (PairPage{}) {
						t.Fatal(p, e)
					}
					continue
				}
				if e != nil {
					t.Fatal(e)
				}
				version := bitsOracle(raw[27:], 1, i, order)
				want := int64(i) + int64(i/int(width))*int64(width) + int64(width*version)
				if p.Index != uint64(i) || p.Bit != i%8 || p.Selector.Offset != int64(27+i/8) || p.Bytes != (f.Span{Offset: 4096 + want*7, Length: 7}) || uint64(p.Copy) != version {
					t.Fatal(order, width, i, p)
				}
			}
			if _, e := pages.Select(t.Context(), 24); !errors.Is(e, f.ErrRange) {
				t.Fatal(e)
			}
			ctx, stop := context.WithCancel(t.Context())
			stop()
			if _, e := pages.Select(ctx, 0); !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
		}
		for _, x := range []struct{ length, unit, group int64 }{{48, 0, 2}, {48, 1, 0}, {48, 1, 5}, {47, 1, 1}, {50, 1, 1}, {48, 5, 1}, {2048, 1, 1}} {
			if _, e := NewPairTable(view, f.Span{Offset: 4096, Length: x.length}, x.unit, uint64(x.group), bits); !errors.Is(e, f.ErrRange) {
				t.Fatal(e, x)
			}
		}
	}
}

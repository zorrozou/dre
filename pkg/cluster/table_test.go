package cluster

import (
	"bytes"
	"context"
	"errors"
	"math"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func source(t *testing.T, raw []byte, gaps []f.Span) f.View {
	t.Helper()
	v, e := f.ReaderView("v", "1", bytes.NewReader(raw), int64(len(raw)), gaps)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func bitsOracle(data []byte, width, index int, order Order) uint64 {
	var want uint64
	for b := 0; b < width; b++ {
		bit := index*width + b
		at, shift := bit%8, b
		if order == MSB0 {
			at, shift = 7-at, width-1-b
		}
		if data[bit/8]&(1<<uint(at)) != 0 {
			want |= uint64(1) << uint(shift)
		}
	}
	return want
}
func TestPackedWidths(t *testing.T) {
	raw := make([]byte, 8712)
	for i := range raw {
		raw[i] = byte((i * 113) ^ ((i >> 4) + 3))
	}
	area := f.Span{Offset: 71, Length: 8563}
	view := source(t, raw, nil)
	for _, order := range []Order{LSB0, MSB0} {
		for width := 1; width <= 64; width++ {
			table, e := NewTable(view, area, width, order)
			if e != nil {
				t.Fatal(e)
			}
			n := int(area.Length) * 8 / width
			for i := 0; i < n; i++ {
				got, e := table.At(t.Context(), uint64(i))
				want := bitsOracle(raw[area.Offset:area.End()], width, i, order)
				if e != nil || got != want {
					t.Fatalf("order %d width %d index %d got %x want %x err %v", order, width, i, got, want, e)
				}
			}
			for _, bad := range []uint64{uint64(n), math.MaxUint64 - 1, math.MaxUint64} {
				if _, e := table.At(t.Context(), bad); !errors.Is(e, f.ErrRange) {
					t.Fatal(width, bad, e)
				}
			}
		}
	}
}
func TestBitLossScope(t *testing.T) {
	raw := bytes.Repeat([]byte{0xfa}, 9100)
	area := f.Span{Offset: 3, Length: 9021}
	view := source(t, raw, []f.Span{{Offset: 4099, Length: 1}})
	table, e := NewTable(view, area, 12, LSB0)
	if e != nil {
		t.Fatal(e)
	}
	// Even index 2730 starts at 4095 and the odd entry starts at
	// 4096. Both share the very same missing byte across a cache boundary.
	for i := uint64(2728); i < 2734; i++ {
		got, err := table.At(t.Context(), i)
		if i == 2730 || i == 2731 {
			if !errors.Is(err, f.ErrGap) {
				t.Fatal(i, err)
			}
		} else if err != nil || got != bitsOracle(raw[3:], 12, int(i), LSB0) {
			t.Fatal(i, got, err)
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := table.At(ctx, 2732); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, test := range []struct {
		span f.Span
		w    int
		o    Order
	}{{area, 0, LSB0}, {area, 65, LSB0}, {area, 1, 0}, {f.Span{Length: 9999}, 8, LSB0}} {
		if _, err := NewTable(view, test.span, test.w, test.o); !errors.Is(err, f.ErrRange) {
			t.Fatal(test)
		}
	}
	var wg sync.WaitGroup
	for x := 0; x < 8; x++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				at := uint64((i%3)*2735 + x)
				if _, err := table.At(t.Context(), at); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
func TestFieldArithmetic(t *testing.T) {
	tbl := Table{area: f.Span{Length: math.MaxInt64}, width: 1}
	w, skip, err := tbl.Field(math.MaxUint64)
	if err != nil || w.Offset != 1<<61-1 || w.Length != 1 || skip != 7 {
		t.Fatal(w, skip, err)
	}
	tbl.width = 4
	if _, _, err = tbl.Field(math.MaxUint64); !errors.Is(err, f.ErrRange) {
		t.Fatal(err)
	}
}

func FuzzPacked(t *testing.F) {
	t.Add([]byte{255, 15, 0, 1}, uint8(12), uint16(1), true)
	t.Fuzz(func(t *testing.T, raw []byte, width uint8, index uint16, lsb bool) {
		if width == 0 || width > 64 || len(raw) == 0 || len(raw) > 8192 {
			return
		}
		order := MSB0
		if lsb {
			order = LSB0
		}
		table, err := NewTable(source(t, raw, nil), f.Span{Length: int64(len(raw))}, int(width), order)
		if err != nil {
			t.Fatal(err)
		}
		got, e := table.At(t.Context(), uint64(index))
		if (int(index)+1)*int(width) > len(raw)*8 {
			if !errors.Is(e, f.ErrRange) {
				t.Fatal(e)
			}
		} else if e != nil || got != bitsOracle(raw, int(width), int(index), order) {
			t.Fatal(width, index, e)
		}
	})
}

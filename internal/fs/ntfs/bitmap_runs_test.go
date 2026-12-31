package ntfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func compareBitmapWalk(t *testing.T, data []byte, off, n, unit int64, missing int64, incomplete bool) {
	t.Helper()
	ctx := t.Context()
	grid := f.Span{Length: int64(len(data)) * 8 * unit}
	q := u.Query{Member: "data", Span: f.Span{Offset: off, Length: n}}
	var gaps []f.Span
	if missing >= 0 {
		gaps = []f.Span{{Offset: missing, Length: 1}}
	}
	v, e := f.ReaderView("bitmap", "1", bytes.NewReader(data), int64(len(data)), gaps)
	if e != nil {
		t.Fatal(e)
	}
	d := disk{geometry: geometry{cluster: unit}, allocated: bitmap{view: v}}
	if incomplete {
		d.unknownMetadata = 1
	}
	// Deliberately include adjacent, nested, overlapping, unsorted and
	// partial boundary records. A metadata byte claims its full cluster.
	d.system = reservedRanges{{Offset: 6*unit + 5, Length: unit}, {Offset: 2 * unit, Length: 3 * unit}, {Offset: unit * 3, Length: unit}, {Offset: grid.Length - unit, Length: unit - 7}}
	d.lists = reservedRanges{{Offset: 5 * unit, Length: unit}, {Offset: grid.Length / 2, Length: 1}, {Offset: 4 * unit, Length: unit + 4}}
	var got, want []u.Observation
	emit := func(s u.Observation) error { got = append(got, s); return nil }
	e = d.bitmapAllocation(ctx, q, grid, "test", emit)
	if e != nil {
		t.Fatal(e)
	}
	e = q.Units(ctx, grid, unit, "test", func(i int64) (u.Kind, error) {
		if i/8 == missing {
			return u.Unknown, nil
		}
		if data[i/8]&(1<<(i%8)) != 0 {
			return u.Used, nil
		}
		if incomplete || i == 0 {
			return u.Unknown, nil
		}
		for _, ranges := range []reservedRanges{d.lists, d.system} {
			for _, w := range ranges {
				if w.Offset < (i+1)*unit && w.End() > i*unit {
					return u.Unknown, nil
				}
			}
		}
		return u.Free, nil
	}, func(s u.Observation) error { want = append(want, s); return nil })
	if e != nil || !slices.Equal(got, want) {
		t.Fatalf("q=%+v unit=%d gap=%d records got=%d want=%d err=%v", q, unit, missing, len(got), len(want), e)
	}
}

func TestBitmapWalkEquivalence(t *testing.T) {
	count := 0
	for _, data := range [][]byte{bytes.Repeat([]byte{0}, 8205), bytes.Repeat([]byte{255}, 8205), bytes.Repeat([]byte{0xaa}, 8205), bytes.Repeat([]byte{0x0c, 0x7f, 0x08}, 2735)} {
		for _, unit := range []int64{512, 4096, 65536, 2 << 20} {
			for _, missing := range []int64{-1, 0, 4095, 4096, 8204} {
				for _, incomplete := range []bool{true, false} {
					for _, point := range []int64{0, 1, 5, 7, 9, 4096 * 8, 8192 * 8, int64(len(data)) * 8} {
						compareBitmapWalk(t, data, max(int64(0), point*unit-31), unit*19+59, unit, missing, incomplete)
						count++
					}
				}
			}
		}
		compareBitmapWalk(t, data, 0, int64(len(data))*8*4096, 4096, 4096, false)
		count++
	}
	fmt.Println("IO01g equivalence", count)
}

func FuzzBitmapWalk(fz *testing.F) {
	fz.Add([]byte{0, 128, 128, 1}, uint16(0), uint16(4096), uint8(0), uint16(13), false)
	fz.Add([]byte{0, 0, 0}, uint16(512), uint16(8191), uint8(5), uint16(1), true)
	fz.Fuzz(func(t *testing.T, b []byte, off, n uint16, shift uint8, gap uint16, incomplete bool) {
		if len(b) == 0 || len(b) > 1024 {
			return
		}
		unit := int64(512) << uint(shift%13)
		first := int64(off) * unit / 31 % (int64(len(b)) * 8 * unit)
		compareBitmapWalk(t, b, first, (int64(n)+1)*unit/257+1, unit, int64(gap)%(int64(len(b))+1)-1, incomplete)
	})
}

func TestBitmapWalkLimits(t *testing.T) {
	raw := []byte{1, 0xff, 4}
	v, e := f.ReaderView("bitmap", "1", bytes.NewReader(raw), int64(len(raw)), nil)
	if e != nil {
		t.Fatal(e)
	}
	d := disk{geometry: geometry{cluster: 4096}, allocated: bitmap{view: v}}
	ctx := t.Context()
	q := u.Query{Member: "data", Span: f.Span{Length: 24 * d.cluster}}
	stop := errors.New("test stop")
	calls := 0
	visitor := func(u.Observation) error { calls++; return stop }
	if e := d.bitmapAllocation(ctx, q, q.Span, "map", visitor); !errors.Is(e, stop) || calls != 1 {
		t.Fatal(calls, e)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if e := d.bitmapAllocation(stopped, q, q.Span, "map", visitor); !errors.Is(e, context.Canceled) || calls != 1 {
		t.Fatal(calls, e)
	}
	large := u.Query{Member: "data", Span: f.Span{Length: (packedClusterLimit + 1) * d.cluster}}
	if e := d.bitmapAllocation(ctx, large, large.Span, "map", visitor); !errors.Is(e, f.ErrBudget) || calls != 1 {
		t.Fatal(calls, e)
	}
	if e := d.bitmapAllocation(ctx, large, q.Span, "map", visitor); !errors.Is(e, stop) || calls != 2 {
		t.Fatal(calls, e)
	}
	if e := d.bitmapAllocation(ctx, q, large.Span, "map", visitor); !errors.Is(e, stop) || calls != 3 {
		t.Fatal(calls, e)
	}
	// A clipped high offset cannot be rebased to the start of a short bitmap.
	far := u.Query{Member: "data", Span: f.Span{Offset: large.Length - 19, Length: 19}}
	if e := d.bitmapAllocation(ctx, far, large.Span, "map", visitor); !errors.Is(e, f.ErrRange) || calls != 3 {
		t.Fatal(calls, e)
	}
	d.system = reservedRanges{{Offset: math.MaxInt64 - 1, Length: 18}}
	if e := d.bitmapAllocation(ctx, q, q.Span, "map", visitor); !errors.Is(e, f.ErrCorrupt) || calls != 3 {
		t.Fatal(calls, e)
	}
	fmt.Println("IO01g limits", 7, calls)
}

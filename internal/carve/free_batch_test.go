package carve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func checkBatches(t *testing.T, data, flags []byte, width int64) int {
	t.Helper()
	const base = 513
	d := make(scanMap, len(data))
	var gaps []c.Span
	for i := range d {
		d[i] = flags[i%len(flags)] & 7
		if d[i]&4 != 0 {
			gaps = AddGap(gaps, c.Span{Offset: int64(i) + base, Length: 1})
		}
	}
	x := d.index(t)
	bound := c.Span{Offset: base, Length: int64(len(d))}
	compare := func(merge bool) (Markers, int) {
		src := &checkedReader{t, base, d, *bytes.NewReader(append(make([]byte, base), data...))}
		v, e := content.NewSource(src, "source", c.ViewDescriptor{ID: "view", Version: "v", Read: bound}, gaps, 7, 0)
		if e != nil {
			t.Fatal(e)
		}
		var m Markers
		steps := 0
		for at := bound.Offset; at < bound.End(); {
			end := min(at+width, bound.End())
			if merge {
				stop, e := FreeBatchEnd(x, bound, at, width)
				if e != nil || stop < end || stop > bound.End() || stop != bound.End() && (stop-at)%width != 0 {
					t.Fatal(at, stop, end, e)
				}
				if stop > end {
					for _, b := range d[at-base : stop-base] {
						if b&3 == 0 {
							t.Fatal("skipped eligible byte")
						}
					}
				}
				end = stop
			}
			w := c.Span{Offset: at, Length: end - at}
			if e := m.ExtendFree(t.Context(), v, w, 4*len(data), scanRequest, x, scanLiteral); e != nil {
				t.Fatal(e)
			}
			at = end
			steps++
		}
		return m, steps
	}
	a, total := compare(false)
	b, count := compare(true)
	if !reflect.DeepEqual(a, b) || count > total {
		t.Fatal(a, b, count, total)
	}
	return count
}

type wideMap struct {
	scanMap
	positions []u.Observation
}

func (d wideMap) Allocation(_ context.Context, _ f.Volume, _ f.Probe, _ u.Query, emit func(u.Observation) error) error {
	for _, r := range d.positions {
		if e := emit(r); e != nil {
			return e
		}
	}
	return nil
}

func TestFreeBatchEnd(t *testing.T) {
	raw := []byte("ABCZ012ABCDEFAB-CDEABCZXYABCDEXYABCZXY")
	n := 0
	for _, flags := range [][]byte{{0}, {1}, {2}, {3}, {4}, {5, 6, 7}, {0, 0, 0, 1, 1, 1, 1, 1, 1, 1, 0, 0, 0, 2, 4, 2, 2, 2, 2, 2, 2, 0, 0, 0}} {
		for k := int64(1); k <= int64(len(raw)); k++ {
			got := checkBatches(t, raw, flags, k)
			if (flags[0]&3) != 0 && got != 1 {
				t.Fatal("excluded tail", got)
			}
			n++
		}
	}
	bound := c.Span{Offset: math.MaxInt64 - 9, Length: 9}
	x := scanMap{1, 1, 1, 1, 1, 1, 1, 0, 1}.index(t)
	for _, tc := range []struct {
		m           *u.FreeRanges
		w           c.Span
		start, step int64
	}{
		{nil, bound, bound.Offset, 1}, {x, c.Span{}, 0, 1}, {x, c.Span{Length: 8}, 0, 1}, {x, bound, 0, 1}, {x, bound, bound.End(), 1}, {x, bound, bound.Offset, 0},
	} {
		if _, e := FreeBatchEnd(tc.m, tc.w, tc.start, tc.step); !errors.Is(e, c.ErrRange) {
			t.Fatal(tc, e)
		}
	}
	for _, s := range []int64{1, 2, 3, 4, 7, 8, 9, math.MaxInt64} {
		want := s
		if s <= 7 {
			want = 7 / s * s
		}
		if end, e := FreeBatchEnd(x, bound, bound.Offset, s); e != nil || end != bound.Offset+min(want, int64(9)) {
			t.Fatal(s, end, e)
		}
	}
	fmt.Println("IO01e boundaries", n, 6, 8)
}

func TestFreeBatchWide(t *testing.T) {
	const size = int64(12 << 40)
	const base = math.MaxInt64 - size
	bound := c.Span{Offset: base, Length: size}
	view, e := f.ReaderView("raw", "v", bytes.NewReader(nil), size, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("v", "a", []f.Member{{ID: "data", Role: "data", Size: size, Version: "v", View: view}})
	if e != nil {
		t.Fatal(e)
	}
	at := int64(0)
	d := wideMap{}
	for i, n := range []int64{3 << 40, BatchBytes, 6 << 40, BatchBytes, 3<<40 - 2*BatchBytes} {
		kind := u.Used
		if i%2 != 0 {
			kind = u.Free
		}
		d.positions = append(d.positions, u.Observation{Span: f.Span{Offset: at, Length: n}, Kind: kind, Confirmed: true, Source: "test"})
		at += n
	}
	p, _ := d.Probe(t.Context(), v)
	x, e := u.CollectFreeRanges(t.Context(), d, v, p, u.Query{Member: "data", Span: c.Span{Length: size}}, len(d.positions))
	if e != nil {
		t.Fatal(e)
	}
	cursor := bound.Offset
	for _, r := range d.positions {
		end, e := FreeBatchEnd(x, bound, cursor, BatchBytes)
		if e != nil || end != cursor+r.Length {
			t.Fatal(end, cursor, r, e)
		}
		cursor = end
	}
	if cursor != math.MaxInt64 {
		t.Fatal(cursor)
	}
	fmt.Println("IO01e model", size/BatchBytes, len(d.positions), x.Stats().FreeBytes)
}

func FuzzFreeBatchEnd(fz *testing.F) {
	fz.Add([]byte("ABCDEXYABCZXY"), []byte{1, 1, 0, 0, 0, 0, 0, 1, 2, 2, 4, 5}, uint8(3))
	fz.Add([]byte("CDEABCXY"), []byte{1}, uint8(1))
	fz.Fuzz(func(t *testing.T, raw, d []byte, n uint8) {
		if len(raw) == 0 || len(d) == 0 || len(raw) > 128 || len(d) > 128 {
			return
		}
		checkBatches(t, raw, d, int64(n)+1)
	})
}

package cluster

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Check the output against single-bit indexing independent of Bitmap.Walk
// and At. The gap list is expressed in the original source coordinates.
func bitOracleRuns(t *testing.T, table *Table, raw []byte, gaps []f.Span, first, n int64) int {
	t.Helper()
	ctx := t.Context()
	var want []BitRun
	for i := first; i < first+n; i++ {
		pos := table.area.Offset + i/8
		known := true
		for _, gap := range gaps {
			if pos >= gap.Offset && pos < gap.End() {
				known = false
				break
			}
		}
		bit := i % 8
		if table.order == MSB0 {
			bit = 7 - bit
		}
		set := known && raw[pos]&(1<<bit) != 0
		if len(want) > 0 && want[len(want)-1].Known == known && want[len(want)-1].Set == set {
			want[len(want)-1].Count++
		} else {
			want = append(want, BitRun{i, 1, set, known})
		}
	}
	var got []BitRun
	e := table.WalkBits(ctx, first, n, len(want), func(b BitRun) error {
		got = append(got, b)
		return nil
	})
	if e != nil || !slices.Equal(got, want) {
		t.Fatalf("first=%d n=%d got=%d want=%d err=%v", first, n, len(got), len(want), e)
	}
	if len(want) > 1 {
		seen := 0
		e = table.WalkBits(ctx, first, n, len(want)-1, func(b BitRun) error { seen++; return nil })
		if !errors.Is(e, f.ErrBudget) || seen != len(want)-1 {
			t.Fatal("budget", seen, len(want), e)
		}
	}
	return len(want)
}

func TestBitRunsEdges(t *testing.T) {
	raw := make([]byte, 3*pageBytes+71)
	for i := range raw {
		if i%101 < 37 || i > 4000 && i < 4230 {
			raw[i] = byte((i*31 + 73) % 256)
		}
	}
	clear(raw[2*pageBytes-96 : 2*pageBytes+116])
	count := 0
	for _, order := range []Order{LSB0, MSB0} {
		for _, gaps := range [][]f.Span{nil, {{Offset: 9, Length: 1}, {Offset: 4103, Length: 6}, {Offset: 8199, Length: 2}, {Offset: int64(len(raw)) - 9, Length: 1}}, {{Offset: 13, Length: 2*pageBytes + 27}}} {
			area := f.Span{Offset: 9, Length: int64(len(raw)) - 17}
			a, e := NewTable(source(t, raw, gaps), area, 1, order)
			if e != nil {
				t.Fatal(e)
			}
			total := area.Length * 8
			for _, point := range []int64{0, 8, 64, pageBytes * 8, 2 * pageBytes * 8, total} {
				for _, shift := range []int64{-65, -8, -7, -1, 0, 1, 3, 7, 8, 63} {
					first := max(int64(0), min(total-1, point+shift))
					for _, size := range []int64{1, 7, 8, 9, 63, 64, 65, 521} {
						bitOracleRuns(t, a, raw, gaps, first, min(size, total-first))
						count++
					}
				}
			}
			bitOracleRuns(t, a, raw, gaps, 0, total)
			bitOracleRuns(t, a, raw, gaps, 5, total-9)
			count += 2
		}
	}
	fmt.Println("IO01f edges", count)
}

func FuzzBitRuns(fz *testing.F) {
	fz.Add([]byte{0, 255, 3, 1, 7, 0, 128}, uint16(8), uint16(1), uint16(0), uint16(3), false)
	fz.Add(bytes.Repeat([]byte{0x35}, 4101), uint16(32758), uint16(40), uint16(4095), uint16(1), true)
	fz.Fuzz(func(t *testing.T, b []byte, start, span, hole, lost uint16, reverse bool) {
		if len(b) < 1 || len(b) > 8193 {
			return
		}
		var gaps []f.Span
		if lost != 0 {
			at := int(hole) % len(b)
			gaps = []f.Span{{Offset: int64(at), Length: min(int64(lost), int64(len(b)-at))}}
		}
		order := LSB0
		if reverse {
			order = MSB0
		}
		table, e := NewTable(source(t, b, gaps), f.Span{Length: int64(len(b))}, 1, order)
		if e != nil {
			t.Fatal(e)
		}
		n := int64(len(b)) * 8
		first := int64(start) % n
		bitOracleRuns(t, table, b, gaps, first, min(n-first, int64(span)+1))
	})
}

func TestBitRunsFailure(t *testing.T) {
	ctx := t.Context()
	raw := bytes.Repeat([]byte{0x80, 0x01}, pageBytes+8)
	a, e := NewTable(source(t, raw, nil), f.Span{Length: int64(len(raw))}, 1, LSB0)
	if e != nil {
		t.Fatal(e)
	}
	noop := func(BitRun) error { return nil }
	for _, c := range [][3]int64{{-1, 5, 9}, {0, 0, 1}, {1, -1, 1}, {0, 2, 0}, {0, 2, -1}, {0, int64(len(raw))*8 + 1, 88}, {math.MaxInt64 - 1, 2, 2}} {
		if e := a.WalkBits(ctx, c[0], c[1], int(c[2]), noop); !errors.Is(e, f.ErrRange) {
			t.Fatal(c, e)
		}
	}
	other, _ := NewTable(a.src, a.area, 2, MSB0)
	for _, bad := range []*Table{nil, {}, other} {
		if e := bad.WalkBits(ctx, 0, 1, 1, noop); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
	}
	if e := a.WalkBits(ctx, 0, 1, 1, nil); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	stop := errors.New("stop")
	visited := 0
	e = a.WalkBits(ctx, 0, 129, 200, func(BitRun) error {
		visited++
		if visited == 3 {
			return stop
		}
		return nil
	})
	if !errors.Is(e, stop) || visited != 3 {
		t.Fatal(e, visited)
	}
	stopped, cancel := context.WithCancel(ctx)
	visited = 0
	e = a.WalkBits(stopped, 0, 2, 2, func(BitRun) error { cancel(); visited++; return nil })
	if !errors.Is(e, context.Canceled) || visited != 1 {
		t.Fatal(e, visited)
	}
	if e := a.WalkBits(stopped, 0, 2, 2, noop); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	// Reenter and evict the page while results from its snapshot are in flight.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			pos := int64(i * pageBytes)
			calls := 0
			e := a.WalkBits(ctx, pos, 4096, 4096, func(r BitRun) error {
				v, err := a.At(ctx, uint64((r.First+pageBytes*8)%(int64(len(raw))*8)))
				if err != nil || (v == 1) != r.Set || !r.Known || pos != r.First {
					t.Errorf("reentry %+v %d %v", r, v, err)
				}
				pos += r.Count
				calls++
				return nil
			})
			if e != nil || pos != int64(i*pageBytes+4096) || calls != 513 {
				t.Errorf("walk %v %d %d", e, pos, calls)
			}
		}(i)
	}
	wg.Wait()
	fmt.Println("IO01f safety", 11, 3, 2, 8, 513)
}

type logicalBits struct {
	bad          int64
	reads, total int64
}

func (r *logicalBits) ReadAt(b []byte, off int64) (int, error) {
	if off == r.bad {
		return 0, f.ErrCorrupt
	}
	r.reads++
	r.total += int64(len(b))
	// Every page is uniformly clear except the first byte. This reader
	// materializes neither the logical volume nor its packed table.
	clear(b)
	if off == 0 {
		b[0] = 0xe0
	}
	return len(b), nil
}

type faultBits struct {
	f.View
	fail bool
}

func (v *faultBits) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	if v.fail && w.Offset == pageBytes {
		return f.ErrCorrupt
	}
	return v.View.Read(ctx, w, emit)
}

func TestBitRunsLarge(t *testing.T) {
	if testing.Short() {
		t.Skip("large logical test")
	}
	ctx := t.Context()
	const disk int64 = 12 << 40
	const count = disk / 4096
	const n = count / 8
	r := &logicalBits{bad: -1}
	v, e := f.ReaderView("v", "1", r, n, nil)
	if e != nil {
		t.Fatal(e)
	}
	a, e := NewTable(v, f.Span{Length: n}, 1, LSB0)
	if e != nil {
		t.Fatal(e)
	}
	var got []BitRun
	save := func(b BitRun) error { got = append(got, b); return nil }
	start := time.Now()
	e = a.WalkBits(ctx, 0, count, 3, save)
	elapsed := time.Since(start)
	if e != nil || !slices.Equal(got, []BitRun{{0, 5, false, true}, {5, 3, true, true}, {8, count - 8, false, true}}) || r.total != n || r.reads != n/pageBytes {
		t.Fatal(e, got, r.total, r.reads)
	}
	fmt.Println("IO01f address", count, n, r.reads, len(got))
	fmt.Println("packed table traversal", elapsed)
	// Last addressable byte of a view and a bit range at the signed limit.
	far := &logicalBits{bad: -1}
	v, e = f.ReaderView("far", "1", far, math.MaxInt64, nil)
	if e != nil {
		t.Fatal(e)
	}
	for i, w := range []f.Span{{Offset: math.MaxInt64 - 13, Length: 13}, {Length: math.MaxInt64}} {
		a, e := NewTable(v, w, 1, LSB0)
		if e != nil {
			t.Fatal(e)
		}
		last := int64(math.MaxInt64)
		if i == 0 {
			last = w.Length * 8
		}
		got = nil
		e = a.WalkBits(ctx, last-71, 71, 1, save)
		if e != nil || !slices.Equal(got, []BitRun{{last - 71, 71, false, true}}) {
			t.Fatal(i, got, e)
		}
	}
	// ReaderView localizes an underlying read failure to one unavailable sector.
	fault := &logicalBits{bad: pageBytes}
	v, e = f.ReaderView("fault", "1", fault, pageBytes*3, nil)
	if e != nil {
		t.Fatal(e)
	}
	a, e = NewTable(v, f.Span{Length: pageBytes * 3}, 1, LSB0)
	if e != nil {
		t.Fatal(e)
	}
	got = nil
	if e = a.WalkBits(ctx, 0, pageBytes*24, 10, save); e != nil || len(got) != 5 || got[3] != (BitRun{pageBytes * 8, 512 * 8, false, false}) {
		t.Fatal(e, got)
	}
	// Conversely a view-level error must invalidate any emitted prefix.
	underlying := &logicalBits{bad: -1}
	v, e = f.ReaderView("second", "1", underlying, pageBytes*3, nil)
	if e != nil {
		t.Fatal(e)
	}
	view := &faultBits{View: v, fail: true}
	a, e = NewTable(view, f.Span{Length: pageBytes * 3}, 1, LSB0)
	if e != nil {
		t.Fatal(e)
	}
	got = nil
	if e = a.WalkBits(ctx, 0, pageBytes*24, 10, save); !errors.Is(e, f.ErrCorrupt) || len(got) != 2 {
		t.Fatal(e, got)
	}
	view.fail = false
	got = nil
	if e = a.WalkBits(ctx, 0, pageBytes*24, 10, save); e != nil || len(got) != 3 {
		t.Fatal(e, got)
	}
	fmt.Println("IO01f limits", 2, 1, len(got))
}

// Isolate CPU and allocation traffic using the same one-mebibyte
// immutable source. The checks prevent discarding intermediate work.
func BenchmarkBitRuns(b *testing.B) {
	const num int64 = 8 << 20
	for _, shape := range []string{"blocks", "alternating"} {
		data := make([]byte, num/8)
		for i := range data {
			if shape == "blocks" {
				if i%8192 < 4096 {
					data[i] = 0xff
				}
			} else {
				data[i] = 0x55
			}
		}
		for _, mode := range []string{"single", "walk"} {
			b.Run(shape+"/"+mode, func(b *testing.B) {
				v, e := f.ReaderView("test", "1", bytes.NewReader(data), int64(len(data)), nil)
				if e != nil {
					b.Fatal(e)
				}
				a, e := NewTable(v, f.Span{Length: int64(len(data))}, 1, LSB0)
				if e != nil {
					b.Fatal(e)
				}
				ctx := b.Context()
				b.ReportAllocs()
				b.SetBytes(int64(len(data)))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var ones, total, runs int64
					if mode == "walk" {
						e := a.WalkBits(ctx, 0, num, int(num), func(r BitRun) error {
							if !r.Known || r.First != total {
								b.Fatal(r)
							}
							if r.Set {
								ones += r.Count
							}
							total += r.Count
							runs++
							return nil
						})
						if e != nil {
							b.Fatal(e)
						}
					} else {
						var prev uint64
						for j := uint64(0); j < uint64(num); j++ {
							bit, e := a.At(ctx, j)
							if e != nil {
								b.Fatal(e)
							}
							if j == 0 || bit != prev {
								runs++
							}
							prev = bit
							ones += int64(bit)
							total++
						}
					}
					if ones != num/2 || total != num || (shape == "blocks" && runs != 256) || (shape == "alternating" && runs != num) {
						b.Fatal(ones, total, runs)
					}
				}
			})
		}
	}
}

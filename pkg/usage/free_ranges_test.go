package usage_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestFreeRanges(t *testing.T) {
	base := int64(math.MaxInt64 - 79)
	q := u.Query{Member: "data", Span: f.Span{Offset: base, Length: 79}}
	v := partitionVolume(t, math.MaxInt64)
	ctx := t.Context()
	g := exactGuard{probe: probe{obs: []u.Observation{
		part(base, 11, u.Free), part(base+11, 1, u.Free), part(base+12, 1, u.Shared), part(base+13, 1, u.Free),
		part(base+14, 3, u.Reserved), part(base+17, 5, u.Unknown), part(base+22, 20, u.Free),
		part(base+42, 36, u.Used), part(base+78, 1, u.Free),
	}}}
	g.obs[3].Confirmed = false
	p, _ := g.Probe(ctx, v)
	x, e := u.CollectFreeRanges(ctx, g, v, p, q, 9)
	if e != nil {
		t.Fatal(e)
	}
	info := x.Stats()
	if info.Observations != 9 || info.FreeBytes != 33 || info.OccupiedBytes != 40 || info.UnknownBytes != 6 ||
		info.FreeRuns != 3 || info.Span != q.Span || len(info.EvidenceSHA256) != 64 {
		t.Fatal(info)
	}
	count := 0
	for lo := int64(0); lo <= q.Length; lo++ {
		want := min(lo, int64(12)) + min(int64(20), max(int64(0), lo-22)) + max(int64(0), lo-78)
		if n, e := x.Before(base + lo); e != nil || n != want {
			t.Fatal(lo, n, want, e)
		}
		for hi := lo + 1; hi <= q.Length; hi++ {
			var got, expect []f.Span
			for _, r := range [][2]int64{{0, 12}, {22, 42}, {78, 79}} {
				start, end := max(lo, r[0]), min(hi, r[1])
				if start < end {
					expect = append(expect, f.Span{Offset: base + start, Length: end - start})
				}
			}
			e = x.Walk(ctx, f.Span{Offset: base + lo, Length: hi - lo}, func(w f.Span) error { got = append(got, w); return nil })
			if e != nil || !slices.Equal(got, expect) {
				t.Fatal(lo, hi, got, expect, e)
			}
			count++
		}
	}
	stop, cancel := context.WithCancel(ctx)
	calls := 0
	e = x.Walk(stop, q.Span, func(w f.Span) error { cancel(); calls++; return nil })
	if !errors.Is(e, context.Canceled) || calls != 1 {
		t.Fatal(calls, e)
	}
	e = x.Walk(ctx, q.Span, func(w f.Span) error { calls++; return f.ErrGap })
	if !errors.Is(e, f.ErrGap) || calls != 2 {
		t.Fatal(calls, e)
	}
	for _, w := range []f.Span{{}, {Offset: base - 1, Length: 2}, {Offset: base, Length: 80}} {
		if e := x.Walk(ctx, w, func(f.Span) error { panic("range") }); !errors.Is(e, f.ErrRange) {
			t.Fatal(w, e)
		}
	}
	if _, e = x.Before(base - 1); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	if e = x.Walk(ctx, q.Span, nil); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	z := g
	z.obs = slices.Clone(g.obs)
	z.obs[7].Source = "different"
	other, e := u.CollectFreeRanges(ctx, z, v, p, q, 9)
	if e != nil || other.Stats().EvidenceSHA256 == info.EvidenceSHA256 {
		t.Fatal("omitted occupied evidence", e)
	}
	bad := p
	bad.VolumeID = "other"
	reject := func(c context.Context, d u.PartitionGuard, earlier f.Probe, n int) {
		if table, err := u.CollectFreeRanges(c, d, v, earlier, q, n); table != nil || err == nil {
			t.Fatal(table, err)
		}
	}
	reject(ctx, nil, p, 9)
	reject(ctx, g, bad, 9)
	reject(ctx, g, p, 8)
	reject(ctx, g, p, 1<<24+1)
	reject(stop, g, p, 9)
	for i := 0; i < 9; i++ {
		d := g
		d.obs = slices.Clone(g.obs)
		last := &d.obs[len(d.obs)-1]
		switch i {
		case 0:
			d.disabled = true
		case 1:
			d.refuse = true
		case 2:
			d.stop = f.ErrGap
		case 3:
			d.obs = d.obs[:8]
		case 4:
			last.Offset--
		case 5:
			last.Length++
		case 6:
			last.Source = ""
		case 7:
			last.Kind = u.Claimed
		case 8:
			d.obs = append(d.obs, *last)
		}
		reject(ctx, d, p, 10)
	}
	fmt.Println("FC07a.4 bounds", count, "windows", 14, "rejected", calls, "stops")
}

type alternatingGuard struct {
	exactGuard
	observations int
}

func (d alternatingGuard) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	for i := 0; i < d.observations; i++ {
		kind := u.Free
		if i%2 != 0 {
			kind = u.Used
		}
		if e := emit(part(int64(i)*4096, 4096, kind)); e != nil {
			return e
		}
	}
	return nil
}

func benchmarkTable(t testing.TB, n int) *u.FreeRanges {
	t.Helper()
	q := u.Query{Member: "data", Span: f.Span{Length: int64(n) * 4096}}
	v := partitionVolume(t, q.Length)
	d := alternatingGuard{observations: n}
	p, _ := d.Probe(t.Context(), v)
	x, e := u.CollectFreeRanges(t.Context(), d, v, p, q, n)
	if e != nil {
		t.Fatal(e)
	}
	return x
}

func TestFreeRangesScale(t *testing.T) {
	const n = 2500000
	x := benchmarkTable(t, n)
	s := x.Stats()
	if s.FreeRuns != n/2 || s.Observations != n || s.FreeBytes != n*2048 ||
		s.PackedBytes != n*2-(n/2+255)/256 || s.UnknownBytes != 0 || s.OccupiedBytes != s.FreeBytes {
		t.Fatal(s)
	}
	count := 0
	if e := x.Walk(t.Context(), s.Span, func(w f.Span) error {
		if w.Offset != int64(count)*8192 || w.Length != 4096 {
			t.Fatal(count, w)
		}
		count++
		return nil
	}); e != nil || count != s.FreeRuns {
		t.Fatal(e, count)
	}
	sum := func(n int64) int64 { return n/8192*4096 + min(n%8192, 4096) }
	var wg sync.WaitGroup
	for id := 0; id < 8; id++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 512; j++ {
				lo := int64(j*8+id) * 2375171 % s.Length
				hi := min(s.Length, lo+513521)
				before, e := x.Before(lo)
				if e != nil || before != sum(lo) {
					t.Error("seek", lo, e)
					return
				}
				var total int64
				e = x.Walk(t.Context(), f.Span{Offset: lo, Length: hi - lo}, func(w f.Span) error {
					if w.Offset < lo || w.End() > hi || w.Offset%8192+w.Length > 4096 {
						t.Error("outside", w)
					}
					total += w.Length
					return nil
				})
				if e != nil || total != sum(hi)-sum(lo) {
					t.Error("walk", lo, hi, total, e)
					return
				}
			}
		}()
	}
	wg.Wait()
	fmt.Println("FC07a.4 scale", s.Observations, s.FreeRuns, s.FreeBytes, s.PackedBytes, 4096)
}

func BenchmarkFreeRangeBuild(b *testing.B) {
	for b.Loop() {
		_ = benchmarkTable(b, 2500000)
	}
}
func BenchmarkFreeRangeSeek(b *testing.B) {
	x := benchmarkTable(b, 2500000)
	var off int64
	for b.Loop() {
		off = (off + 2375171) % x.Stats().Length
		if _, e := x.Before(off); e != nil {
			b.Fatal(e)
		}
	}
}

func FuzzFreeRangeWindows(fz *testing.F) {
	fz.Add([]byte{0, 5, 0, 4, 5, 8}, uint16(7), uint16(33))
	fz.Add([]byte{0}, uint16(0), uint16(0))
	fz.Add([]byte{7, 4}, uint16(0), uint16(100))
	fz.Fuzz(func(t *testing.T, data []byte, i, j uint16) {
		if len(data) == 0 || len(data) > 128 {
			return
		}
		ctx := t.Context()
		d := exactGuard{}
		kind := []u.Kind{u.Free, u.Used, u.Reserved, u.Shared, u.Unknown, u.Free}
		var model []bool
		for _, z := range data {
			r := part(int64(len(model)), int64(z%13)+1, kind[z%6])
			if z%6 == 5 {
				r.Confirmed = false
			}
			d.obs = append(d.obs, r)
			for k := int64(0); k < r.Length; k++ {
				model = append(model, z%6 == 0)
			}
		}
		v := partitionVolume(t, int64(len(model)))
		p, _ := d.Probe(ctx, v)
		q := u.Query{Member: "data", Span: f.Span{Length: int64(len(model))}}
		x, e := u.CollectFreeRanges(ctx, d, v, p, q, len(d.obs))
		if e != nil {
			t.Fatal(e)
		}
		lo, hi := int(i)%len(model), int(j)%len(model)
		if lo > hi {
			lo, hi = hi, lo
		}
		hi++
		out := make([]bool, len(model))
		last := -1
		e = x.Walk(ctx, f.Span{Offset: int64(lo), Length: int64(hi - lo)}, func(w f.Span) error {
			if int(w.Offset) < lo || int(w.Offset) <= last || int(w.End()) > hi {
				t.Fatal(w)
			}
			for k := w.Offset; k < w.End(); k++ {
				out[k] = true
			}
			last = int(w.End())
			return nil
		})
		start, a := x.Before(int64(lo))
		end, b := x.Before(int64(hi))
		if e != nil || a != nil || b != nil || !slices.Equal(model[lo:hi], out[lo:hi]) {
			t.Fatal(e, a, b)
		}
		var good int64
		for _, on := range model[lo:hi] {
			if on {
				good++
			}
		}
		if end-start != good {
			t.Fatal(start, end, good)
		}
	})
}

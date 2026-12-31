package usage_test

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestFreeNext(t *testing.T) {
	const base = int64(math.MaxInt64 - 79)
	ctx := t.Context()
	q := u.Query{Member: "data", Span: f.Span{Offset: base, Length: 79}}
	v := partitionVolume(t, math.MaxInt64)
	d := exactGuard{probe: probe{obs: []u.Observation{
		part(base, 11, u.Used), part(base+11, 1, u.Free), part(base+12, 1, u.Shared), part(base+13, 1, u.Free),
		part(base+14, 3, u.Reserved), part(base+17, 5, u.Unknown), part(base+22, 20, u.Free),
		part(base+42, 36, u.Used), part(base+78, 1, u.Free),
	}}}
	d.obs[3].Confirmed = false
	p, _ := d.Probe(ctx, v)
	x, e := u.CollectFreeRanges(ctx, d, v, p, q, 9)
	if e != nil {
		t.Fatal(e)
	}
	for i := int64(0); i <= 79; i++ {
		want := i
		switch {
		case i <= 11:
			want = 11
		case i < 22:
			want = 22
		case i >= 42 && i < 78:
			want = 78
		}
		if n, e := x.Next(base + i); e != nil || n != base+want {
			t.Fatal(i, n, want, e)
		}
	}
	for _, k := range []*u.FreeRanges{nil, {}, x} {
		if _, e := k.Next(base - 1); !errors.Is(e, f.ErrRange) {
			t.Fatal("bad range", e)
		}
	}
	x = benchmarkTable(t, 2048)
	if _, e := x.Next(x.Stats().End() + 1); !errors.Is(e, f.ErrRange) {
		t.Fatal("past end")
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 1024 {
				pos := int64(j*8+i) * 1024
				want := pos
				if pos%8192 >= 4096 {
					want = (pos/8192 + 1) * 8192
				}
				if n, e := x.Next(pos); e != nil || n != want {
					t.Error(pos, n, want, e)
					return
				}
			}
		}()
	}
	wg.Wait()
	fmt.Println("IO01e seek", 80, 4, 8192)
}

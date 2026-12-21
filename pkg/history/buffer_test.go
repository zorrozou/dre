package history

import (
	"bytes"
	"context"
	"errors"
	"math"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestBufferIsolation(t *testing.T) {
	ctx := context.Background()
	at := Stamp{Timeline: "a", Order: 0}
	p := []Patch{{at, 3, []byte("hi")}, {at, 0, []byte("abc")}}
	b, e := NewBuffer(ctx, at, 8, p)
	if e != nil || b.Stamp() != at || b.Size() != 8 {
		t.Fatal(e)
	}
	if p[0].Offset != 3 {
		t.Fatal("sorted caller's input")
	}
	p[0].Data[0]++
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			got, e := b.Read(ctx, f.Span{Offset: 1, Length: 4})
			if e != nil || string(got) != "bchi" {
				t.Error(got, e)
				return
			}
			got[0]++
		})
	}
	wg.Wait()
	for _, bad := range []Patch{
		{at, math.MaxInt64, []byte("x")}, {at, -1, []byte("bad")}, {at, 2, []byte("overlap")},
		{at, 3, nil}, {Stamp{Timeline: "b", Order: 0}, 3, []byte("x")}, {Stamp{Timeline: "a", Order: 1}, 3, []byte("x")},
	} {
		if _, e := NewBuffer(ctx, at, 8, []Patch{p[1], bad}); e == nil {
			t.Fatal("invalid patch", bad)
		}
	}
	for _, w := range []f.Span{{Offset: 0, Length: 0}, {Offset: 7, Length: 2}, {Offset: math.MaxInt64, Length: 3}} {
		if got, e := b.Read(ctx, w); got != nil || !errors.Is(e, f.ErrRange) {
			t.Fatal(got, e)
		}
	}
	if _, e := NewBuffer(ctx, at, (16<<20)+1, p); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	if _, e := NewBuffer(ctx, at, 8, make([]Patch, 8193)); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, e := NewBuffer(canceled, at, 8, p); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := b.Read(canceled, f.Span{Length: 1}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func FuzzBuffer(fz *testing.F) {
	fz.Add(uint64(0xff00), uint8(8), uint8(7))
	fz.Add(^uint64(0), uint8(0), uint8(63))
	fz.Fuzz(func(t *testing.T, mask uint64, offset, length uint8) {
		if mask == 0 {
			return
		}
		ref := make([]byte, 64)
		stamp := Stamp{Timeline: "image", Order: 1}
		var patches []Patch
		for i := 63; i >= 0; i-- {
			ref[i] = byte(i * 61)
			if mask>>i&1 == 1 {
				patches = append(patches, Patch{stamp, int64(i), ref[i : i+1]})
			}
		}
		ctx := context.Background()
		b, e := NewBuffer(ctx, stamp, 64, patches)
		if e != nil {
			t.Fatal(e)
		}
		a := int(offset) % 64
		end := a + 1 + int(length)%(64-a)
		possible := true
		for i := a; i < end; i++ {
			possible = possible && mask>>i&1 != 0
		}
		got, e := b.Read(ctx, f.Span{Offset: int64(a), Length: int64(end - a)})
		if possible {
			if e != nil || !bytes.Equal(got, ref[a:end]) {
				t.Fatal("field changed")
			}
		} else if got != nil || !errors.Is(e, f.ErrGap) {
			t.Fatal("gap filled")
		}
	})
}

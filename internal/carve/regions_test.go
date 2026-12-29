package carve_test

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func TestRegionLayout(t *testing.T) {
	const width = carve.BatchBytes
	for _, tc := range []struct {
		n, span int64
		count   int
	}{
		{0, 0, 0}, {-1, 0, 0}, {1, width, 1}, {width, width, 1}, {width + 1, width, 2},
		{128 << 30, width, 32768}, {(128 << 30) + 1, 2 * width, 16385},
		{1 << 40, 8 * width, 32768}, {math.MaxInt64, 1 << 48, 32768},
	} {
		s, n := carve.RegionLayout(c.Span{Length: tc.n})
		if s != tc.span || n != tc.count {
			t.Fatal(tc, s, n)
		}
	}
	if _, e := carve.NewRegionBuilder(c.Span{Offset: math.MaxInt64, Length: 1}); !errors.Is(e, c.ErrRange) {
		t.Fatal(e)
	}
}

func TestRegionCoverage(t *testing.T) {
	const start = 139
	const width = carve.BatchBytes
	raw := bytes.Repeat([]byte{0x7c}, start+3*width+471)
	makeTable := func(w c.Span, chunk int64, loss []c.Span) []byte {
		b, e := carve.NewRegionBuilder(w)
		if e != nil {
			t.Fatal(e)
		}
		src := shardView(t, raw, w, loss, chunk)
		if e = src.Read(t.Context(), w, b.Add); e != nil {
			t.Fatal(e)
		}
		table, e := b.Finish()
		if e != nil {
			t.Fatal(e)
		}
		return table
	}
	for _, tail := range []int64{1, 254, 255, 256, 471} {
		w := c.Span{Offset: start, Length: 3*width + tail}
		gaps := []c.Span{{Offset: start + width - 13, Length: 117}, {Offset: start + 2*width + 253, Length: 12}}
		original := makeTable(w, w.Length, gaps)
		if len(original) != 4*32 {
			t.Fatal(len(original))
		}
		for _, chunk := range []int64{65533, 1 << 20, 333337, 4 << 20} {
			if !bytes.Equal(makeTable(w, chunk, gaps), original) {
				t.Fatal("read split", chunk)
			}
		}
		for _, tc := range []struct {
			pos  int64
			want []int
		}{
			{0, []int{0}}, {width - 3, nil}, {width + 103, nil}, {width + 104, []int{0, 1}}, {width + 254, []int{0, 1}}, {width + 255, []int{1}}, {3 * width, []int{2, 3}},
		} {
			at := start + tc.pos
			raw[at] ^= 0x0f
			other := makeTable(w, 1<<20, gaps)
			raw[at] ^= 0x0f
			var changed []int
			for i := range 4 {
				if !bytes.Equal(original[32*i:32*i+32], other[32*i:32*i+32]) {
					changed = append(changed, i)
				}
			}
			if !slices.Equal(changed, tc.want) {
				t.Fatal(tail, tc, changed)
			}
		}
		gaps[0].Offset++
		if bytes.Equal(original, makeTable(w, 1<<20, gaps)) {
			t.Fatal("same surviving bytes at different positions")
		}
	}
}

func TestRegionFailure(t *testing.T) {
	w := c.Span{Offset: 1, Length: 3}
	good := content.Piece{Extent: c.Extent{Span: w, State: c.Data}, Bytes: []byte("abc")}
	for _, change := range []func(*content.Piece){
		func(p *content.Piece) { p.Offset++; p.Length--; p.Bytes = p.Bytes[:2] },
		func(p *content.Piece) { p.Length++ },
		func(p *content.Piece) { p.State = c.Missing },
		func(p *content.Piece) { p.State = c.Inferred },
		func(p *content.Piece) { p.State = c.Zero },
		func(p *content.Piece) { p.Bytes = p.Bytes[:2] },
	} {
		b, _ := carve.NewRegionBuilder(w)
		other := good
		change(&other)
		if !errors.Is(b.Add(other), c.ErrCorrupt) {
			t.Fatal(other)
		}
		if _, e := b.Finish(); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(e)
		}
	}
	b, _ := carve.NewRegionBuilder(w)
	if e := b.Add(good); e != nil || !errors.Is(b.Add(good), c.ErrCorrupt) {
		t.Fatal(e)
	}
}

func TestRegionSparseHuge(t *testing.T) {
	w := c.Span{Offset: 17, Length: math.MaxInt64 - 17}
	b, e := carve.NewRegionBuilder(w)
	if e != nil {
		t.Fatal(e)
	}
	if e = b.Add(content.Piece{Extent: c.Extent{Span: w, State: c.Missing}}); e != nil {
		t.Fatal(e)
	}
	if table, e := b.Finish(); e != nil || len(table) != 1<<20 {
		t.Fatal(e, len(table))
	}
}

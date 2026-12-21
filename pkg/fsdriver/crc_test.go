package fsdriver_test

import (
	"bytes"
	"context"
	"hash/crc32"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestCRC32Oracle(t *testing.T) {
	rng := rand.New(rand.NewPCG(0, 200))
	n := 0
	for _, poly := range []uint32{crc32.IEEE, crc32.Castagnoli} {
		tab := crc32.MakeTable(poly)
		for step := 0; step < 50; step++ {
			b := make([]byte, 1024+step)
			for i := range b {
				b[i] = byte(rng.Uint32())
			}
			var gaps []f.Span
			if step%2 == 1 {
				gaps = []f.Span{{Offset: 9, Length: 19}, {Offset: 121, Length: 1}, {Offset: 705, Length: 23}}
			}
			v, err := f.ReaderView("input", "1", bytes.NewReader(b), int64(len(b)), gaps)
			if err != nil {
				t.Fatal(err)
			}
			var ws []f.Span
			var ends []f.CRC32End
			for j := range b {
				ws = append(ws, f.Span{Offset: int64(j), Length: 1})
				if j%3 == 0 {
					a := rng.IntN(j + 1)
					ends = append(ends, f.CRC32End{End: int64(j + 1), Expected: crc32.Update(0, tab, b[a:j+1])})
				}
			}
			rng.Shuffle(len(ws), func(i, j int) { ws[i], ws[j] = ws[j], ws[i] })
			idx, e := f.IndexCRC32(t.Context(), v, poly, ws, ends)
			if e != nil {
				t.Fatal(e)
			}
			for i := range 5000 {
				a := rng.IntN(len(b))
				z := a + 1 + rng.IntN(len(b)-a)
				seed := rng.Uint32()
				w := f.Span{Offset: int64(a), Length: int64(z - a)}
				limit := int64(z)
				for _, g := range gaps {
					if g.Offset < w.End() && g.End() > w.Offset {
						limit = max(w.Offset, g.Offset)
						break
					}
				}
				sum, e := idx.Sum(w, seed)
				if limit == int64(z) {
					if e != nil || sum != crc32.Update(seed, tab, b[a:z]) {
						t.Fatal(step, w, e, sum)
					}
				} else if e != f.ErrGap {
					t.Fatal(step, w, e)
				}
				n++
				if i%25 != 0 {
					continue
				}
				minEnd := int64(a + 1 + rng.IntN(z-a))
				var want []int64
				for _, p := range ends {
					if p.End >= minEnd && p.End <= limit && p.Expected == crc32.Checksum(b[a:p.End], tab) {
						want = append(want, p.End)
					}
				}
				data, e := idx.Matches(w, minEnd, 0, 2048)
				if e != nil || !slices.Equal(want, data.Ends) || (data.FirstGap == nil) != (limit == int64(z)) ||
					data.FirstGap != nil && data.FirstGap.Offset != limit {
					t.Fatal(w, minEnd, limit, want, data, e)
				}
			}
		}
	}
	t.Log("CRC32 direct range comparisons", n, "ending sets", n/25)
}

type traceView struct {
	seen    []f.Span
	invalid string
}

func (v *traceView) Descriptor() f.Descriptor {
	return f.Descriptor{Read: f.Span{Length: math.MaxInt64}}
}
func (v *traceView) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	v.seen = append(v.seen, w)
	if v.invalid == "skip" {
		return nil
	}
	for at := w.Offset; at < w.End(); at++ {
		p := f.Piece{Extent: f.Extent{Span: f.Span{Offset: at, Length: 1}, State: f.Data}, Bytes: []byte{'A'}}
		switch v.invalid {
		case "length":
			p.Bytes = append(p.Bytes, 3)
		case "offset":
			p.Offset++
		case "gap":
			p.State = f.Missing
		case "inferred":
			p.State = f.Inferred
		case "zero":
			p.State = f.Zero
		}
		if e := emit(p); e != nil {
			return e
		}
	}
	return nil
}

func TestCRC32Windows(t *testing.T) {
	v := &traceView{}
	end := int64(math.MaxInt64)
	left, right := f.Span{Offset: 1, Length: 9}, f.Span{Offset: end - 4, Length: 4}
	// Never read the interval between independent windows, even at 2^63-1.
	checks := []f.CRC32End{{End: 3, Expected: crc32.ChecksumIEEE([]byte("AA"))}, {End: 10, Expected: crc32.ChecksumIEEE([]byte("AAAAAAAAA"))}, {End: end, Expected: crc32.ChecksumIEEE([]byte("AAAA"))}}
	idx, e := f.IndexCRC32(t.Context(), v, crc32.IEEE, []f.Span{right, left, {Offset: 2, Length: 3}, left}, checks)
	if e != nil || !slices.Equal(v.seen, []f.Span{left, right}) {
		t.Fatal(e, v.seen)
	}
	if _, e = idx.Sum(f.Span{Offset: 1, Length: end - 1}, 0); e != f.ErrRange {
		t.Fatal(e)
	}
	if _, e = idx.Sum(f.Span{Offset: 1, Length: 6}, 0); e != f.ErrRange {
		t.Fatal(e)
	}
	if r, e := idx.Matches(left, 2, 0, 1); e != f.ErrBudget || len(r.Ends) != 0 {
		t.Fatal(r, e)
	}
	if r, e := idx.Matches(left, 2, 0, 2); e != nil || !slices.Equal(r.Ends, []int64{3, 10}) {
		t.Fatal(r, e)
	}
	if r, e := idx.Matches(right, end, 0, 1); e != nil || !slices.Equal(r.Ends, []int64{end}) {
		t.Fatal(r, e)
	}
	for _, spec := range [][]f.CRC32End{{{End: 0}}, {{End: 100}}, {{End: 3}, {End: 2}}, {{End: 2}, {End: 2}}} {
		if _, e := f.IndexCRC32(t.Context(), v, crc32.IEEE, []f.Span{left}, spec); e != f.ErrRange {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := f.IndexCRC32(ctx, v, crc32.IEEE, []f.Span{left}, nil); e != context.Canceled {
		t.Fatal(e)
	}
	if _, e := f.IndexCRC32(t.Context(), v, 1, []f.Span{left}, nil); e != f.ErrRange {
		t.Fatal(e)
	}
	if len(v.seen) != 2 {
		t.Fatal("read before validation")
	}
	for _, problem := range []string{"skip", "length", "offset", "gap", "zero"} {
		v.invalid = problem
		if _, e := f.IndexCRC32(t.Context(), v, crc32.IEEE, []f.Span{left}, nil); e != f.ErrCorrupt {
			t.Fatal(problem, e)
		}
	}
}

func TestUnknownDoesNotProveChecksum(t *testing.T) {
	v := &traceView{invalid: "inferred"}
	w := f.Span{Length: 4}
	checks := []f.CRC32End{{End: 4, Expected: crc32.ChecksumIEEE([]byte("AAAA"))}}
	index, e := f.IndexCRC32(t.Context(), v, crc32.IEEE, []f.Span{w}, checks)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := index.Sum(w, 0); e != f.ErrGap {
		t.Fatal(e)
	}
	got, e := index.Matches(w, 1, 0, 1)
	if e != nil || len(got.Ends) != 0 || got.FirstGap == nil || *got.FirstGap != w {
		t.Fatal(got, e)
	}
}

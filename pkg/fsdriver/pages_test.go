package fsdriver_test

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type countingPages struct {
	f.View
	next int64
}

func (v *countingPages) Read(ctx context.Context, w f.Span, fn func(f.Piece) error) error {
	if w.Offset != v.next {
		return f.ErrCorrupt
	}
	v.next = w.End()
	return v.View.Read(ctx, w, fn)
}

func TestWalkPagesOracle(t *testing.T) {
	rng := rand.New(rand.NewPCG(104, 11))
	checked, hits := 0, 0
	sizes := []int64{512, 1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072, 262144, 524288, 1048576}
	for k := range 18 {
		w := f.Span{Offset: 117, Length: 2<<20 + rng.Int64N(22000)}
		data := make([]byte, w.End()+127)
		offset := []int64{-3, 0, 9}[k%3]
		marker := []byte("key")
		var gaps []f.Span
		for i := int64(0); i < w.Length/512; i++ {
			if rng.IntN(37) == 0 {
				gaps = append(gaps, f.Span{Offset: w.Offset + i*512 + 37, Length: 13})
			}
			p := w.Offset + i*512 + offset
			if offset < 0 {
				p += 512
			}
			if rng.IntN(19) == 0 {
				copy(data[p:], marker)
			}
		}
		source, e := f.ReaderView("test", "a", bytes.NewReader(data), int64(len(data)), gaps)
		if e != nil {
			t.Fatal(e)
		}
		reader := &countingPages{View: source, next: w.Offset}
		requested := slices.Clone(sizes)
		rng.Shuffle(len(requested), func(i, j int) { requested[i], requested[j] = requested[j], requested[i] })
		observed := map[f.Span]bool{}
		stats, e := f.WalkPages(t.Context(), reader, w, f.PagePlan{Sizes: requested, Marker: marker, Offset: offset, MaxHits: 100000}, func(h f.PageCandidate) error {
			if h.Offset != w.Offset+h.Number*h.Length || !w.Contains(h.Span) || !bytes.Equal(h.Bytes, data[h.Offset:h.End()]) || observed[h.Span] {
				t.Fatal(h.Span)
			}
			observed[h.Span] = true
			return nil
		})
		if e != nil || reader.next != w.End()-w.Length%512 {
			t.Fatal(e, reader.next)
		}
		for i, n := range sizes {
			expected := f.PageSurvey{Size: n, Trailing: w.Length % n}
			for at := w.Offset; at <= w.End()-n; at += n {
				checked++
				missing := slices.ContainsFunc(gaps, func(g f.Span) bool { return g.End() > at && g.Offset < at+n })
				if missing {
					expected.Missing++
					continue
				}
				expected.Readable++
				p := at + offset
				if offset < 0 {
					p += n
				}
				if bytes.Equal(data[p:p+3], marker) {
					expected.Hits++
					hits++
					item := f.Span{Offset: at, Length: n}
					if !observed[item] {
						t.Fatal(item)
					}
					delete(observed, item)
				}
			}
			if stats[i] != expected {
				t.Fatal(k, i, stats[i], expected)
			}
		}
		if len(observed) != 0 {
			t.Fatal(observed)
		}
	}
	t.Log("window oracle", checked, "pages", hits, "exact matching intervals")
}

func TestWalkPageControls(t *testing.T) {
	base, e := f.ReaderView("test", "source", bytes.NewReader(make([]byte, 4096)), 4096, nil)
	if e != nil {
		t.Fatal(e)
	}
	w := base.Descriptor().Read
	plan := f.PagePlan{Sizes: []int64{512, 4096}, Marker: []byte{0}, MaxHits: 1}
	ctx, cancel := context.WithCancel(t.Context())
	for _, bad := range []f.PagePlan{{}, {Sizes: []int64{256}, Marker: []byte{1}, MaxHits: 1}, {Sizes: []int64{512, 512}, Marker: []byte{1}, MaxHits: 1}, {Sizes: []int64{512}, Marker: []byte{1}, Offset: -513, MaxHits: 1}, {Sizes: []int64{512}, Marker: []byte{1, 2}, Offset: 511, MaxHits: 1}, {Sizes: []int64{768}, Marker: []byte{1}, MaxHits: 1}} {
		view := &countingPages{View: base}
		stats, e := f.WalkPages(ctx, view, w, bad, func(f.PageCandidate) error { return nil })
		if e != f.ErrRange || stats != nil || view.next != 0 {
			t.Fatal(e, stats, view.next)
		}
	}
	calls := 0
	if stats, e := f.WalkPages(ctx, base, w, plan, func(f.PageCandidate) error { calls++; return nil }); e != f.ErrBudget || stats != nil || calls != 1 {
		t.Fatal(e, stats, calls)
	}
	sentinel := errors.New("stop")
	if _, e := f.WalkPages(ctx, base, w, plan, func(f.PageCandidate) error { return sentinel }); e != sentinel {
		t.Fatal(e)
	}
	for _, bad := range []string{"skip", "offset", "length", "gap", "zero"} {
		v := &traceView{invalid: bad}
		if _, e = f.WalkPages(ctx, v, w, plan, func(f.PageCandidate) error { return nil }); e != f.ErrCorrupt {
			t.Fatal(bad, e)
		}
	}
	v := &traceView{invalid: "inferred"}
	got, e := f.WalkPages(ctx, v, w, plan, func(f.PageCandidate) error { return sentinel })
	if e != nil || !reflect.DeepEqual(got, []f.PageSurvey{{Size: 512, Missing: 8}, {Size: 4096, Missing: 1}}) {
		t.Fatal(got, e)
	}
	if _, e := f.WalkPages(ctx, base, w, plan, func(f.PageCandidate) error { cancel(); return nil }); e != context.Canceled {
		t.Fatal(e)
	}
}

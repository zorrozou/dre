package usage_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func fileRun(at, physical, n int64) u.PriorExtent {
	return u.PriorExtent{Span: f.Span{Offset: at, Length: n}, Physical: physical}
}
func TestNormalizePrior(t *testing.T) {
	k := f.Key{Volume: "former", Object: "15"}
	for _, bad := range []u.PriorFile{
		{}, {Size: 3, Key: k}, {Key: k, Size: 10, Extents: []u.PriorExtent{fileRun(9, 2, 2)}},
		{Size: 10, Extents: []u.PriorExtent{fileRun(0, 2, 2)}},
		{Key: f.Key{Object: "2", Volume: "----"}, Size: 1, Extents: []u.PriorExtent{fileRun(0, 0, 1)}},
		{Key: f.Key{Object: "2\n3", Volume: "a"}, Size: 1, Extents: []u.PriorExtent{fileRun(0, 0, 1)}},
		{Key: k, Size: 10, Extents: []u.PriorExtent{fileRun(0, math.MaxInt64-1, 2)}},
		{Key: k, Size: math.MaxInt64, Extents: []u.PriorExtent{fileRun(math.MaxInt64-1, 0, 2)}},
		{Key: k, Size: 10, Extents: []u.PriorExtent{fileRun(0, -1, 2)}},
		{Key: k, Size: 10, Extents: []u.PriorExtent{fileRun(0, 10, 0)}},
		{Key: k, Size: 10, Extents: []u.PriorExtent{fileRun(4, 1, 5), fileRun(3, 9, 2)}},
		{Key: k, Size: 10, Extents: make([]u.PriorExtent, 4097)},
	} {
		if _, _, e := u.NormalizePrior(bad); !errors.Is(e, f.ErrRange) {
			t.Fatalf("accepted invalid record, error %v", e)
		}
	}
}

func priorVolume(t *testing.T) f.Volume {
	t.Helper()
	view, e := f.ReaderView("raw", "b", bytes.NewReader(make([]byte, 64)), 64, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("volume", "a", []f.Member{{ID: "data", Role: "data", Size: 64, Version: "b", View: view}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestProjection(t *testing.T) {
	v := priorVolume(t)
	k := f.Key{Volume: "prior", Object: "6", Generation: "7", Tree: "8", Snapshot: "earlier", Stream: "X"}
	in := u.PriorFile{Key: k, Size: 26, Extents: []u.PriorExtent{fileRun(20, 14, 5), fileRun(2, 10, 16)}}
	canonical, span, e := u.NormalizePrior(in)
	if e != nil || span != (f.Span{Offset: 10, Length: 16}) || canonical.Extents[0].Offset != 2 || in.Extents[0].Offset != 20 {
		t.Fatal(e, span, canonical, in)
	}
	canonical.Extents[0].Offset = 0
	if in.Extents[1].Offset != 2 {
		t.Fatal("alias")
	}
	q := u.Query{Member: "data", Span: span}
	d := probe{obs: []u.Observation{observation(10, 6, u.Free, 0), observation(16, 4, u.Used, 0), observation(20, 4, u.Shared, 0), observation(22, 4, u.Free, 0)}, past: []u.Observation{observation(13, 3, u.Claimed, 2), observation(18, 2, u.Written, 3), {Span: f.Span{Offset: 24, Length: 2}, Kind: u.HistoryGap, Source: "missing"}}}
	ctx := context.Background()
	r, e := u.InspectPrior(ctx, d, v, q, in, 20)
	if e != nil {
		t.Fatal(e)
	}
	p := r.Prior
	if p.Key != k || p.Status != "partial" || p.Size != 26 || p.VerifyContent != 3 || p.CurrentUse != 9 || p.HistoryUse != 5 || p.Unknown != 9 {
		t.Fatal(p)
	}
	var got []string
	for _, seg := range p.Segments {
		if seg.Segment == -1 {
			if seg.Physical != -1 || seg.Disposition != u.Unresolved {
				t.Fatal(seg)
			}
		} else if !r.Segments[seg.Segment].Contains(f.Span{Offset: seg.Physical, Length: seg.Length}) {
			t.Fatal(seg)
		}
		for i := int64(0); i < seg.Length; i++ {
			got = append(got, seg.Disposition)
		}
	}
	if !reflect.DeepEqual(got[19:24], []string{u.Unresolved, u.HistoryUse, u.HistoryUse, u.CurrentUse, u.CurrentUse}) {
		t.Fatal(got)
	}
	in.Key.Volume = "Sam-PLE"
	r, e = u.InspectPrior(ctx, d, v, q, in, 20)
	if e != nil || r.Prior.Unknown != in.Size {
		t.Fatal(e, r.Prior)
	}
	if _, e = u.InspectPrior(ctx, d, v, u.Query{Member: "data", Span: f.Span{Length: 64}}, in, 20); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = u.InspectPrior(canceled, d, v, q, in, 20); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestMaximumProjection(t *testing.T) {
	in := u.PriorFile{Key: f.Key{Volume: "prior", Object: "one"}, Size: 9 * 4096}
	for i := int64(0); i < in.Size; i += 9 {
		in.Extents = append(in.Extents, fileRun(i, 0, 9))
	}
	d := probe{}
	for i := int64(0); i < 9; i++ {
		d.obs = append(d.obs, observation(i, 1, u.Free, 0))
	}
	_, e := u.InspectPrior(context.Background(), d, priorVolume(t), u.Query{Member: "data", Span: f.Span{Length: 9}}, in, 20)
	if !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}

package usage_test

import (
	"bytes"
	"context"
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"math"
	"reflect"
	"testing"
)

type probe struct {
	obs, past []u.Observation
}

func (probe) Spec() f.Spec { return f.Spec{Name: "test", Version: "1"} }
func (probe) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "sample", BlockSize: 1}, nil
}
func (probe) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("unexpected file scan")
}
func (d probe) Allocation(_ context.Context, _ f.Volume, _ f.Probe, _ u.Query, emit func(u.Observation) error) error {
	// Deliberately ignore callback failures. Collector must remember them.
	for _, r := range d.obs {
		_ = emit(r)
	}
	return nil
}
func (d probe) AllocationHistory(_ context.Context, _ f.Volume, _ f.Probe, _ u.Query, emit func(u.Observation) error) error {
	for _, r := range d.past {
		_ = emit(r)
	}
	return nil
}
func TestAllocationQuery(t *testing.T) {
	view, e := f.ReaderView("raw", "b", bytes.NewReader(make([]byte, 64)), 64, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("volume", "a", []f.Member{{ID: "data", Role: "data", Size: 64, Version: "b", View: view}, {ID: "absent", Role: "extra", Size: 64, Version: "c"}})
	if e != nil {
		t.Fatal(e)
	}
	q := u.Query{Member: "data", Span: f.Span{Offset: 2, Length: 40}}
	d := probe{obs: []u.Observation{observation(4, 30, u.Free, 0), observation(10, 5, u.Used, 0), observation(34, 8, u.Reserved, 0)}, past: []u.Observation{observation(16, 15, u.Claimed, 5)}}
	ctx := context.Background()
	r, e := u.Inspect(ctx, d, v, q, true, 4)
	if e != nil || r.Free != 25 || r.Occupied != 8 || r.Unknown != 2 || r.Conflict != 5 || r.Status != "partial" || len(r.Evidence) != 4 || len(r.Segments) != 7 || !r.Segments[4].Unordered {
		t.Fatal(e, r)
	}
	r, e = u.Inspect(ctx, d, v, q, false, 3)
	if e != nil || len(r.Evidence) != 3 || len(r.Segments) != 5 || r.History {
		t.Fatal(e, r)
	}
	for _, bad := range []u.Query{{Member: "data", Span: f.Span{Length: 72}}, {Member: "absent", Span: q.Span}, {Member: "bogus", Span: q.Span}, {Member: "data"}} {
		if _, e = u.Inspect(ctx, d, v, bad, true, 4); !errors.Is(e, f.ErrRange) {
			t.Fatal(bad, e)
		}
	}
	if _, e = u.Inspect(ctx, d, v, q, true, 3); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	for _, bad := range []u.Observation{observation(1, 2, u.Used, 0), observation(33, 33, u.Used, 0), observation(4, 12, u.Claimed, 8), observation(4, 1, u.Unknown, 0), observation(6, 1, u.Free, 1)} {
		if _, e = u.Inspect(ctx, probe{obs: []u.Observation{bad}}, v, q, false, 9); e == nil {
			t.Fatal("bad observation", bad)
		}
	}
	if _, e = u.Inspect(ctx, probe{past: d.obs}, v, q, true, 10); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = u.Inspect(ctx, d, v, q, true, 4); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestAllocationGridBoundaries(t *testing.T) {
	q := u.Query{Member: "data", Span: f.Span{Offset: math.MaxInt64 - 27, Length: 26}}
	area := f.Span{Offset: math.MaxInt64 - 32, Length: 32}
	var obs []u.Observation
	lookup := func(i int64) (u.Kind, error) { return []u.Kind{u.Free, u.Free, u.Used, u.Unknown}[i], nil }
	emit := func(r u.Observation) error { obs = append(obs, r); return nil }
	if e := q.Units(context.Background(), area, 8, "source", lookup, emit); e != nil {
		t.Fatal(e)
	}
	if len(obs) != 3 || obs[0].Length != 11 || obs[1].Length != 8 || obs[2].Length != 7 || obs[2].Confirmed || obs[2].End() != q.End() {
		t.Fatal(obs)
	}
	for _, n := range []int64{-1, 0, 3, 31} {
		if e := q.Units(context.Background(), area, n, "source", lookup, emit); !errors.Is(e, f.ErrRange) {
			t.Fatal(n, e)
		}
	}
	called := 0
	stop := func(u.Observation) error { called++; return f.ErrBudget }
	if e := q.Units(context.Background(), area, 8, "map", lookup, stop); !errors.Is(e, f.ErrBudget) || called != 1 {
		t.Fatal(e)
	}
}
func FuzzAllocationGrid(t *testing.F) {
	t.Add([]byte{3, 2, 1, 0, 1, 1}, uint8(4), uint16(12), uint16(10))
	t.Fuzz(func(t *testing.T, data []byte, shift uint8, start, length uint16) {
		if len(data) < 1 || len(data) > 512 {
			return
		}
		area := f.Span{Offset: 7, Length: int64(len(data)) << uint(shift%10)}
		unit := int64(1) << uint(shift%10)
		q := u.Query{Member: "data", Span: f.Span{Offset: int64(start), Length: int64(length) + 1}}
		var got, want []u.Observation
		kind := func(i int64) u.Kind { return []u.Kind{u.Free, u.Used, u.Reserved, u.Unknown}[data[i]%4] }
		err := q.Units(context.Background(), area, unit, "source", func(i int64) (u.Kind, error) { return kind(i), nil }, func(r u.Observation) error { got = append(got, r); return nil })
		if err != nil {
			t.Fatal(err)
		}
		for i := range data {
			pos := area.Offset + int64(i)*unit
			begin, end := max(pos, q.Offset), min(pos+unit, q.End())
			if begin >= end {
				continue
			}
			k := kind(int64(i))
			if len(want) > 0 && want[len(want)-1].Kind == k {
				want[len(want)-1].Length += end - begin
				continue
			}
			want = append(want, u.Observation{Span: f.Span{Offset: begin, Length: end - begin}, Kind: k, Source: "source", Confirmed: k != u.Unknown})
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatal(got, want)
		}
	})
}

type onlyData struct{ probe }

func (onlyData) AcceptAllocation(slot f.Slot) bool { return slot.Role == "data" && !slot.Missing }
func (onlyData) Probe(context.Context, f.Volume) (f.Probe, error) {
	panic("probing an excluded member")
}

func TestRejectSubjectBeforeProbe(t *testing.T) {
	src, e := f.ReaderView("log", "one", bytes.NewReader(make([]byte, 64)), 64, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("test", "v1", []f.Member{{ID: "aux", Role: "log", View: src, Size: 64, Version: "1"}})
	if e != nil {
		t.Fatal(e)
	}
	q := u.Query{Member: "aux", Span: f.Span{Length: 64}}
	if _, e := u.Inspect(t.Context(), onlyData{}, v, q, true, 3); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	if _, e := u.Collect(t.Context(), onlyData{}, v, f.Probe{Matched: true, VolumeID: "1"}, q, false, 3); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	if _, e := u.Inspect(t.Context(), probe{}, v, q, true, 3); e != nil {
		t.Fatal(e)
	}
}

package usage_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type exactGuard struct {
	probe
	disabled, refuse bool
	stop             error
	after            func()
}

func (g exactGuard) OrderedCarveAllocation() bool   { return !g.disabled }
func (g exactGuard) AcceptAllocation(s f.Slot) bool { return !g.refuse && s.ID == "data" && !s.Missing }
func (g exactGuard) CarveClaims(context.Context, f.Scanner, func(f.Span) error) error {
	panic("separate history pass")
}
func (g exactGuard) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	for _, r := range g.obs {
		_ = emit(r)
	}
	if g.after != nil {
		g.after()
	}
	return g.stop
}

func partitionVolume(t testing.TB, n int64) f.Volume {
	t.Helper()
	view, e := f.ReaderView("raw", "b", bytes.NewReader(nil), n, nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("v", "a", []f.Member{{ID: "data", Role: "data", Size: n, Version: "b", View: view}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}

func part(at, size int64, k u.Kind) u.Observation {
	return u.Observation{Span: f.Span{Offset: at, Length: size}, Kind: k, Source: "layout", Confirmed: k != u.Unknown}
}

func TestPartitionCoverage(t *testing.T) {
	v := partitionVolume(t, 50)
	q := u.Query{Member: "data", Span: f.Span{Offset: 3, Length: 40}}
	list := []f.Span{{Offset: 32, Length: 11}, {Offset: 4, Length: 3}, {Offset: 8, Length: 1}, {Offset: 8, Length: 25}, {Offset: 34, Length: 1}}
	g := exactGuard{probe: probe{obs: []u.Observation{
		part(3, 6, u.Free), part(9, 8, u.Used), part(17, 6, u.Shared), part(23, 2, u.Unknown),
		part(25, 6, u.Free), part(31, 2, u.Free), part(33, 6, u.Reserved), part(39, 4, u.Free),
	}}}
	g.obs[5].Confirmed = false
	ctx := t.Context()
	p, _ := g.Probe(ctx, v)
	original := slices.Clone(list)
	check, e := u.CheckCarvePartition(ctx, g, v, p, q, list, len(g.obs))
	if e != nil || !slices.Equal(list, original) || check.Observations != 8 || check.FreeBytes != 16 || !reflect.DeepEqual(check.FirstBlocks, []u.Segment{
		{Span: g.obs[1].Span, Allocation: u.Used},
		{Span: g.obs[5].Span, Allocation: u.Unknown, Unconfirmed: true},
		{Span: g.obs[6].Span, Allocation: u.Reserved},
	}) {
		t.Fatal(check, e)
	}
	bad := 0
	reject := func(ctx context.Context, d exactGuard, p f.Probe, q u.Query, list []f.Span, n int) {
		t.Helper()
		r, e := u.CheckCarvePartition(ctx, d, v, p, q, list, n)
		if e == nil || !reflect.DeepEqual(r, u.CarvePartition{}) {
			t.Fatal(bad, r, e)
		}
		bad++
	}
	for _, i := range []int{0, 2, 7} {
		d := g
		d.obs = slices.Delete(slices.Clone(g.obs), i, i+1)
		reject(ctx, d, p, q, list, 10)
		d.obs = slices.Insert(slices.Clone(g.obs), i, g.obs[i])
		reject(ctx, d, p, q, list, 10)
	}
	for _, change := range []func(*u.Observation){
		func(r *u.Observation) { r.Offset-- },
		func(r *u.Observation) { r.Offset++ },
		func(r *u.Observation) { r.Length++ },
		func(r *u.Observation) { r.Length = 0 },
		func(r *u.Observation) { r.Length = 1<<63 - 1 },
		func(r *u.Observation) { r.Kind = u.Claimed },
		func(r *u.Observation) { r.Kind = u.Released },
		func(r *u.Observation) { r.Kind = u.Written },
		func(r *u.Observation) { r.Kind = u.HistoryGap; r.Confirmed = false },
		func(r *u.Observation) { r.Kind = u.Conflict },
		func(r *u.Observation) { r.Kind = u.Unknown },
		func(r *u.Observation) { r.At.Timeline = "log" },
		func(r *u.Observation) { r.Source = "" },
		func(r *u.Observation) { r.Owner = "\x00" },
	} {
		d := g
		d.obs = slices.Clone(g.obs)
		change(&d.obs[7])
		// Suffix faults count even with no candidates left to decide.
		reject(ctx, d, p, q, list, 10)
	}
	d := g
	d.obs = slices.Clone(g.obs)
	d.obs[1], d.obs[2] = d.obs[2], d.obs[1]
	reject(ctx, d, p, q, list, 10)
	d = g
	d.disabled = true
	reject(ctx, d, p, q, list, 10)
	d = g
	d.refuse = true
	reject(ctx, d, p, q, list, 10)
	d = g
	d.stop = errors.New("failed after last row")
	reject(ctx, d, p, q, list, 10)
	for _, n := range []int{-1, 0, 7, 1<<24 + 1} {
		reject(ctx, g, p, q, list, n)
	}
	for _, r := range [][]f.Span{nil, {{Offset: 2, Length: 1}}, {{Offset: 42, Length: 2}}, {{Offset: 4, Length: 0}}, make([]f.Span, 1<<17+1)} {
		reject(ctx, g, p, q, r, 10)
	}
	prior := p
	prior.VolumeID = "replacement"
	reject(ctx, g, prior, q, list, 10)
	other := q
	other.Member = "journal"
	reject(ctx, g, p, other, list, 10)
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	d = g
	d.after = cancel
	reject(stop, d, p, q, list, 10)
	reject(stop, g, p, q, list, 10)
	fmt.Println("FC07a.3 rejected", bad, "observations", check.Observations, "retained", len(check.FirstBlocks))
}

func FuzzCarvePartition(fz *testing.F) {
	fz.Add([]byte{0, 1, 2, 3, 4, 5, 0, 1}, []byte{0, 6, 1, 1, 2, 3, 5, 4})
	fz.Add([]byte{0, 0, 0, 0, 0}, []byte{0, 4, 1, 3})
	fz.Add([]byte{0, 2, 0, 2, 4}, []byte{4, 0, 1, 2, 0, 4})
	fz.Fuzz(func(t *testing.T, layout, candidates []byte) {
		if len(layout) == 0 || len(layout) > 96 || len(candidates) < 2 || len(candidates) > 128 {
			return
		}
		ctx := t.Context()
		var d exactGuard
		choices := []u.Kind{u.Free, u.Used, u.Reserved, u.Shared, u.Unknown, u.Free}
		var at int64 = 3
		for _, b := range layout {
			r := part(at, int64(1+b/6%9), choices[b%6])
			if b%6 == 5 {
				r.Confirmed = false
			}
			d.obs = append(d.obs, r)
			at += r.Length
		}
		v := partitionVolume(t, at+7)
		q := u.Query{Member: "data", Span: f.Span{Offset: 3, Length: at - 3}}
		p, _ := d.Probe(ctx, v)
		var targets []f.Span
		for i := 1; i < len(candidates); i += 2 {
			start := 3 + int64(candidates[i-1])%(at-3)
			targets = append(targets, f.Span{Offset: start, Length: 1 + int64(candidates[i])%(at-start)})
		}
		got, e := u.CheckCarvePartition(ctx, d, v, p, q, targets, len(d.obs))
		if e != nil {
			t.Fatal(e)
		}
		full, e := u.Inspect(ctx, d, v, q, false, len(d.obs))
		if e != nil || full.Free != got.FreeBytes || len(d.obs) != got.Observations {
			t.Fatal(e, got)
		}
		var want []u.Segment
		seen := make(map[int64]bool)
		for _, s := range targets {
			for _, r := range full.Segments {
				if r.Allocation == u.Free || s.Offset >= r.End() || r.Offset >= s.End() {
					continue
				}
				seen[r.Offset] = true
				break
			}
		}
		for _, r := range full.Segments {
			if seen[r.Offset] {
				r.References = nil
				want = append(want, r)
			}
		}
		if !reflect.DeepEqual(want, got.FirstBlocks) {
			t.Fatal(want, got.FirstBlocks, targets)
		}
	})
}

package usage_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type partitionInspector struct {
	probe
	ordered bool
	split   int
	stop    error
}

func (d partitionInspector) OrderedInspection() bool { return d.ordered }
func (d partitionInspector) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	if d.split > 0 {
		for i := 0; i < d.split; i++ {
			kind := u.Free
			if i%2 != 0 {
				kind = u.Used
			}
			r := part(q.Offset+int64(i)*4096, 4096, kind)
			if e := emit(r); e != nil {
				return e
			}
		}
	} else {
		for _, r := range d.obs {
			_ = emit(r)
		}
	}
	return d.stop
}

func TestProfileLimits(t *testing.T) {
	ctx := t.Context()
	v := partitionVolume(t, 91)
	q := u.Query{Member: "data", Span: f.Span{Offset: 2, Length: 77}}
	d := partitionInspector{ordered: true, probe: probe{obs: []u.Observation{
		part(2, 9, u.Free), part(11, 19, u.Free), part(30, 1, u.Shared), part(31, 28, u.Free), part(59, 11, u.Unknown), part(70, 9, u.Reserved),
	}}}
	a, e := u.InspectBins(ctx, d, v, q, 4, 10)
	if e != nil || a.Profile == nil || len(a.Profile.Bins) != 4 || a.Profile.FreeRuns != 2 || a.Profile.LargestFree == nil || *a.Profile.LargestFree != (f.Span{Offset: 2, Length: 28}) ||
		a.Free != 56 || a.Occupied != 10 || a.Unknown != 11 || a.Status != "partial" || a.Evidence != nil || a.Segments != nil {
		t.Fatal(a, e)
	}
	for i, b := range a.Profile.Bins {
		if b.Length != []int64{20, 19, 19, 19}[i] || b.Free != []int64{20, 18, 18, 0}[i] {
			t.Fatal(i, b)
		}
	}
	control := d
	control.ordered = false
	merged, e := u.InspectBins(ctx, control, v, q, 4, 10)
	if e != nil || !reflect.DeepEqual(a, merged) {
		t.Fatal("index", merged, e)
	}
	control.obs[2].Source = "different witness"
	changed, e := u.InspectBins(ctx, d, v, q, 4, 10)
	if e != nil || a.Profile.EvidenceSHA256 == changed.Profile.EvidenceSHA256 {
		t.Fatal("source not bound")
	}
	bad := 0
	reject := func(ctx context.Context, d u.Provider, n, limit int) {
		t.Helper()
		r, e := u.InspectBins(ctx, d, v, q, n, limit)
		if e == nil || !reflect.DeepEqual(r, u.Report{}) {
			t.Fatal(bad, r, e)
		}
		bad++
	}
	for _, n := range []int{0, -1, 78, 257} {
		reject(ctx, d, n, 1000)
	}
	for _, n := range []int{0, 3, 1<<20 + 1} {
		reject(ctx, d, 4, n)
	}
	broken := d
	broken.obs = d.obs[:len(d.obs)-1]
	reject(ctx, broken, 1, 100)
	broken = d
	broken.stop = errors.New("after all records")
	reject(ctx, broken, 1, 100)
	broken = d
	broken.obs = append([]u.Observation{d.obs[0]}, d.obs...)
	reject(ctx, broken, 1, 100)
	reject(ctx, exactGuard{}, 4, 10)
	reject(ctx, nil, 1, 11)
	stop, cancel := context.WithCancel(ctx)
	cancel()
	reject(stop, d, 1, 100)
	// A conflicting, overlapping provider must keep the generic collector.
	many := partitionInspector{probe: probe{obs: []u.Observation{part(2, 44, u.Free), part(8, 21, u.Reserved), part(40, 39, u.Unknown)}}}
	mixed, e := u.InspectBins(ctx, many, v, q, 1, 100)
	if e != nil || mixed.Free != 17 || mixed.Conflict != 21 || mixed.Unknown != 39 || mixed.Status != "partial" {
		t.Fatal(mixed, e)
	}
	reject(ctx, many, 1, 2)
	fmt.Println("IX02g profile", bad, "denied", a.Profile.FreeRuns, "runs", mixed.Conflict, "conflicting")
}

func TestProfileScale(t *testing.T) {
	const n = 2500000
	ctx := t.Context()
	q := u.Query{Member: "data", Span: f.Span{Length: n * 4096}}
	v := partitionVolume(t, q.Length)
	d := partitionInspector{ordered: true, split: n}
	a, e := u.InspectBins(ctx, d, v, q, 127, 127)
	if e != nil || a.Status != "completed" || a.Profile == nil || a.Profile.Observations != n || a.Profile.FreeRuns != n/2 || a.Free != q.Length/2 || a.Occupied != q.Length/2 ||
		a.Profile.LargestFree == nil || *a.Profile.LargestFree != (f.Span{Length: 4096}) || len(a.Profile.Bins) != 127 || len(a.Profile.EvidenceSHA256) != 64 {
		t.Fatal(a, e)
	}
	sum := func(end int64) int64 { return end/8192*4096 + min(end%8192, 4096) }
	for _, b := range a.Profile.Bins {
		if sum(b.End())-sum(b.Offset) != b.Free || b.Occupied != b.Length-b.Free {
			t.Fatal(b)
		}
	}
	q = u.Query{Member: "data", Span: f.Span{Offset: 25, Length: math.MaxInt64 - 25}}
	v = partitionVolume(t, math.MaxInt64)
	d = partitionInspector{ordered: true, probe: probe{obs: []u.Observation{part(q.Offset, 1, u.Reserved), part(q.Offset+1, q.Length-1, u.Free)}}}
	huge, e := u.InspectBins(ctx, d, v, q, 256, 256)
	if e != nil || huge.Free != q.Length-1 || huge.Profile.Bins[255].End() != math.MaxInt64 {
		t.Fatal(huge, e)
	}
	fmt.Println("IX02g scale", a.Profile.Observations, len(a.Profile.Bins), a.Profile.FreeRuns, a.Free, "maxint64")
}

func FuzzProfileReduction(fz *testing.F) {
	fz.Add([]byte{0, 4, 2, 9, 55, 255}, uint8(31))
	fz.Add([]byte{180, 0, 0, 0, 7, 8}, uint8(1))
	fz.Fuzz(func(t *testing.T, layout []byte, parts uint8) {
		if len(layout) == 0 || len(layout) > 96 {
			return
		}
		ctx := t.Context()
		d := partitionInspector{ordered: true}
		var at int64 = 11
		kinds := []u.Kind{u.Free, u.Reserved, u.Used, u.Shared, u.Unknown, u.Free}
		for _, b := range layout {
			r := part(at, int64(1+b/6), kinds[b%6])
			if b%6 == 5 {
				r.Confirmed = false
			}
			d.obs = append(d.obs, r)
			at += r.Length
		}
		q := u.Query{Member: "data", Span: f.Span{Offset: 11, Length: at - 11}}
		v := partitionVolume(t, at)
		bins := min(int(parts)+1, int(q.Length))
		fast, e := u.InspectBins(ctx, d, v, q, bins, 256)
		if e != nil {
			t.Fatal(e)
		}
		d.ordered = false
		slow, e := u.InspectBins(ctx, d, v, q, bins, 256)
		if e != nil || !reflect.DeepEqual(fast, slow) {
			t.Fatal(layout, fast, slow, e)
		}
	})
}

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

func TestSavedAllocation(t *testing.T) {
	ctx := t.Context()
	v := partitionVolume(t, math.MaxInt64)
	lo := int64(math.MaxInt64 - 96)
	q := u.Query{Member: "data", Span: f.Span{Offset: lo, Length: 96}}
	d := partitionInspector{ordered: true, probe: probe{obs: []u.Observation{
		part(lo, 32, u.Free), part(lo+32, 1, u.Reserved), part(lo+33, 32, u.Free), part(lo+65, 31, u.Unknown),
	}}}
	a, e := u.InspectBins(ctx, d, v, q, 8, 32)
	if e != nil {
		t.Fatal(e)
	}
	fresh := func() u.Report {
		b := a
		x, err := u.SavedProfile(ctx, b, 8, 32)
		if err != nil || !reflect.DeepEqual(x, *a.Profile) {
			t.Fatal("saved", x, a, err)
		}
		b.Profile = &x
		return b
	}
	cases := []func(*u.Report){
		func(b *u.Report) { b.Free-- },
		func(b *u.Report) { b.Status = "completed" },
		func(b *u.Report) { b.Length++ },
		func(b *u.Report) { b.History = true },
		func(b *u.Report) { b.Profile.LargestFree.Offset++ },
		func(b *u.Report) { b.Profile.LargestFree = nil },
		func(b *u.Report) { b.Profile.LargestFree.Length = 31 },
		func(b *u.Report) { b.Profile.FreeRuns = 1 },
		func(b *u.Report) { b.Profile.FreeRuns = math.MaxInt },
		func(b *u.Report) { b.Profile.Observations = 0 },
		func(b *u.Report) { b.Profile.Observations = 1<<24 + 1 },
		func(b *u.Report) { b.Profile.EvidenceSHA256 = "none" },
		func(b *u.Report) { b.Profile.Bins[0].Occupied = -1 },
		func(b *u.Report) { b.Profile.Bins[0].Shared = 1 },
		func(b *u.Report) {
			b.Profile.Bins[2].Reserved = math.MaxInt64
			b.Profile.Bins[2].Shared = math.MaxInt64
		},
		func(b *u.Report) { b.Profile.Bins[6].Offset-- },
		func(b *u.Report) { b.Profile.Bins[6].Free = math.MaxInt64 },
		func(b *u.Report) { b.Profile.Bins[7].Conflict++ },
		func(b *u.Report) { b.Profile.Bins = b.Profile.Bins[:7] },
		func(b *u.Report) { b.Profile = nil },
		func(b *u.Report) { b.Evidence = d.obs },
		func(b *u.Report) { b.Probe.Matched = false },
	}
	for i, mutate := range cases {
		b := fresh()
		mutate(&b)
		if x, err := u.SavedProfile(ctx, b, 8, 32); err == nil || !reflect.DeepEqual(x, u.Profile{}) {
			t.Fatal(i, x, err)
		}
	}
	if a.Profile.LargestFree.Offset != lo || a.Profile.Bins[0].Shared != 0 {
		t.Fatal("alias")
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = u.SavedProfile(stop, a, 8, 32); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	d.ordered = false
	other := part(lo, 17, u.Used)
	other.Confirmed = false
	d.obs = append(d.obs, other)
	normal, e := u.Inspect(ctx, d, v, q, false, 32)
	if e != nil {
		t.Fatal(e)
	}
	want, e := u.InspectBins(ctx, d, v, q, 1, 32)
	if e != nil {
		t.Fatal(e)
	}
	got, e := u.SavedProfile(ctx, normal, 0, 32)
	if e != nil || !reflect.DeepEqual(got, *want.Profile) || got.Bins[0].Unknown != 48 {
		t.Fatal(e, got, want)
	}
	normal.Segments[0].References = nil
	if _, e = u.SavedProfile(ctx, normal, 0, 32); e == nil {
		t.Fatal("lost evidence")
	}
	fmt.Println("IX02h saved", len(cases), "rejected", got.Bins[0].Unknown, "unknown")
}

func FuzzSavedAllocation(fz *testing.F) {
	fz.Add([]byte{0, 0, 3, 0, 4, 8, 9, 6}, uint8(2))
	fz.Add([]byte{4}, uint8(0))
	fz.Add([]byte{0, 0, 0}, uint8(1))
	fz.Fuzz(func(t *testing.T, data []byte, n uint8) {
		if len(data) == 0 || len(data) > 72 {
			return
		}
		ctx := t.Context()
		d := partitionInspector{}
		types := []u.Kind{u.Free, u.Shared, u.Reserved, u.Used, u.Unknown}
		var off int64 = 7
		for _, x := range data {
			r := part(off, 1+int64(x%17), types[x%5])
			if x&32 != 0 {
				r.Confirmed = false
			}
			d.obs = append(d.obs, r)
			if x&64 != 0 {
				d.obs = append(d.obs, part(off, 1, u.Free))
			}
			if x&128 != 0 {
				d.obs = append(d.obs, part(off+r.Length-1, 1, u.Reserved))
			}
			off += r.Length
		}
		q := u.Query{Member: "data", Span: f.Span{Offset: 7, Length: off - 7}}
		v := partitionVolume(t, off)
		bins := min(int(n)+1, int(q.Length))
		a, e := u.InspectBins(ctx, d, v, q, bins, 256)
		if e != nil {
			t.Fatal(e)
		}
		x, e := u.SavedProfile(ctx, a, bins, 256)
		if e != nil || !reflect.DeepEqual(*a.Profile, x) {
			t.Fatal("profile", a, e)
		}
		b, e := u.Inspect(ctx, d, v, q, false, 256)
		if e != nil {
			t.Fatal(e)
		}
		y, e := u.SavedProfile(ctx, b, 0, 256)
		if e != nil || x.FreeRuns != y.FreeRuns || x.EvidenceSHA256 != y.EvidenceSHA256 || !reflect.DeepEqual(x.LargestFree, y.LargestFree) {
			t.Fatal("detail", x, y, e)
		}
		c := y.Bins[0]
		if c.Free != a.Free || c.Unknown != a.Unknown || c.Occupied != a.Occupied || c.Conflict != a.Conflict {
			t.Fatal("totals", c, a)
		}
	})
}

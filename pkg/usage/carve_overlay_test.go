package usage_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type projectingFiles struct {
	probe
	disabled, refuse bool
}

func (d *projectingFiles) AcceptAllocation(s f.Slot) bool { return !d.refuse && s.ID == "data" }
func (d *projectingFiles) CarvePartition() u.AllocationFunc {
	if d.disabled {
		return nil
	}
	return func(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
		return u.OverlayCarveMap(ctx, q.Span, "synthetic", 1<<16, func(yield func(u.Observation) error) error {
			return d.Allocation(ctx, v, p, q, yield)
		}, emit)
	}
}

func TestCarveOverlayRole(t *testing.T) {
	ctx := t.Context()
	v := partitionVolume(t, 128)
	d := &projectingFiles{probe: probe{obs: []u.Observation{
		part(24, 8, u.Used), part(40, 8, u.Shared), part(0, 40, u.Free),
		part(40, 16, u.Used), part(56, 16, u.Reserved), part(64, 24, u.Free),
		part(80, 8, u.Unknown), part(100, 8, u.Free), part(112, 16, u.Free),
	}}}
	d.obs[7].Confirmed = false
	q := u.Query{Member: "data", Span: f.Span{Length: 128}}
	p, e := d.Probe(ctx, v)
	if e != nil {
		t.Fatal(e)
	}
	g, ok := u.ForFreeScan(d, 0)
	if !ok || g.Spec() != d.Spec() {
		t.Fatal("unavailable")
	}
	if _, ok := u.ForFreeScan(d, 1); ok {
		t.Fatal("method")
	}
	ordinary, e := u.Inspect(ctx, d, v, q, false, 100)
	if e != nil || ordinary.Conflict != 16 || len(ordinary.Evidence) != len(d.obs) {
		t.Fatal(e, ordinary)
	}
	a, e := u.CollectOrderedFreeRanges(ctx, g, v, p, q, 32)
	if e != nil {
		t.Fatal(e)
	}
	x := a.Stats()
	if x.FreeBytes != 56 || x.OccupiedBytes != 24 || x.UnknownBytes != 48 || x.FreeRuns != 4 {
		t.Fatal(x)
	}
	d.obs[1].Owner = "another owner"
	b, e := u.CollectOrderedFreeRanges(ctx, g, v, p, q, 32)
	if e != nil || a.Stats().EvidenceSHA256 == b.Stats().EvidenceSHA256 {
		t.Fatal("lost provenance", e)
	}
	r, e := u.CheckOrderedCarves(ctx, g, v, p, q, []f.Span{{Offset: 23, Length: 2}, {Offset: 40, Length: 2}, {Offset: 101, Length: 2}}, 32)
	if e != nil || len(r.FirstBlocks) != 3 || r.FirstBlocks[0].Allocation != u.Unknown || r.FirstBlocks[1].Allocation != u.Shared || r.FirstBlocks[2].Allocation != u.Unknown {
		t.Fatal(r, e)
	}
	d.refuse = true
	if _, e = u.CollectOrderedFreeRanges(ctx, g, v, p, q, 32); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	d.refuse = false
	d.disabled = true
	if _, ok := u.ForFreeScan(d, 0); ok {
		t.Fatal("disabled")
	}
	if _, e = u.CollectOrderedFreeRanges(ctx, g, v, p, q, 32); !errors.Is(e, f.ErrRange) {
		t.Fatal("withdrawn", e)
	}
	fmt.Println("FC07a.9 roles", len(d.obs), ordinary.Conflict, x.FreeBytes, x.OccupiedBytes, x.UnknownBytes, x.FreeRuns, len(r.FirstBlocks))
}

func overlayOracle(t *testing.T, records []u.Observation) {
	t.Helper()
	ctx := t.Context()
	w := f.Span{Offset: 3, Length: 64}
	view := f.Descriptor{ID: "sample", Version: "1", Read: f.Span{Length: 80}}
	idx, e := u.New(view, records)
	if e != nil {
		t.Fatal(e)
	}
	decisions, e := idx.Assess(ctx, view, w, u.Stamp{}, "")
	if e != nil {
		t.Fatal(e)
	}
	seen := 0
	e = u.OverlayCarveMap(ctx, w, "test", max(1, len(records)), func(add func(u.Observation) error) error {
		for _, r := range records {
			if e := add(r); e != nil {
				return e
			}
		}
		return nil
	}, func(r u.Observation) error {
		if seen >= len(decisions) {
			t.Fatal("extra")
		}
		guess := decisions[seen]
		k := guess.Allocation
		if guess.Unconfirmed || k == u.Conflict {
			k = u.Unknown
		}
		if r.Kind != k || r.Span != guess.Span || r.Confirmed != (k != u.Unknown) {
			t.Fatal(seen, r, guess)
		}
		if guess.Allocation == u.Conflict && !guess.Unconfirmed && !strings.HasSuffix(r.Source, " conflict") {
			t.Fatal("conflict label")
		}
		seen++
		return nil
	})
	if e != nil || seen != len(decisions) {
		t.Fatal(e, seen, len(decisions))
	}
}

func TestCarveOverlayOracle(t *testing.T) {
	n := 0
	for i := 0; i < 1000; i++ {
		rows := []u.Observation{}
		code := i
		for k := 0; k < 3; k++ {
			mode := code % 10
			code /= 10
			kind := []u.Kind{u.Free, u.Used, u.Shared, u.Reserved, u.Unknown}[mode%5]
			r := part(9+int64(k)*7, 30, kind)
			if mode >= 5 {
				r.Confirmed = false
			}
			rows = append(rows, r)
		}
		overlayOracle(t, rows)
		n++
	}
	overlayOracle(t, nil)
	fmt.Println("FC07a.9 oracle", n+1)
}

func FuzzCarveOverlay(fz *testing.F) {
	fz.Add([]byte{2, 6, 0, 4, 9, 3, 2, 8, 2})
	fz.Add([]byte{1, 8, 0, 1, 8, 9})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 192 {
			return
		}
		var rows []u.Observation
		for len(b) >= 3 {
			at := int64(b[0] % 64)
			n := 1 + int64(b[1])%(64-at)
			r := part(at+3, n, []u.Kind{u.Free, u.Used, u.Shared, u.Reserved, u.Unknown}[b[2]%5])
			if b[2]&8 != 0 {
				r.Confirmed = false
			}
			rows = append(rows, r)
			b = b[3:]
		}
		overlayOracle(t, rows)
	})
}

func TestCarveOverlayStop(t *testing.T) {
	ctx := t.Context()
	w := f.Span{Length: 120}
	stop := errors.New("failed source")
	cases := 0
	for _, bad := range []u.Observation{part(0, 121, u.Free), part(0, 0, u.Used), part(0, 3, u.Released), part(30, 33, u.HistoryGap), part(19, 6, u.Conflict), {Span: w, Kind: u.Unknown, Confirmed: true, Source: "bad"}} {
		seen := 0
		e := u.OverlayCarveMap(ctx, w, "test", 8, func(add func(u.Observation) error) error {
			_ = add(part(0, 120, u.Free))
			_ = add(bad)
			_ = add(part(0, 20, u.Used))
			return nil
		}, func(u.Observation) error { seen++; return nil })
		if e == nil || seen > 0 {
			t.Fatal(bad, seen, e)
		}
		cases++
	}
	for _, limit := range []int{1, 2} {
		seen := 0
		e := u.OverlayCarveMap(ctx, w, "test", limit, func(add func(u.Observation) error) error {
			_ = add(part(0, 53, u.Free))
			_ = add(part(53, 67, u.Used))
			return stop
		}, func(u.Observation) error { seen++; return nil })
		if seen != 0 || limit == 1 && !errors.Is(e, f.ErrBudget) || limit == 2 && !errors.Is(e, stop) {
			t.Fatal(e, seen)
		}
		cases++
	}
	for i := 0; i < 2; i++ {
		run, cancel := context.WithCancel(ctx)
		seen := 0
		e := u.OverlayCarveMap(run, w, "test", 3, func(add func(u.Observation) error) error { return add(part(23, 22, u.Free)) }, func(u.Observation) error {
			seen++
			if i == 0 {
				return stop
			}
			cancel()
			return nil
		})
		cancel()
		if seen != 1 || i == 0 && !errors.Is(e, stop) || i == 1 && !errors.Is(e, context.Canceled) {
			t.Fatal(e, seen)
		}
		cases++
	}
	fmt.Println("FC07a.9 refused", cases)
}

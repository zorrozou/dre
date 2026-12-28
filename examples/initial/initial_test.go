// Package initial demonstrates present allocation in a freshly formatted
// volume with no event log. A private driver could check the same map in
// its digest-bound method. This example never authorizes file recovery.
package initial_test

import (
	"bytes"
	"context"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type disk struct{}

var _ u.InitialVerifier = disk{}

func (disk) Spec() f.Spec { return f.Spec{Name: "new", Version: "1"} }
func (disk) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("unexpected enumeration")
}
func (disk) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, 4)
	return f.Probe{Matched: ok && string(b) == "disk", VolumeID: "fresh", BlockSize: 512}, e
}

func (d disk) InitialAllocation(ctx context.Context, v f.Volume) (u.Provider, string, error) {
	m, e := v.Single()
	if e != nil {
		return nil, "", e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, 512)
	if e != nil || !ok || m.Size != 4096 || string(b[:8]) != "diskINIT" || !bytes.Equal(b[9:], make([]byte, 503)) {
		return nil, "", e
	}
	// Only the fixed header and its replica may be reserved.
	if b[8] != 0x81 {
		return nil, "", nil
	}
	replica, ok, e := f.Exact(ctx, m.View, 3584, 512)
	if e != nil || !ok || !bytes.Equal(replica, b) {
		return nil, "", e
	}
	return d, "matched initial header, bitmap and replica", nil
}
func (disk) Allocation(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, e := v.Single()
	if e != nil {
		return e
	}
	b, ok, e := f.Exact(ctx, m.View, 8, 1)
	if e != nil {
		return e
	}
	if !ok {
		return f.ErrGap
	}
	return q.Units(ctx, f.Span{Length: 4096}, 512, "bitmap", func(i int64) (u.Kind, error) {
		if b[0]&(1<<i) != 0 {
			return u.Used, nil
		}
		return u.Free, nil
	}, emit)
}
func (disk) AllocationHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	return emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: "no retained event history"})
}
func TestInitialMap(t *testing.T) {
	for _, bad := range []bool{false, true} {
		b := make([]byte, 4096)
		copy(b, "diskINIT")
		b[8] = 0x81
		copy(b[3584:], b[:512])
		if bad {
			b[4095] = 1
		}
		view, e := f.ReaderView("input", "1", bytes.NewReader(b), 4096, nil)
		if e != nil {
			t.Fatal(e)
		}
		v, e := f.NewVolume("volume", "A", []f.Member{{ID: "data", Role: "data", Version: "1", View: view, Size: 4096}})
		if e != nil {
			t.Fatal(e)
		}
		d := disk{}
		ctx := t.Context()
		p, e := d.Probe(ctx, v)
		if e != nil {
			t.Fatal(e)
		}
		a, e := u.VerifyInitial(ctx, d, v, p)
		if e != nil || bad != (a == nil) {
			t.Fatal(e, a)
		}
		if bad {
			continue
		}
		for _, start := range []int64{511, 512, 3072, 3073} {
			q := u.Query{Member: "data", Span: f.Span{Offset: start, Length: 512}}
			old := u.PriorFile{Key: f.Key{Volume: "old", Object: "journal"}, Size: 512, Extents: []u.PriorExtent{{Span: f.Span{Length: 512}, Physical: start}}}
			ok, e := a.CheckFree(ctx, v, q, old, 32)
			if e != nil || ok != (start >= 512 && start <= 3072) {
				t.Fatal(start, ok, e)
			}
			review, e := a.Provisional(ctx, v, q, "old", 32)
			if e != nil {
				t.Fatal(e)
			}
			partial, e := review.Assess(ctx, v, q.Member, old)
			if e != nil || partial.VerifyContent != 0 || partial.Unknown+partial.CurrentUse != 512 || ok && (partial.Unknown != 512 || partial.Segments[0].Disposition != u.InitialFree) {
				t.Fatal(e, partial)
			}
			// No event history is invented by the initial map.
			r, e := u.InspectPrior(ctx, d, v, q, old, 32)
			if e != nil || r.Prior.VerifyContent != 0 {
				t.Fatal(e, r.Prior)
			}
		}
	}
}

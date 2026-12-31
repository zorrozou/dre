package xfs

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Four large groups, one free extent per group, no readable data.
// Simulate metadata I/O errors separately from known holes in the view.
type inspectionDisk struct {
	failAt     int64
	fail       error
	pages      []int64
	unexpected int
	changed    bool
}

func (r *inspectionDisk) ReadAt(b []byte, off int64) (int, error) {
	if off == r.failAt && r.fail != nil {
		return 0, r.fail
	}
	local := off % v4TestStride
	if len(b) == 512 && local < 1536 {
		n, e := (&measuredV4{groups: 4}).ReadAt(b, off)
		if local == 512 {
			be.PutUint32(b[52:], 7)
			be.PutUint32(b[56:], 7)
		}
		if off == 0 && r.changed {
			b[116] ^= 1
		}
		return n, e
	}
	if len(b) != 4096 || local%4096 != 0 || local < 4096 || local > 3*4096 {
		r.unexpected++
		return 0, f.ErrBudget
	}
	clear(b)
	r.pages = append(r.pages, off)
	copy(b, []string{"", "ABTB", "ABTC", "IABT"}[local/4096])
	be.PutUint64(b[8:], ^uint64(0))
	if local < 3*4096 {
		be.PutUint16(b[6:], 1)
		be.PutUint32(b[16:], 12)
		be.PutUint32(b[20:], 7)
	}
	return len(b), nil
}

// A block device I/O fault becomes an unreadable piece in ReaderView.
// Emulate limits and application errors above that adapter, at the level
// at which an engine job actually enforces its budget.
type inspectionFailure struct {
	f.View
	at  int64
	err error
}

func (v inspectionFailure) Read(ctx context.Context, s f.Span, emit func(f.Piece) error) error {
	if v.at >= s.Offset && v.at < s.End() {
		return v.err
	}
	return v.View.Read(ctx, s, emit)
}

func (r *inspectionDisk) volume(t *testing.T, gaps ...f.Span) f.Volume {
	t.Helper()
	const size = 4 * v4TestStride
	v, e := f.ReaderView("data", "v1", r, size, gaps)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("one", "1", []f.Member{{ID: "data", Role: "data", Version: "v1", Size: size, View: v}})
	if e != nil {
		t.Fatal(e)
	}
	return vol
}
func TestV4Inspection(t *testing.T) {
	ctx := t.Context()
	d := probeV4Driver(t)
	p, ok := u.ForInspection(d, true)
	if !ok {
		t.Fatal("missing V4 inspector")
	}
	if d.(u.MemberScope).AcceptAllocation(f.Slot{ID: "data", Role: "data", Size: 4 * v4TestStride}) {
		t.Fatal("general V5 capability leaked")
	}
	if _, historical := p.(u.Historian); historical {
		t.Fatal("unexpected historian")
	}
	for _, k := range []string{"v4", "backup", "surviving-groups", "truncated"} {
		other, e := (Driver{}).SelectMethods([]string{k})
		if e != nil {
			t.Fatal(k, e)
		}
		if _, ok := u.ForInspection(other, true); ok {
			t.Fatal("unexpected method", k)
		}
	}
	const start = 2 * v4TestStride
	q := u.Query{Member: "data", Span: f.Span{Offset: start + 3, Length: 20*4096 - 5}}
	r := &inspectionDisk{}
	v := r.volume(t)
	a, err := u.Inspect(ctx, p, v, q, false, 4)
	if err != nil || a.Free != 7*4096 || a.Occupied != q.Length-a.Free || len(a.Segments) != 4 || a.Segments[0].Allocation != u.Reserved || a.Segments[0].Length != 4*4096-3 || a.Status != "completed" {
		t.Fatal(a, err)
	}
	if len(r.pages) != 3 || r.unexpected != 0 {
		t.Fatal("unexpected trees", r)
	}
	for i, at := range r.pages {
		if at != start+4096*int64(i+1) {
			t.Fatal("visited unrelated AG", r)
		}
	}
	if a, e := u.Inspect(ctx, p, v, q, false, 3); !errors.Is(e, f.ErrBudget) || len(a.Segments) != 0 {
		t.Fatal(a, e)
	}
	if _, e := u.Inspect(ctx, p, v, q, true, 4); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	if _, e := u.Inspect(ctx, p, v, u.Query{Member: "other", Span: q.Span}, false, 4); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	// The question concerns current free space. A hole over user data
	// does not make that data readable, nor invalidate the paired indexes.
	if a, e := u.Inspect(ctx, p, r.volume(t, f.Span{Offset: start + 13*4096, Length: 1}), q, false, 4); e != nil || a.Free != 7*4096 {
		t.Fatal(a, e)
	}
	if a, e := u.Inspect(ctx, p, r.volume(t, f.Span{Offset: start + 2*4096, Length: 1}), q, false, 4); e != nil || a.Unknown != q.Length || a.Free != 0 || a.Status != "partial" {
		t.Fatal(a, e)
	}
	seen := 0
	halt := errors.New("test stop")
	if e := p.Allocation(ctx, v, a.Probe, q, func(u.Observation) error { seen++; return halt }); e != halt || seen != 1 {
		t.Fatal(e, seen)
	}
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	seen = 0
	if e := p.Allocation(cancelled, v, a.Probe, q, func(u.Observation) error { seen++; cancel(); return nil }); !errors.Is(e, context.Canceled) || seen != 1 {
		t.Fatal(e, seen)
	}
	r.failAt = start + 2*4096
	r.fail = context.Canceled
	if _, e := u.Inspect(ctx, p, v, q, false, 4); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	r.fail = halt
	if a, e := u.Inspect(ctx, p, v, q, false, 4); e != nil || a.Unknown != q.Length || a.Free != 0 {
		t.Fatal(a, e)
	}
	r.fail = nil
	for _, e := range []error{f.ErrBudget, context.Canceled, halt} {
		m, _ := v.Single()
		m.View = inspectionFailure{m.View, r.failAt, e}
		stopped, err := f.NewVolume("one", "1", []f.Member{m})
		if err != nil {
			t.Fatal(err)
		}
		if a, got := u.Inspect(ctx, p, stopped, q, false, 4); !errors.Is(got, e) || len(a.Segments) > 0 {
			t.Fatal(a, got, e)
		}
	}
	r.changed = true
	if e := p.Allocation(ctx, v, a.Probe, q, func(u.Observation) error { t.Fatal("stale binding"); return nil }); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("changed header", e)
	}
	if r.unexpected != 0 {
		t.Fatal("unexpected I/O", r)
	}
}

// Package allocation provides a compile-tested, external provider example.
package allocation_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type demo struct{}

func (demo) Spec() f.Spec { return f.Spec{Name: "smallmap", Version: "1"} }
func (demo) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "example", BlockSize: 16}, nil
}
func (demo) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("an allocation query must never open a file scanner")
}
func (demo) Allocation(ctx context.Context, v f.Volume, _ f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, ok := v.Member(q.Member)
	if !ok || m.View == nil {
		return f.ErrRange
	}
	// One byte describes eight 16-byte units after a fixed 16-byte header.
	b, readable, e := f.Exact(ctx, m.View, 0, 1)
	if e != nil || !readable {
		return e
	}
	return q.Units(ctx, f.Span{Offset: 16, Length: 128}, 16, "map byte 0", func(i int64) (u.Kind, error) {
		if b[0]&(1<<i) != 0 {
			return u.Used, nil
		}
		return u.Free, nil
	}, emit)
}
func (demo) AllocationHistory(_ context.Context, _ f.Volume, _ f.Probe, q u.Query, emit func(u.Observation) error) error {
	// This toy format has a known earlier allocation in the third unit.
	if w, ok := q.Clip(f.Span{Offset: 48, Length: 16}); ok {
		return emit(u.Observation{Span: w, Kind: u.Claimed, Source: "sample event", Owner: "another", At: u.Stamp{Timeline: "example", Order: 3}, Confirmed: true})
	}
	return nil
}
func TestInspect(t *testing.T) {
	eng, e := dre.New(demo{})
	if e != nil {
		t.Fatal(e)
	}
	src := filepath.Join(t.TempDir(), "disk")
	b := make([]byte, 144)
	b[0] = 2
	if e = os.WriteFile(src, b, 0400); e != nil {
		t.Fatal(e)
	}
	req := dre.Request{Source: src, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"smallmap"}, InspectAllocation: dre.Span{Offset: 18, Length: 39}, AllocationHistory: true}
	p, e := eng.Plan(req)
	if e != nil {
		t.Fatal(e)
	}
	grant := dre.Grant{PlanID: p.ID}
	r, e := eng.Run(context.Background(), p, grant)
	if e != nil || r.Allocation == nil {
		t.Fatal(r, e)
	}
	a := r.Allocation
	if a.Free != 23 || a.Occupied != 16 || !a.Segments[2].Unordered || r.Summary.ReadBytes != 1 || len(r.Candidates) != 0 || len(r.Receipts) != 0 {
		t.Fatal(a, r.Summary)
	}
	again, e := eng.Resume(context.Background(), p, grant)
	if e != nil || !reflect.DeepEqual(r.Allocation, again.Allocation) {
		t.Fatal(e, again.Allocation)
	}
}

// File offsets and physical offsets have different order. The middle
// two bytes have no known source. They must not become zeros.
func TestPriorMap(t *testing.T) {
	eng, e := dre.New(demo{})
	if e != nil {
		t.Fatal(e)
	}
	src := filepath.Join(t.TempDir(), "disk")
	b := make([]byte, 144)
	b[0] = 2
	if e = os.WriteFile(src, b, 0400); e != nil {
		t.Fatal(e)
	}
	prior := &dre.PriorFile{Key: dre.FileKey{Volume: "earlier", Object: "17"}, Size: 23, Extents: []dre.PriorExtent{
		{Span: dre.Span{Offset: 10, Length: 13}, Physical: 30},
		{Span: dre.Span{Offset: 0, Length: 8}, Physical: 48},
	}}
	req := dre.Request{Source: src, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"smallmap"}, PriorFile: prior}
	p, e := eng.Plan(req)
	if e != nil {
		t.Fatal(e)
	}
	prior.Extents[0].Offset = 99
	if !p.Request.AllocationHistory || p.Request.InspectAllocation != (dre.Span{Offset: 30, Length: 26}) || p.Request.PriorFile.Extents[1].Offset != 10 {
		t.Fatal(p)
	}
	grant := dre.Grant{PlanID: p.ID}
	r, e := eng.Run(context.Background(), p, grant)
	if e != nil || r.Allocation == nil || r.Allocation.Prior == nil {
		t.Fatal(e, r)
	}
	a := r.Allocation.Prior
	if a.CurrentUse != 11 || a.HistoryUse != 8 || a.Unknown != 2 || a.VerifyContent != 2 || r.Summary.ReadBytes != 1 || len(r.Receipts) != 0 {
		t.Fatal(a, r)
	}
	again, e := eng.Resume(context.Background(), p, grant)
	if e != nil || !reflect.DeepEqual(r.Allocation, again.Allocation) {
		t.Fatal(e)
	}
	p.Request.PriorFile.Extents[0].Physical++
	if _, e = eng.Resume(context.Background(), p, grant); e == nil {
		t.Fatal("accepted changed mapping")
	}
}

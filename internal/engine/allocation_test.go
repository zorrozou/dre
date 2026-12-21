package engine_test

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/job"
	d "github.com/zorrozou/dre/pkg/dre"
)

func TestAllocationAuthorization(t *testing.T) {
	q := sample(t, make([]byte, 8192))
	q.Drivers = []string{"ext4"}
	q.InspectAllocation = d.Span{Offset: 1, Length: 130}
	p, g := plan(t, q)
	if p.Request.AllocationMember != "data" || !strings.Contains(p.Algorithm, "+allocation/1") {
		t.Fatal(p)
	}
	for _, change := range []func(*d.Request){
		func(r *d.Request) { r.IncludeLive = true }, func(r *d.Request) { r.Directory = "name" },
		func(r *d.Request) { r.AllowPartial = true }, func(r *d.Request) { r.OuterOnly = true },
		func(r *d.Request) { r.FindVolumes = true }, func(r *d.Request) { r.LayoutOnly = true },
		func(r *d.Request) { r.InspectMD = true }, func(r *d.Request) { r.InspectLVM = true },
		func(r *d.Request) { r.AllocationMember = "undeclared" }, func(r *d.Request) { r.InspectAllocation.Length = 8192 },
		func(r *d.Request) { r.InspectAllocation.Length = 0 }, func(r *d.Request) { r.InspectAllocation = d.Span{}; r.AllocationHistory = true },
		func(r *d.Request) { r.InspectAllocation = d.Span{}; r.AllocationMember = "data" },
		func(r *d.Request) { r.Drivers = nil }, func(r *d.Request) { r.Drivers = []string{"ntfs", "xfs"} },
		func(r *d.Request) { r.Drivers = []string{"lucene"} }, func(r *d.Request) { r.Drivers = []string{"overlay"} },
	} {
		other := q
		change(&other)
		if _, e := d.Plan(other); e == nil {
			t.Fatal("accepted", other)
		}
	}
	changed := p
	changed.Request.InspectAllocation.Length++
	if _, e := d.Run(context.Background(), changed, g); e == nil {
		t.Fatal("accepted changed scope")
	}
	if names, e := os.ReadDir(q.Work); e != nil || len(names) != 0 {
		t.Fatal(e, names)
	}
	r, e := d.Run(context.Background(), p, g)
	if e != nil || r.Allocation == nil || r.Allocation.Status != "not_matched" || r.Allocation.Unknown != 130 || r.Summary.Status != "partial" || r.Summary.ReadBytes != 1024 {
		t.Fatal(r, e)
	}
	again, e := d.Resume(context.Background(), p, g)
	if e != nil || !reflect.DeepEqual(again.Allocation, r.Allocation) {
		t.Fatal(again, e)
	}
	s, e := job.Open(p.Request.Work, p.WorkObject, p.ID, true, false)
	if e != nil {
		t.Fatal(e)
	}
	state, e := s.Load(p.ID)
	if e != nil {
		t.Fatal(e)
	}
	state.Report.Allocation.Unknown--
	if e = s.Save(state); e != nil {
		t.Fatal(e)
	}
	s.Close()
	if _, e = d.Resume(context.Background(), p, g); !errors.Is(e, d.ErrIdentity) {
		t.Fatal(e)
	}
}
func TestAllocationReadBudget(t *testing.T) {
	q := sample(t, make([]byte, 8192))
	q.Drivers = []string{"ext4"}
	q.InspectAllocation = d.Span{Length: 256}
	q.Budget.ReadBytes = 1024
	p, g := plan(t, q)
	if _, e := d.Run(context.Background(), p, g); e != nil {
		t.Fatal(e)
	}
	if _, e := d.Resume(context.Background(), p, g); !errors.Is(e, d.ErrBudget) {
		t.Fatal(e)
	}
}

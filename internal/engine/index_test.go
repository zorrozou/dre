package engine_test

import (
	"context"
	"errors"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"os"
	"strings"
	"testing"
)

type cachedOnly struct {
	inventoryDriver
	version string
}

func (d cachedOnly) Spec() f.Spec { return f.Spec{Name: "item", Version: d.version} }
func (d cachedOnly) Probe(context.Context, f.Volume) (f.Probe, error) {
	panic("a valid index must replace enumeration")
}
func (d cachedOnly) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("unexpected driver open")
}

func TestIndexBinding(t *testing.T) {
	ctx := t.Context()
	q := sample(t, []byte("A11112222"))
	reg, e := driver.New(inventoryDriver{})
	if e != nil {
		t.Fatal(e)
	}
	q.Drivers = []string{"item"}
	q.ListOnly = true
	q.SaveIndex = true
	original, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	r, e := engine.RunWith(reg, ctx, original, d.Grant{PlanID: original.ID}, false, nil)
	if e != nil || r.Summary.ReadBytes != 10 || len(r.Summary.IndexID) != 129 || !strings.HasPrefix(r.Summary.IndexID, original.ID+".") {
		t.Fatal(e, r)
	}
	q.SaveIndex = false
	q.ListOnly = false
	q.FromIndex = r.Summary.IndexID
	q.CandidateIDs = []string{r.Candidates[0].ID}
	cached, e := driver.New(cachedOnly{version: "1"})
	if e != nil {
		t.Fatal(e)
	}
	upgraded, e := driver.New(cachedOnly{version: "2"})
	if e != nil {
		t.Fatal(e)
	}
	run := func(request d.Request, reg driver.Registry) (d.Report, error) {
		plan, e := policy.PlanWith(reg, request)
		if e != nil {
			return d.Report{}, e
		}
		return engine.RunWith(reg, ctx, plan, d.Grant{PlanID: plan.ID}, false, nil)
	}
	if _, e = run(q, upgraded); !errors.Is(e, d.ErrIdentity) {
		t.Fatal("driver upgrade", e)
	}
	accepted, e := run(q, cached)
	if e != nil || accepted.Summary.ReusedIndex != q.FromIndex || accepted.Summary.ReadBytes != 17 || len(accepted.Receipts) != 1 {
		t.Fatal(accepted, e)
	}
	// A regular, internally checksummed checkpoint with a changed candidate
	// must not match the approved index seal.
	sh, e := job.Open(q.Work, original.WorkObject, original.ID, true, false)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := sh.Load(original.ID)
	if e != nil {
		sh.Close()
		t.Fatal(e)
	}
	saved.Report.Candidates[1].File.Runs[0].Physical = 2
	if e = sh.Save(saved); e != nil {
		sh.Close()
		t.Fatal(e)
	}
	sh.Close()
	q.CandidateIDs = []string{r.Candidates[1].ID}
	if _, e = run(q, cached); !errors.Is(e, d.ErrIdentity) {
		t.Fatal("changed candidate", e)
	}
	entries, e := os.ReadDir(q.Output)
	if e != nil || len(entries) != 1 {
		t.Fatal("unexpected delivery", e, entries)
	}
	q.FromIndex = ""
	q.CandidateIDs = nil
	q.SaveIndex = true
	p, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	grant := d.Grant{PlanID: p.ID}
	stop := errors.New("interrupt")
	partial, e := engine.RunWith(reg, ctx, p, grant, false, func(stage string) error {
		if stage == "validated" {
			return stop
		}
		return nil
	})
	if !errors.Is(e, stop) || partial.Summary.IndexID != "" {
		t.Fatal(e, partial)
	}
	complete, e := engine.RunWith(reg, ctx, p, grant, true, nil)
	if e != nil || complete.Summary.IndexID == "" || len(complete.Receipts) != 2 {
		t.Fatal(e, complete)
	}
	again, e := engine.RunWith(reg, ctx, p, grant, true, nil)
	if e != nil || again.Summary.IndexID != complete.Summary.IndexID {
		t.Fatal("unstable", again, e)
	}
	q.SaveIndex = false
	q.FromIndex = again.Summary.IndexID
	q.CandidateIDs = []string{r.Candidates[0].ID}
	q.Budget.WriteBytes = 3
	if _, e = run(q, cached); !errors.Is(e, d.ErrBudget) {
		t.Fatal("old grant", e)
	}
	q.Budget.WriteBytes = 4
	if subset, e := run(q, cached); e != nil || len(subset.Receipts) != 1 || subset.Summary.Written != 4 {
		t.Fatal(subset, e)
	}
}

package engine_test

import (
	"context"
	"errors"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/export"
	"github.com/zorrozou/dre/internal/policy"
	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"os"
	"strings"
	"testing"
)

type inventoryDriver struct{ drift bool }

func (inventoryDriver) Spec() f.Spec { return f.Spec{Name: "item", Version: "1"} }
func (inventoryDriver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	return f.Probe{VolumeID: "v", Matched: true, Reason: "sample"}, nil
}
func (d inventoryDriver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, 1)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	if d.drift {
		b = []byte("Z")
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if cursor > 1 || limit < 1 {
			return f.Batch{}, f.ErrRange
		}
		o := f.Object{Key: f.Key{Volume: "v", Object: "3", Generation: string(b) + string(rune('0'+cursor))}, Status: f.Deleted,
			Size: 4, Links: []f.Link{{Path: []string{"a/x", "b/x"}[cursor], Proven: true, Visibility: f.Deleted, Reason: "record"}},
			Runs: []f.Run{{Span: f.Span{Length: 4}, Member: "data", Physical: 1 + int64(cursor)*4, State: f.Data}}}
		return f.Batch{Objects: []f.Object{o}, Next: cursor + 1, Done: cursor == 1}, nil
	}), nil
}

func TestListAndSelection(t *testing.T) {
	ctx := t.Context()
	q := sample(t, []byte("A11112222"))
	reg, e := driver.New(inventoryDriver{})
	if e != nil {
		t.Fatal(e)
	}
	q.Drivers = []string{"item"}
	dest := q.Output
	q.Output = ""
	q.ListOnly = true
	q.Budget.ReadBytes = 3
	p, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	grant := d.Grant{PlanID: p.ID}
	halt := errors.New("test pause")
	r, e := engine.RunWith(reg, ctx, p, grant, false, func(h string) error {
		if h == "created" {
			return halt
		}
		return nil
	})
	if !errors.Is(e, halt) || r.Summary.Written != 0 {
		t.Fatal(e)
	}
	r, e = engine.RunWith(reg, ctx, p, grant, true, nil)
	if e != nil || r.Summary.ReadBytes != 1 || r.Summary.Delivered != 0 || len(r.Candidates) != 2 || !r.Summary.ListOnly {
		t.Fatal(r, e)
	}
	one := r.Candidates[0]
	if one.Grade != "listed" || one.Readable != 0 || len(one.Content) != 0 {
		t.Fatal(one)
	}
	if _, e = export.Parts(p, one, nil); e != d.ErrGrant {
		t.Fatal("listing export", e)
	}
	q.ListOnly = false
	if _, e = policy.PlanWith(reg, q); e == nil {
		t.Fatal("output missing")
	}
	q.Output = dest
	q.Budget.ReadBytes = 0
	q.CandidateIDs = []string{one.ID}
	actual, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = engine.RunWith(reg, ctx, actual, grant, false, nil); e != d.ErrGrant {
		t.Fatal("listing upgraded", e)
	}
	if _, e = export.Parts(actual, r.Candidates[1], nil); e != d.ErrGrant {
		t.Fatal("added candidate", e)
	}
	real := d.Grant{PlanID: actual.ID}
	_, e = engine.RunWith(reg, ctx, actual, real, false, func(h string) error {
		if h == "validated" {
			return halt
		}
		return nil
	})
	if !errors.Is(e, halt) {
		t.Fatal(e)
	}
	r, e = engine.RunWith(reg, ctx, actual, real, true, nil)
	if e != nil || len(r.Receipts) != 1 || r.Receipts[0].CandidateID != one.ID || r.Summary.Written != 4 {
		t.Fatal(r, e)
	}
	q.CandidateIDs = nil
	q.ObjectIDs = []string{"3"}
	p2, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	r, e = engine.RunWith(reg, ctx, p2, d.Grant{PlanID: p2.ID}, false, nil)
	if e != nil || len(r.Receipts) != 0 || len(r.Summary.AmbiguousObjects) != 1 || r.Summary.Withheld != 2 {
		t.Fatal(r, e)
	}
	q.Directory = "b"
	p3, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	r, e = engine.RunWith(reg, ctx, p3, d.Grant{PlanID: p3.ID}, false, nil)
	if e != nil || len(r.Receipts) != 1 || r.Receipts[0].CandidateID == one.ID {
		t.Fatal(r, e)
	}
	// Replay the same grant with a driver returning different records while
	// erroneously keeping its version. No disk file changed in this check.
	changed, e := driver.New(inventoryDriver{drift: true})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = engine.RunWith(changed, ctx, p, grant, true, nil); !errors.Is(e, d.ErrIdentity) {
		t.Fatal("metadata drift", e)
	}
	last, e := d.Query(q.Work, p.ID)
	if e != nil || last.Candidates[0].ID != one.ID || last.Summary.Status != "blocked" {
		t.Fatal(e, last)
	}
	if _, e = engine.RunWith(reg, ctx, p, grant, true, nil); e != nil {
		t.Fatal(e)
	}
	info, e := os.Stat(q.Source)
	if e != nil {
		t.Fatal(e)
	}
	replace := func(s string) {
		t.Helper()
		if e := os.Chmod(q.Source, 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(q.Source, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Chmod(q.Source, 0400); e != nil {
			t.Fatal(e)
		}
		if e := os.Chtimes(q.Source, info.ModTime(), info.ModTime()); e != nil {
			t.Fatal(e)
		}
	}
	replace("Aabcd2222")
	// Physical content is bound for recovery, even with the mtime restored.
	// Platforms exposing an inode change time reject the listing plan too.
	if _, e = engine.RunWith(reg, ctx, actual, real, true, nil); !errors.Is(e, d.ErrIdentity) {
		t.Fatal("changed content", e)
	}
	replan, e := policy.PlanWith(reg, p.Request)
	if e != nil {
		t.Fatal(e)
	}
	if replan.ID != p.ID {
		if _, e = engine.RunWith(reg, ctx, p, grant, true, nil); !errors.Is(e, d.ErrIdentity) {
			t.Fatal("changed identity", e)
		}
	}
	for _, set := range [][]string{{"bad", "bad"}, {"", "ok"}, {strings.Repeat("a", 1025)}, make([]string, 4097)} {
		q.ObjectIDs = set
		if _, e = policy.PlanWith(reg, q); e == nil {
			t.Fatal("invalid IDs")
		}
	}
}

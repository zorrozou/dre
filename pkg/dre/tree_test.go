package dre_test

import (
	"context"
	"errors"
	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"math"
	"reflect"
	"testing"
)

func TestBrowse(t *testing.T) {
	ctx := t.Context()
	live := func(p string) f.Link { return f.Link{Path: p, Proven: true, Visibility: f.Visible, Reason: "exact"} }
	file := func(id, snap string, links ...f.Link) dre.Candidate {
		return dre.Candidate{ID: id, Driver: "volume", File: &f.Object{Key: dre.FileKey{Volume: "x", Tree: "t", Object: "42", Snapshot: snap}, Links: links, Status: f.Live}, Grade: "mapped", Region: f.Span{Length: 3}}
	}
	hidden := live("dir/other")
	hidden.Visibility = f.Hidden
	stale := live("dir/was")
	stale.Proven = false
	bad := live("dir/../outside")
	a := file("a", "new", live("dir/x"), live("dir/x"), live("dir/b"), live("dir2/else"), hidden, stale, bad)
	b := file("b", "old", live("dir/x"))
	c := file("c", "old")
	c.File.Key.Stream = "other"
	d := dre.Candidate{ID: "d", Driver: "carver", Correlation: &dre.Correlation{DeliverVia: "a"}}
	r := dre.Report{Candidates: []dre.Candidate{a, b, c, d}, Receipts: []dre.Receipt{
		{CandidateID: "a", File: "a.bin", Verified: true, Logical: f.Span{Length: 3}},
		{CandidateID: "b", File: "b1.part", Verified: true, Logical: f.Span{Length: 1}},
		{CandidateID: "b", File: "b2.part", Verified: true, Logical: f.Span{Offset: 2, Length: 1}},
	}}
	page, err := dre.Browse(ctx, r, dre.TreeQuery{})
	if err != nil || page.Rows != 2 || page.Counts != (dre.TreeCounts{Paths: 4, Candidates: 2, Deliveries: 3, Written: 5}) || page.Entries[0].Paths != 3 || page.Entries[0].Candidates != 2 || page.Entries[1].Name != "dir2" || len(page.Targets) != 0 {
		t.Fatal(page, err)
	}
	q := dre.TreeQuery{Directory: "dir", Driver: "volume", Object: "42"}
	p, err := dre.Browse(ctx, r, q)
	if err != nil || p.Rows != 3 || p.Counts.Paths != 3 || p.Counts.Candidates != 2 || p.Next != 0 || len(p.Targets) != 2 {
		t.Fatal(p, err)
	}
	for i, row := range p.Entries {
		if row.Kind != "file" || row.Visibility != f.Visible || *row.TargetIndex != []int{0, 0, 1}[i] || row.Name != []string{"b", "x", "x"}[i] {
			t.Fatal(row)
		}
	}
	if p.Targets[0].Single == nil || p.Targets[1].Single != nil || p.Targets[1].Written != 2 || p.Targets[1].Key.Snapshot != "old" {
		t.Fatal(p.Targets)
	}
	q.Limit = 1
	for i := 0; i < 3; i++ {
		pg, e := dre.Browse(ctx, r, q)
		if e != nil || len(pg.Targets) != 1 || *pg.Entries[0].TargetIndex != 0 || pg.Next != (i+1)%3 || !reflect.DeepEqual(pg.Targets[0], p.Targets[*p.Entries[i].TargetIndex]) {
			t.Fatal(i, pg, e)
		}
		q.Offset = pg.Next
	}
	u, e := dre.Browse(ctx, r, dre.TreeQuery{Unplaced: true})
	if e != nil || u.Rows != 5 || len(u.Targets) != 3 || u.Counts != (dre.TreeCounts{Candidates: 3, Hints: 3, Unnamed: 2, Deliveries: 1, Written: 3}) || u.Targets[0].Via != "a" || u.Targets[0].Receipts != 0 {
		t.Fatal(u, e)
	}
	pg, e := dre.Browse(ctx, r, dre.TreeQuery{Directory: "di"})
	if e != nil || pg.Rows != 0 {
		t.Fatal("prefix", pg, e)
	}
	for _, q := range []dre.TreeQuery{{Limit: -1}, {Limit: 257}, {Offset: -1}, {Offset: 3}, {Offset: math.MaxInt}, {Directory: ".."}, {Directory: "/dir"}, {Directory: "dir", Unplaced: true}} {
		if _, e := dre.Browse(ctx, r, q); !errors.Is(e, dre.ErrRange) {
			t.Fatal(q, e)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := dre.Browse(cancelled, r, q); e != context.Canceled {
		t.Fatal("cancel", e)
	}
	if _, e := dre.QueryTree(cancelled, "", "", q); e != context.Canceled {
		t.Fatal("query cancel", e)
	}
	r.Receipts[0].File = "../a"
	if _, e := dre.Browse(ctx, r, q); e != dre.ErrCorrupt {
		t.Fatal("receipt", e)
	}
	r.Receipts = nil
	r.Candidates = append(r.Candidates, a)
	if _, e := dre.Browse(ctx, r, q); e != dre.ErrCorrupt {
		t.Fatal("duplicate", e)
	}
}

package compare

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

func TestCoverageOracle(t *testing.T) {
	rng := rand.New(rand.NewPCG(39, 13))
	rounds := 20000
	if testing.Short() {
		rounds = 500
	}
	for i := 0; i < rounds; i++ {
		n := 1 + rng.IntN(96)
		first, second := make([]c.Receipt, n), make([]c.Receipt, n)
		makeEntry := func(cells []c.Receipt) *entry {
			e := &entry{x: &c.Candidate{ID: "raw"}}
			for j := 0; j < n; {
				size := min(n-j, rng.IntN(7)+1)
				if rng.IntN(3) > 0 {
					r := c.Receipt{Logical: c.Span{Offset: int64(j), Length: int64(size)}, SHA256: []string{"a", "b"}[rng.IntN(2)]}
					e.receipts = append(e.receipts, r)
					for k := j; k < j+size; k++ {
						cells[k] = r
					}
				}
				j += size
			}
			return e
		}
		d, err := difference("raw", makeEntry(first), makeEntry(second))
		if err != nil {
			t.Fatal(err)
		}
		var want Bytes
		var add, remove []c.Span
		for j := range first {
			a, b := first[j], second[j]
			one := c.Span{Offset: int64(j), Length: 1}
			switch {
			case a.SHA256 == "" && b.SHA256 == "":
				continue
			case a.SHA256 == "":
				want.Added++
				add = append(add, one)
			case b.SHA256 == "":
				want.Removed++
				remove = append(remove, one)
			case a.Logical != b.Logical:
				want.Unresolved++
			case a.SHA256 == b.SHA256:
				want.Equal++
			default:
				want.Different++
			}
		}
		contains := func(list, atoms []c.Span) bool {
			var got []c.Span
			for j, s := range list {
				if !s.Valid() || j > 0 && list[j-1].End() >= s.Offset {
					return false
				}
				for k := s.Offset; k < s.End(); k++ {
					got = append(got, c.Span{Offset: k, Length: 1})
				}
			}
			return reflect.DeepEqual(got, atoms)
		}
		if want != d.Bytes || !d.Truncated && (!contains(d.Added, add) || !contains(d.Removed, remove)) {
			t.Fatal(i, d, want)
		}
	}
}

func TestBoundedRanges(t *testing.T) {
	r := &entry{x: &c.Candidate{}}
	for i := int64(0); i < 80; i += 2 {
		r.receipts = append(r.receipts, c.Receipt{Logical: c.Span{Offset: i, Length: 1}})
	}
	d, e := difference("a", nil, r)
	if e != nil || len(d.Added) != 16 || d.Bytes.Added != 40 || !d.Truncated {
		t.Fatal(d, e)
	}
	r.receipts = []c.Receipt{{Logical: c.Span{Offset: math.MaxInt64 - 2, Length: 2}}}
	d, e = difference("a", r, nil)
	if e != nil || len(d.Removed) != 1 || d.Removed[0].End() != math.MaxInt64 || d.Bytes.Removed != 2 {
		t.Fatal(d, e)
	}
}

func TestInvalidEvidence(t *testing.T) {
	makeReport := func() c.Report {
		x := c.Candidate{Driver: "lucene", ID: "one", ViewID: "raw", Region: c.Span{Offset: 77, Length: 10}, Readable: 5, Grade: "partial", Disposition: "fragments"}
		r := c.Report{Candidates: []c.Candidate{x}, Summary: c.Summary{Written: 5}}
		for i, s := range []c.Span{{Offset: 7, Length: 3}, {Offset: 1, Length: 2}} {
			r.Receipts = append(r.Receipts, c.Receipt{File: fmt.Sprintf("one-%d.part", i), Verified: true, CandidateID: x.ID, Logical: s, SHA256: strings.Repeat("1", 64)})
		}
		return r
	}
	r := makeReport()
	m, n, e := inventory(t.Context(), r, c.Request{})
	if e != nil || n.Written != 5 || n.Whole != 0 || m["one"].receipts[0].Logical.Offset != 1 || r.Receipts[0].Logical.Offset != 7 {
		t.Fatal(m, n, e)
	}
	for i, edit := range []func(*c.Report){
		func(r *c.Report) { r.Receipts[0].Verified = false },
		func(r *c.Report) { r.Receipts[0].Logical.Offset = 2 },
		func(r *c.Report) { r.Receipts[0].Logical.Offset = math.MaxInt64 },
		func(r *c.Report) { r.Receipts[0].Logical.Offset = 9 },
		func(r *c.Report) { r.Receipts[0].Logical.Length = -1 },
		func(r *c.Report) { r.Receipts[0].CandidateID = "other" },
		func(r *c.Report) { r.Receipts[0].File = "../x" },
		func(r *c.Report) { r.Receipts[0].File = r.Receipts[1].File },
		func(r *c.Report) { r.Receipts[0].SHA256 = "123" },
		func(r *c.Report) { r.Candidates[0].Readable = 6 },
		func(r *c.Report) { r.Candidates[0].Disposition = "withheld" },
		func(r *c.Report) { r.Candidates[0].Disposition = "complete" },
		func(r *c.Report) { r.Candidates[0].NestedReportOnly = true },
		func(r *c.Report) { r.Candidates = append(r.Candidates, r.Candidates[0]) },
		func(r *c.Report) { r.Summary.Written = 0 },
		func(r *c.Report) { r.Receipts = nil; r.Summary.Written = 0 },
	} {
		r := makeReport()
		edit(&r)
		if _, _, e := inventory(t.Context(), r, c.Request{}); e != c.ErrCorrupt {
			t.Fatal(i, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := Build(ctx, nil, nil, Options{}); e != context.Canceled {
		t.Fatal(e)
	}
}

func TestDifferentScope(t *testing.T) {
	for i, edit := range []func(*job.State){
		func(s *job.State) { s.Plan.Algorithm = "changed" },
		func(s *job.State) { s.Plan.Request.AllowPartial = true },
		func(s *job.State) { s.Plan.Request.Directory = "scope" },
		func(s *job.State) { s.Plan.Request.Methods = []string{"normal"} },
		func(s *job.State) { s.Plan.Origin.Object = "same name on another disk" },
		func(s *job.State) { s.Report.LVMAssemblies[0].Version = "other" },
		func(s *job.State) { s.Report.Layout = &c.Layout{Selected: &c.Partition{Number: 1}} },
		func(s *job.State) { s.Report.Assemblies[0].Inventory.Arrays[0].Events++ },
		func(s *job.State) { s.Report.Assemblies[0].Inventory.Arrays[0].Created++ },
		func(s *job.State) { s.Report.Assemblies[0].Inventory.Arrays[0].Members[0] = "b" },
		func(s *job.State) { s.Report.Assemblies[0].Inventory.Arrays[0].Members[1] = "unconfirmed" },
		func(s *job.State) { s.Report.Assemblies[0].Inventory.Arrays[0].Members = []string{"a"} },
		func(s *job.State) { s.Report.Assemblies[0].Inventory.Arrays[0].Members = []string{"a", "", "b"} },
	} {
		fixture := func() *job.State {
			return &job.State{Report: c.Report{
				LVMAssemblies: []c.LVMAssembly{{Version: "initial"}},
				Assemblies:    []c.Assembly{{Array: "md", Inventory: c.MDInventory{Arrays: []c.MDArray{{Array: "md", Members: []string{"a", ""}}}}}},
			}}
		}
		a, b := fixture(), fixture()
		if _, e := scope(a, b); e != nil {
			t.Fatal(e)
		}
		edit(b)
		if _, e := scope(a, b); e == nil {
			t.Fatal(i)
		}
	}
}

package job

import (
	"fmt"
	"math"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func copyRequest(n int64) c.Request {
	return c.Request{CopyToLimit: true, AllowPartial: true, Budget: c.Budget{WriteBytes: n}}
}

func copyItem(i int, n int64) c.Candidate {
	return c.Candidate{ID: fmt.Sprintf("part-%d", i), Driver: "gzip", Grade: "verified", Disposition: "complete", Region: c.Span{Length: n}, Readable: n}
}

func TestCopyScope(t *testing.T) {
	invalid := []func(*c.Request){
		func(q *c.Request) { q.AllowPartial = false }, func(q *c.Request) { q.Budget.WriteBytes = 0 }, func(q *c.Request) { q.Budget.WriteBytes = -4 },
		func(q *c.Request) { q.InspectLVM = true }, func(q *c.Request) { q.LayoutOnly = true }, func(q *c.Request) { q.InspectMD = true }, func(q *c.Request) { q.FindVolumes = true },
		func(q *c.Request) { q.InspectDirectories = true }, func(q *c.Request) { q.ProbeBackups = true }, func(q *c.Request) { q.ProbeBlockSizes = []int64{512} },
		func(q *c.Request) { q.ListOnly = true }, func(q *c.Request) { q.Trim = true }, func(q *c.Request) { q.RawBlockSize = 512 },
		func(q *c.Request) { q.MatchSHA256 = []string{"digest"} }, func(q *c.Request) { q.ExpectedFile = &c.ExpectedFile{Size: 5} },
		func(q *c.Request) {
			q.PriorBlockSize = 512
			q.PriorChain = &c.PriorChainOptions{GapPolicy: "zero-hypothesis"}
		},
	}
	for i, edit := range invalid {
		q := copyRequest(2)
		edit(&q)
		if q.ValidCopyScope() {
			t.Fatal(i)
		}
	}
	q := copyRequest(math.MaxInt64)
	items := []c.Candidate{copyItem(0, math.MaxInt64-7), copyItem(1, 7)}
	plan, e := BuildCopyPlan(q, items)
	if e != nil || plan.Summary.PlannedBytes != math.MaxInt64 || len(plan.Units) != 2 {
		t.Fatal(e, plan)
	}
	items = append(items, copyItem(2, 1))
	if _, e := BuildCopyPlan(q, items); e == nil {
		t.Fatal("overflow")
	}
	items = []c.Candidate{copyItem(0, 1), copyItem(0, 2)}
	if _, e := BuildCopyPlan(q, items); e == nil {
		t.Fatal("duplicate id")
	}
	for _, bad := range []func(*c.Candidate){
		func(a *c.Candidate) { a.AssumedZero = 1 }, func(a *c.Candidate) { a.HypothesisSHA256 = "reference" }, func(a *c.Candidate) { a.CheckedSHA256 = "ref" },
		func(a *c.Candidate) { a.Readable = 0 }, func(a *c.Candidate) { a.Disposition = "fragments" }, func(a *c.Candidate) { a.Grade = "partial" },
	} {
		a := copyItem(1, 4)
		bad(&a)
		if _, e := BuildCopyPlan(copyRequest(4), []c.Candidate{a}); e == nil {
			t.Fatal(a)
		}
	}
}

func FuzzCopyLimit(t *testing.F) {
	for _, n := range []uint16{1, 2, 4, 5, 10, 255, 511, 65535} {
		t.Add([]byte{0, 1, 2, 4, 8, 16, 32, 64, 128, 255}, n)
	}
	t.Fuzz(func(t *testing.T, raw []byte, budget uint16) {
		if len(raw) > 64 {
			return
		}
		cap := int64(budget) + 1
		items := make([]c.Candidate, len(raw))
		var total int64
		for i, b := range raw {
			n := int64(b) + 1
			items[i] = copyItem(i, n)
			total += n
		}
		plan, e := BuildCopyPlan(copyRequest(cap), items)
		s := plan.Summary
		if e != nil || s.PlannedBytes != min(total, cap) || s.EligibleBytes != total || s.EligibleFiles != len(raw) || s.OmittedBytes != max(int64(0), total-cap) || s.PlannedFiles != len(plan.Units) {
			t.Fatal(e, s)
		}
		var used int64
		for i, u := range plan.Units {
			n := int64(raw[i]) + 1
			if u.ID != items[i].ID || u.Logical.Offset != 0 || u.Logical.Length != min(n, cap-used) || u.Logical.Length < 1 {
				t.Fatal(u, s)
			}
			if used+n > cap {
				if i != len(plan.Units)-1 || u.CutFrom != n || s.CutFrom != n || s.CutTo != u.Logical.Length || s.CutCandidate != u.ID {
					t.Fatal(u, s)
				}
			} else if u.CutFrom != 0 {
				t.Fatal(u)
			}
			used += u.Logical.Length
		}
		if used != min(total, cap) {
			t.Fatal(s)
		}
	})
}

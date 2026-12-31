package audit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestWorkbookSelection(t *testing.T) {
	const id = "file"
	h := strings.Repeat("a", 64)
	q := c.Request{Drivers: []string{"zip", "cfb"}}
	x := c.Candidate{ID: id, Driver: "zip", Region: c.Span{Offset: 712, Length: 88}, Grade: "verified", Disposition: "complete", Readable: 88}
	r := c.Receipt{CandidateID: id, File: id + ".bin", Logical: c.Span{Length: 88}, SHA256: h, Verified: true}
	check := func(ctx context.Context, data c.Report, limit int64, ok bool) error {
		t.Helper()
		w := workbookSelection{request: &q, id: id}
		k, e := w.prepare(ctx, &data, limit)
		if ok {
			if e != nil || k != 1 || len(w.buffer()) != 88 || w.hash != h {
				t.Fatal("missing", k, e)
			}
		} else if e == nil || len(w.buffer()) != 0 || w.hash != "" {
			t.Fatal("unexpected bytes", e)
		}
		return e
	}
	cases := []func(*c.Candidate, *c.Receipt){
		func(x *c.Candidate, _ *c.Receipt) { x.Grade = "partial" },
		func(x *c.Candidate, _ *c.Receipt) { x.Disposition = "fragments" },
		func(x *c.Candidate, _ *c.Receipt) { x.Readable-- },
		func(x *c.Candidate, _ *c.Receipt) { x.AssumedZero = 1 },
		func(x *c.Candidate, _ *c.Receipt) { x.Driver = "zip-entry" },
		func(x *c.Candidate, _ *c.Receipt) { x.SelectionExcluded = true },
		func(x *c.Candidate, _ *c.Receipt) { x.NestedReportOnly = true },
		func(x *c.Candidate, _ *c.Receipt) { x.CarveSpace = &c.CarveSpace{State: "used"} },
		func(x *c.Candidate, _ *c.Receipt) { x.CheckedSHA256 = strings.Repeat("b", 64) },
		func(x *c.Candidate, _ *c.Receipt) { x.File = &c.Object{Size: 88} },
		func(_ *c.Candidate, r *c.Receipt) { r.AssumedZero = 1 },
		func(_ *c.Candidate, r *c.Receipt) { r.LimitedFrom = 98 },
		func(_ *c.Candidate, r *c.Receipt) { r.Verified = false },
		func(_ *c.Candidate, r *c.Receipt) { r.File = "wrong.bin" },
		func(_ *c.Candidate, r *c.Receipt) { r.Logical.Offset = 1 },
		func(_ *c.Candidate, r *c.Receipt) { r.Logical.Length-- },
		func(_ *c.Candidate, r *c.Receipt) { r.SHA256 = "invalid" },
	}
	for _, op := range cases {
		a, b := x, r
		op(&a, &b)
		check(t.Context(), c.Report{Candidates: []c.Candidate{a}, Receipts: []c.Receipt{b}}, 88, false)
	}
	for _, bad := range []c.Report{
		{Candidates: []c.Candidate{x, x}, Receipts: []c.Receipt{r}},
		{Candidates: []c.Candidate{x}, Receipts: []c.Receipt{r, r}},
		{Candidates: []c.Candidate{x}},
		{Receipts: []c.Receipt{r}},
	} {
		check(t.Context(), bad, 88, false)
	}
	good := c.Report{Candidates: []c.Candidate{x}, Receipts: []c.Receipt{{CandidateID: "other"}, r}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(check(ctx, good, 88, false), context.Canceled) || !errors.Is(check(t.Context(), good, 87, false), c.ErrBudget) {
		t.Fatal("limits")
	}
	check(t.Context(), good, 88, true)
	q.FreeCarvesOnly = true
	check(t.Context(), good, 88, false)
	good.Candidates[0].CarveSpace = &c.CarveSpace{State: "free"}
	check(t.Context(), good, 88, true)
	fmt.Println("RU04c selection", len(cases), 4, 2, 2)
}

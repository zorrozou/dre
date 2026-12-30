package audit

import (
	"context"
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"strings"
	"testing"
)

func TestZIPSelection(t *testing.T) {
	const id = "entry"
	sum := strings.Repeat("a", 64)
	x := c.Candidate{ID: id, Driver: "zip-entry", Codec: "zip-entry", Grade: "verified", Disposition: "complete", Region: c.Span{Offset: 4, Length: 9}, Readable: 9}
	rec := c.Receipt{CandidateID: id, File: id + ".bin", Logical: c.Span{Length: 9}, SHA256: sum, Verified: true}
	for i, change := range []func(*c.Candidate, *c.Receipt){
		func(x *c.Candidate, _ *c.Receipt) { x.Driver = "zip" },
		func(x *c.Candidate, _ *c.Receipt) { x.Codec = "zip" },
		func(x *c.Candidate, _ *c.Receipt) { x.Readable-- },
		func(x *c.Candidate, _ *c.Receipt) { x.Grade = "structured" },
		func(x *c.Candidate, _ *c.Receipt) { x.Disposition = "withheld" },
		func(x *c.Candidate, _ *c.Receipt) { x.NestedReportOnly = true },
		func(x *c.Candidate, _ *c.Receipt) { x.SelectionExcluded = true },
		func(x *c.Candidate, _ *c.Receipt) { x.AssumedZero = 1 },
		func(x *c.Candidate, _ *c.Receipt) { x.CheckedSHA256 = strings.Repeat("b", 64) },
		func(_ *c.Candidate, r *c.Receipt) { r.LimitedFrom = 10 },
		func(_ *c.Candidate, r *c.Receipt) { r.File = "other.bin" },
		func(_ *c.Candidate, r *c.Receipt) { r.AssumedZero = 2 },
		func(_ *c.Candidate, r *c.Receipt) { r.Verified = false },
		func(_ *c.Candidate, r *c.Receipt) { r.Logical.Offset = 1 },
		func(_ *c.Candidate, r *c.Receipt) { r.Logical.Length-- },
		func(_ *c.Candidate, r *c.Receipt) { r.CandidateID = "other" },
	} {
		report := c.Report{Candidates: []c.Candidate{x}, Receipts: []c.Receipt{rec}}
		change(&report.Candidates[0], &report.Receipts[0])
		sel := zipSelection{id: id}
		if _, e := sel.prepare(t.Context(), &report, 9); e == nil || sel.raw != nil {
			t.Fatal(i, e)
		}
	}
	for _, rep := range []c.Report{
		{Candidates: []c.Candidate{x, x}, Receipts: []c.Receipt{rec}},
		{Candidates: []c.Candidate{x}, Receipts: []c.Receipt{rec, rec}},
		{Receipts: []c.Receipt{rec}}, {Candidates: []c.Candidate{x}},
	} {
		sel := zipSelection{id: id}
		if _, e := sel.prepare(t.Context(), &rep, 9); e == nil || sel.raw != nil {
			t.Fatal(e)
		}
	}
	sel := zipSelection{id: id}
	report := c.Report{Candidates: []c.Candidate{x}, Receipts: []c.Receipt{{CandidateID: "other"}, rec}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := sel.prepare(ctx, &report, 9); !errors.Is(e, context.Canceled) || sel.raw != nil {
		t.Fatal(e)
	}
	if _, e := sel.prepare(t.Context(), &report, 8); !errors.Is(e, c.ErrBudget) || sel.raw != nil {
		t.Fatal(e)
	}
	if i, e := sel.prepare(t.Context(), &report, 9); e != nil || i != 1 || len(sel.raw) != 9 || sel.hash != sum {
		t.Fatal(i, e)
	}
}

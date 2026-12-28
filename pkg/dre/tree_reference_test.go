package dre_test

import (
	"context"
	"strings"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestBrowseOriginalResult(t *testing.T) {
	hash := strings.Repeat("a", 64)
	check := func(t *testing.T, r dre.Report, want string) {
		t.Helper()
		for i := 0; i < 2; i++ {
			p, e := dre.Browse(context.Background(), r, dre.TreeQuery{Offset: i, Limit: 1})
			if e != nil || len(p.Targets) != 1 || p.Targets[0].OriginalSHA256Result != want || p.Counts.Candidates != 1 {
				t.Fatal(want, p, e)
			}
		}
	}
	file := func() dre.Report {
		return dre.Report{
			Summary: dre.Summary{DigestChecks: 1, DigestMatches: 1},
			Candidates: []dre.Candidate{{ID: "one", Driver: "ntfs", Grade: "mapped", Disposition: "mapped", Region: dre.Span{Length: 3}, Readable: 3,
				File: &dre.Object{Size: 3, Status: f.Live, Links: []f.Link{
					{Path: "a", Proven: true, Visibility: f.Visible, Reason: "known"},
					{Path: "b", Proven: true, Visibility: f.Visible, Reason: "alias"},
				}},
				CheckedSHA256: hash, Evidence: []dre.Finding{{Check: "original-sha256", Result: "matched"}},
			}},
		}
	}
	// A match can be recorded before publication. A single output receipt
	// says nothing about comparison to a separately supplied original.
	check(t, file(), "matched")
	r := file()
	r.Summary = dre.Summary{}
	r.Candidates[0].CheckedSHA256 = ""
	r.Receipts = []dre.Receipt{{File: "out.bin", CandidateID: "one", Verified: true, Logical: dre.Span{Length: 3}, SHA256: hash}}
	check(t, r, "not_checked")
	r.Summary.ListOnly = true
	r.Receipts = nil
	check(t, r, "not_checked")
	r = file()
	r.Summary.DigestMatches = 0
	r.Candidates[0].Disposition = "withheld"
	r.Candidates[0].Evidence[0].Result = "different"
	check(t, r, "different")
	r = file()
	r.Candidates[0].Grade = "hypothesis"
	r.Candidates[0].Disposition = "hypothesis"
	r.Candidates[0].AssumedZero = 1
	r.Candidates[0].Readable = 2
	r.Candidates[0].HypothesisSHA256 = hash
	check(t, r, "hypothesis_matched")
	r.Candidates[0].HypothesisSHA256 = ""
	check(t, r, "unavailable")
	for _, change := range []func(*dre.Candidate){
		func(x *dre.Candidate) { x.Evidence = nil },
		func(x *dre.Candidate) { x.Evidence = append(x.Evidence, x.Evidence[0]) },
		func(x *dre.Candidate) { x.Evidence[0].Result = "unknown" },
		func(x *dre.Candidate) { x.CheckedSHA256 = "" }, func(x *dre.Candidate) { x.CheckedSHA256 = "invalid" },
		func(x *dre.Candidate) { x.AssumedZero = 1 }, func(x *dre.Candidate) { x.Readable = 2 },
		func(x *dre.Candidate) { x.Grade = "partial" }, func(x *dre.Candidate) { x.Disposition = "withheld" },
		func(x *dre.Candidate) { x.File.RequirePartial = true },
		func(x *dre.Candidate) { x.File.Unresolved = "missing" },
	} {
		r = file()
		change(&r.Candidates[0])
		check(t, r, "unavailable")
	}
}

func TestBrowseCarvedReference(t *testing.T) {
	r := dre.Report{Candidates: []dre.Candidate{{ID: "carved", Driver: "lucene", Grade: "verified", Disposition: "complete", Region: dre.Span{Length: 3}, Readable: 3}}}
	for _, want := range []string{"not_checked", "matched"} {
		if want == "matched" {
			r.Summary = dre.Summary{DigestChecks: 1, DigestMatches: 1}
			r.Candidates[0].CheckedSHA256 = strings.Repeat("b", 64)
			r.Candidates[0].Evidence = []dre.Finding{{Check: "original-sha256", Result: "matched"}}
		}
		p, err := dre.Browse(t.Context(), r, dre.TreeQuery{Unplaced: true})
		if err != nil || len(p.Targets) != 1 || p.Targets[0].Grade != "verified" || p.Targets[0].OriginalSHA256Result != want {
			t.Fatal(want, p, err)
		}
	}
}

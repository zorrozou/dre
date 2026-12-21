package catalog

import (
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func pair() c.Report {
	x := c.Candidate{ID: "inode", ViewID: "view", Driver: "example", File: &c.Object{Key: c.FileKey{Object: "4", Generation: "6", Snapshot: "a"}, Size: 2048}, Region: c.Span{Length: 2048}, Readable: 2048, Grade: "mapped", Disposition: "mapped"}
	x.Content = []c.Extent{{SourceID: "disk", State: c.Data, Span: c.Span{Length: 2048}, Physical: 32768}}
	y := c.Candidate{ID: "carved", ViewID: "view", Driver: "gzip", Region: c.Span{Offset: 32768, Length: 2048}, Readable: 2048, Grade: "verified", Disposition: "complete", Content: append([]c.Extent(nil), x.Content...)}
	return c.Report{Candidates: []c.Candidate{y, x}}
}
func TestIndependentAuthority(t *testing.T) {
	for _, policy := range []string{"both", "deny-file", "deny-carve", "neither", "failed"} {
		r := pair()
		switch policy {
		case "deny-file", "neither":
			r.Candidates[1].Disposition = "withheld"
		case "failed":
			r.Candidates[0].Grade = "invalid"
			r.Candidates[0].Disposition = "withheld"
		}
		if policy == "deny-carve" || policy == "neither" {
			r.Candidates[0].Disposition = "withheld"
		}
		if Correlate(&r, false) != nil || Correlate(&r, true) != nil {
			t.Fatal(policy)
		}
		if (r.Summary.AvoidedBytes == 2048) != (policy == "both") || r.Summary.Correlated != 1 || (r.Summary.Conflicts > 0) != (policy == "failed") {
			t.Fatal(policy, r.Summary)
		}
		for _, x := range r.Candidates {
			if (x.Correlation.DeliverVia == "inode") != (policy == "both") {
				t.Fatal(x.Correlation)
			}
		}
		r.Candidates[0].Correlation.DeliverVia = "unexpected"
		if !errors.Is(Correlate(&r, true), c.ErrCorrupt) {
			t.Fatal("altered reference accepted")
		}
	}
}
func TestSegmentedOrigin(t *testing.T) {
	for _, mode := range []string{"same", "order", "late-mismatch", "hole", "overlap", "gap"} {
		r := pair()
		for i := range r.Candidates {
			r.Candidates[i].Content = []c.Extent{{Span: c.Span{Length: 1500}, SourceID: "a", Physical: 1000, State: c.Data}, {Span: c.Span{Offset: 1500, Length: 548}, SourceID: "b", Physical: 3, State: c.Data}}
		}
		y := r.Candidates[0].Content
		switch mode {
		case "order":
			y[0].SourceID, y[1].SourceID = "b", "a"
		case "late-mismatch":
			y[1].Physical++
		case "hole":
			y[1].State = c.Missing
		case "overlap":
			y[1].Offset--
		case "gap":
			y[0].Length--
		}
		if err := Correlate(&r, false); err != nil || (r.Summary.Coalesced == 1) != (mode == "same") {
			t.Fatal(mode, r.Summary, err)
		}
	}
}

func TestDistinctEvidence(t *testing.T) {
	cases := map[string]func(*c.Report){
		"storage":    func(r *c.Report) { r.Candidates[0].StorageVersion = "different" },
		"disk":       func(r *c.Report) { r.Candidates[0].Content[0].SourceID = "other" },
		"version":    func(r *c.Report) { r.Candidates[0].ViewID = "older" },
		"inferred":   func(r *c.Report) { r.Candidates[1].Content[0].State = c.Inferred },
		"other-copy": func(r *c.Report) { r.Candidates[1].Content[0].Physical += 2048 },
		"overlap":    func(r *c.Report) { r.Candidates[1].Content[0].Physical++ },
		"short":      func(r *c.Report) { r.Candidates[1].Readable-- },
		"ambiguous":  func(r *c.Report) { r.Candidates[0].Grade = "ambiguous" },
		"second-snapshot": func(r *c.Report) {
			other := pair().Candidates[1]
			other.ID = "other"
			other.File.Key.Snapshot = "b"
			r.Candidates = append(r.Candidates, other)
		},
		"second-format": func(r *c.Report) {
			other := pair().Candidates[0]
			other.ID = "other"
			other.Driver = "second"
			r.Candidates = append(r.Candidates, other)
		},
	}
	for name, change := range cases {
		r := pair()
		change(&r)
		if e := Correlate(&r, false); e != nil || r.Summary.Correlated != 0 || r.Summary.Coalesced != 0 {
			t.Fatal(name, e, r.Summary)
		}
		for _, x := range r.Candidates {
			if x.Correlation != nil {
				t.Fatal(name)
			}
		}
	}
}

package job

import (
	"math"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestPreviewState(t *testing.T) {
	report := func() *State {
		s := &State{Phase: "done"}
		s.Plan.Request.ReportOnly = true
		s.Report.Summary.ReportOnly = true
		s.Report.Summary.Preview = &c.Preview{Files: 2, Candidates: 1, Fragments: 2, Written: 7}
		s.Report.Candidates = []c.Candidate{{ID: "one", Readable: 7, Disposition: "fragments", Grade: "partial"}}
		s.Report.Summary.Candidates = 1
		return s
	}
	if !report().ValidPreviewState() {
		t.Fatal("refused a plain preview")
	}
	for name, change := range map[string]func(*State){
		"grant":     func(s *State) { s.Plan.Request.ReportOnly = false },
		"report":    func(s *State) { s.Report.Summary.ReportOnly = false },
		"output":    func(s *State) { s.Plan.Request.Output = "destination" },
		"identity":  func(s *State) { s.Plan.OutputObject = "file" },
		"stage":     func(s *State) { s.Staging = &Stage{} },
		"pending":   func(s *State) { s.Pending = &Pending{} },
		"cleanup":   func(s *State) { s.Cleanup = "pending" },
		"published": func(s *State) { s.Report.Receipts = []c.Receipt{{}} },
		"raw":       func(s *State) { s.Report.RawFragments = &c.RawReport{Receipts: []c.Receipt{{}}} },
		"estimate":  func(s *State) { s.Report.Summary.Preview = nil },
		"bytes":     func(s *State) { s.Report.Summary.Written = 1 },
		"raw bytes": func(s *State) { s.Report.Summary.RawWritten = 1 },
		"record":    func(s *State) { s.Report.Summary.Delivered = 1 },
		"count":     func(s *State) { s.Report.Summary.Preview.Candidates = 2 },
		"parts":     func(s *State) { s.Report.Summary.Preview.Fragments = 3 },
		"early":     func(s *State) { s.Phase = "scan" },
		"zero":      func(s *State) { s.Report.Summary.Preview.AssumedZero = 8 },
		"overflow": func(s *State) {
			s.Plan.Request.RawBlockSize = 512
			p := s.Report.Summary.Preview
			p.RawFiles = 3
			p.RawWritten = math.MaxInt64
			p.Written = math.MaxInt64
			s.Report.RawFragments = &c.RawReport{RawSummary: c.RawSummary{DataBytes: math.MaxInt64, MapBytes: 1}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := report()
			change(s)
			if s.ValidPreviewState() {
				t.Fatal("accepted invalid preview state")
			}
		})
	}
}

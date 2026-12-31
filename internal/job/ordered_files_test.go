package job

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	c "github.com/zorrozou/dre/internal/contracts"
	"strings"
	"testing"
)

func TestOrderedFilesCheckpoint(t *testing.T) {
	makeState := func() State {
		st := State{Phase: "scan", Cursor: 513}
		p := &st.Plan
		p.Algorithm = c.Algorithm + "+free-carves/1" + c.FreeScanVersion + c.MappedScanVersion
		p.Schema = c.Schema
		p.Filesystems = []c.DriverSpec{{Name: "model", Version: "1"}}
		q := &p.Request
		q.Read = c.Span{Offset: 513, Length: 128}
		q.Drivers = []string{"lucene", "model"}
		q.ScanConfirmedFree = true
		q.FreeCarvesOnly = true
		q.Budget.Candidates = 8
		s := &st.Report.Summary
		s.Unscanned = 128
		s.ReadBytes = 156
		s.FreeScan = &c.FreeScan{Span: q.Read, EvidenceSHA256: strings.Repeat("5", 64), Observations: 2, Runs: 1, Free: 8, Occupied: 120, InitialRead: 128, MapRead: 28}
		return st
	}
	valid := func(st State) bool {
		st.Plan.ID = ""
		raw, e := json.Marshal(st.Plan)
		if e != nil {
			t.Fatal(e)
		}
		st.Plan.ID = fmt.Sprintf("%x", sha256.Sum256(raw))
		return st.validFreeScan()
	}
	guard := makeState()
	guard.Plan.Request.Methods = []string{"model.guard"}
	guard.Plan.Algorithm = strings.TrimSuffix(guard.Plan.Algorithm, c.MappedScanVersion)
	if !valid(makeState()) || !valid(guard) {
		t.Fatal("expected acceptance")
	}
	cases := []func(*State){
		func(s *State) { s.Plan.Request.Methods = []string{"model.guard"} },
		func(s *State) { s.Plan.Request.Methods = []string{"a", "b"} },
		func(s *State) { s.Plan.Algorithm = strings.TrimSuffix(s.Plan.Algorithm, c.MappedScanVersion) },
		func(s *State) { s.Plan.Algorithm = strings.ReplaceAll(s.Plan.Algorithm, c.FreeScanVersion, "") },
		func(s *State) {
			s.Plan.Request.ScanConfirmedFree = false
			s.Plan.Algorithm = strings.ReplaceAll(s.Plan.Algorithm, c.FreeScanVersion, "")
			s.Report.Summary.FreeScan = nil
		},
		func(s *State) { s.Plan.Request.FreeCarvesOnly = false },
		func(s *State) { s.Plan.Request.ScanWithHash = true },
		func(s *State) { s.Plan.Request.SaveIndex = true },
		func(s *State) { s.Plan.Request.ScanShards = 2 },
		func(s *State) { s.Plan.Request.Budget.ScanSeconds = 6 },
		func(s *State) { s.Plan.Request.Drivers = s.Plan.Request.Drivers[:1] },
		func(s *State) { s.Report.Summary.FreeScan.Free++ },
		func(s *State) { s.Report.Summary.FreeScan.Offset-- },
		func(s *State) { s.Report.Summary.FreeScan.Eligible++ },
		func(s *State) { s.Report.Summary.FreeScan.SearchRead++ },
		func(s *State) { s.Report.Summary.FreeScan = nil },
	}
	for i, change := range cases {
		s := makeState()
		change(&s)
		if valid(s) {
			t.Fatal("accepted", i)
		}
	}
	fmt.Println("FC07a.6 checkpoint", 2, len(cases))
}

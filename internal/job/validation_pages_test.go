package job

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
)

func TestValidationBoundaries(t *testing.T) {
	s, st, path := testCatalog(t)
	st.Phase = "validate"
	st.Plan.Request.Budget.Candidates = 10000
	st.Report.Candidates = nil
	a := make([]int64, minValidation)
	for i := range a {
		a[i] = int64(i * 64)
	}
	st.Markers.Groups = []carve.Group{{Name: "gzip", Headers: a[1:]}}
	if s.BeginValidation(st) != nil {
		t.Fatal("small validation needs no pages")
	}
	st.Markers.Groups[0].Headers = a
	p := s.BeginValidation(st)
	if p == nil {
		t.Fatal("missing writer")
	}
	for _, n := range []int{0, 1, 127, 128, 129, 300, 301} {
		// A header may have no accepted matches, or multiple plausible endings.
		st.Checked++
		for len(st.Report.Candidates) < n {
			st.Report.Candidates = append(st.Report.Candidates, c.Candidate{Driver: "gzip"})
		}
		st.Report.Summary.Candidates = n
		if e := p.Save(st); e != nil {
			t.Fatal(e)
		}
		b, e := os.ReadFile(filepath.Join(path, stateName))
		var d document
		if e != nil || json.Unmarshal(b, &d) != nil || d.Body != nil || d.Publication != nil || d.Digest != checksum(d.Validation) {
			t.Fatal(e, n)
		}
		saved, e := s.restoreValidation(st.Plan.ID, d.Validation, MaxState-len(b))
		if e != nil || !reflect.DeepEqual(st, saved) {
			t.Fatal("not the same snapshot", n, e)
		}
	}
	first := st.Checked
	st.Checked--
	if e := p.Save(st); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("cursor", e)
	}
	st.Checked = first
	st.Report.Candidates = st.Report.Candidates[:128]
	st.Report.Summary.Candidates = 128
	if e := p.Save(st); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("shrunk", e)
	}
}
func TestValidationStateChanges(t *testing.T) {
	_, st, _ := testCatalog(t)
	st.Phase = "validate"
	if !validValidationState(st) {
		t.Fatal("baseline")
	}
	tests := []func(*State){
		func(a *State) { a.Phase = "scan" },
		func(a *State) { a.Pending = &Pending{} },
		func(a *State) { a.Staging = &Stage{} },
		func(a *State) { a.Batch = &Batch{} },
		func(a *State) { a.StreamCursor++ },
		func(a *State) { a.Report.Summary.Written++ },
		func(a *State) { a.Report.Summary.TrimFiles++ },
		func(a *State) { a.Report.Summary.RawFiles++ },
		func(a *State) { a.Report.Receipts = []c.Receipt{{}} },
		func(a *State) { a.Report.Trimmed = []c.Receipt{{}} },
		func(a *State) { a.Report.Filesystems = []c.Progress{{}} },
	}
	for i, f := range tests {
		a := *st
		f(&a)
		if validValidationState(&a) {
			t.Fatal(i)
		}
	}
	if !errors.Is(ErrCheckpointSize, c.ErrBudget) {
		t.Fatal("lost budget identity")
	}
}

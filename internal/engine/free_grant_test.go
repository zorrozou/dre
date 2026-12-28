package engine_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
)

func TestFreeCarvesGrant(t *testing.T) {
	q := sample(t, append(testkit.Envelope(4272), make([]byte, 4096)...))
	q.Drivers = []string{"xfs", "lucene"}
	normal, g0 := plan(t, q)
	q.FreeCarvesOnly = true
	p, g := plan(t, q)
	if p.ID == normal.ID || !strings.Contains(p.Algorithm, "+free-carves/1") {
		t.Fatal(p)
	}
	for _, drivers := range [][]string{{"xfs"}, {"lucene"}, {"xfs", "ext4", "lucene"}, {"overlay", "lucene"}} {
		other := q
		other.Drivers = drivers
		if _, e := d.Plan(other); e == nil {
			t.Fatal(drivers)
		}
	}
	if _, e := d.Run(t.Context(), normal, g); e == nil {
		t.Fatal("changed grant scope")
	}
	if _, e := d.Run(t.Context(), p, g0); e == nil {
		t.Fatal("reused grant")
	}
	changed := p
	changed.Request.FreeCarvesOnly = false
	if _, e := d.Run(t.Context(), changed, g); e == nil {
		t.Fatal("changed filter")
	}
	r, e := d.Run(t.Context(), p, g)
	if e != nil || r.Summary.Status != "partial" || len(r.Candidates) != 1 || len(r.Receipts) > 0 || r.Summary.Withheld != 1 {
		t.Fatal(r, e)
	}
	x := r.Candidates[0]
	if x.CarveSpace == nil || x.CarveSpace.State != "unknown" || x.CarveSpace.Blocker != x.Region || x.Disposition != "withheld" || x.Grade != "verified" {
		t.Fatal(x)
	}
	if _, e := d.Resume(t.Context(), p, g); e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*d.Candidate){
		func(x *d.Candidate) { x.CarveSpace = nil },
		func(x *d.Candidate) {
			x.CarveSpace.State = "free"
			x.CarveSpace.Blocker = d.Span{}
			x.Disposition = "complete"
		},
		func(x *d.Candidate) { x.Disposition = "complete" },
		func(x *d.Candidate) { x.CarveSpace.Blocker.Length-- },
	} {
		s, e := job.Open(q.Work, p.WorkObject, p.ID, true, false)
		if e != nil {
			t.Fatal(e)
		}
		st, e := s.Load(p.ID)
		if e != nil {
			t.Fatal(e)
		}
		saved := *x.CarveSpace
		next := x
		next.CarveSpace = &saved
		change(&next)
		st.Report.Candidates[0] = next
		if e = s.Save(st); e != nil {
			t.Fatal(e)
		}
		s.Close()
		if _, e = d.Resume(t.Context(), p, g); !errors.Is(e, contracts.ErrCorrupt) {
			t.Fatal(e)
		}
	}
	if files, e := os.ReadDir(q.Output); e != nil || len(files) != 0 {
		t.Fatal(files, e)
	}
}

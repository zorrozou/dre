package policy_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
)

func TestIndexedDeliveryGrant(t *testing.T) {
	q := fixture(t)
	q.Drivers = []string{"png", "lucene"}
	q.FromIndex = strings.Repeat("1", 64) + "." + strings.Repeat("b", 64)
	a := c.Candidate{Driver: "png", Region: c.Span{Offset: 1, Length: 6}}
	a.ID = c.CarveID(a.Driver, a.Region, "")
	b := c.CarveID("lucene", c.Span{Offset: 0, Length: 10}, "")
	q.CandidateIDs = []string{a.ID, b}
	p, e := policy.Plan(q)
	if e != nil || !p.IndexedSelection() || !slices.Equal(p.Request.CandidateIDs, []string{b, a.ID}) || !p.Request.Selects(a) {
		t.Fatal(e)
	}
	g := c.Grant{PlanID: p.ID}
	if e = policy.Validate(p, g); e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*c.Candidate){
		func(x *c.Candidate) { x.Driver = "lucene" },
		func(x *c.Candidate) { x.Region.Length-- },
		func(x *c.Candidate) { x.StorageVersion = strings.Repeat("7", 64) },
	} {
		x := a
		change(&x)
		if p.Request.Selects(x) {
			t.Fatal("ID accepted with a different identity")
		}
	}
	q.CandidateIDs[0] = b
	if !p.Request.Selects(a) {
		t.Fatal("caller changed the approved selection")
	}
	if _, e = policy.Plan(q); !errors.Is(e, c.ErrRange) {
		t.Fatal("duplicate IDs", e)
	}
	q.CandidateIDs = []string{a.ID}
	other, e := policy.Plan(q)
	if e != nil || other.ID == p.ID || policy.Validate(other, g) == nil {
		t.Fatal("selection was not bound", e)
	}
	q.CandidateIDs = make([]string, 4097)
	if _, e = policy.Plan(q); !errors.Is(e, c.ErrBudget) {
		t.Fatal("ID count", e)
	}
	q.CandidateIDs = make([]string, 4096)
	for i := range q.CandidateIDs {
		q.CandidateIDs[i] = c.CarveID("png", c.Span{Offset: int64(i), Length: 1}, strings.Repeat("c", 64))
	}
	if _, e = policy.Plan(q); !errors.Is(e, c.ErrBudget) {
		t.Fatal("selection size", e)
	}
}

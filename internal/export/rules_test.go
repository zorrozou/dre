package export

import (
	"bytes"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestCustomRuleGrants(t *testing.T) {
	v, err := f.ReaderView("disk", "v", bytes.NewReader([]byte("tag-abcd")), 8, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := c.Span{Length: 8}
	name := "custom-note"
	q := c.Request{MaxRecord: 25, AllowPartial: true, Drivers: []string{name}, Rules: []c.FileRule{{Name: "note", Header: "7461672d", Fixed: 8}}}
	p := c.PlanSpec{Request: q, View: v.Descriptor()}
	x := c.Candidate{ViewID: p.View.ID, Region: w, Readable: 8, Grade: "partial", Disposition: "fragments", Codec: name, Driver: name, ID: name + "-a", Content: []c.Extent{{Span: w, State: c.Data}}}
	if parts, e := Parts(p, x, v); e != nil || len(parts) != 1 {
		t.Fatal(parts, e)
	}
	for _, edit := range []func(*c.PlanSpec, *c.Candidate){
		func(p *c.PlanSpec, _ *c.Candidate) { p.Request.Rules = nil },
		func(p *c.PlanSpec, _ *c.Candidate) { p.Request.Drivers = nil },
		func(p *c.PlanSpec, _ *c.Candidate) { p.Request.AllowPartial = false },
		func(_ *c.PlanSpec, x *c.Candidate) { x.Codec = "unrelated" },
		func(_ *c.PlanSpec, x *c.Candidate) { x.Grade = "structured"; x.Disposition = "complete" },
		func(_ *c.PlanSpec, x *c.Candidate) { x.Region.Length = 7 },
	} {
		trial, candidate := p, x
		edit(&trial, &candidate)
		if out, e := Parts(trial, candidate, v); e == nil || len(out) > 0 {
			t.Fatal("granted", trial, candidate)
		}
	}
}

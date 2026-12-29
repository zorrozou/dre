package job

import (
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func replayTrialPlan(seq string) c.PlanSpec {
	q := c.Request{Source: "image", Drivers: []string{"ext4"}, Methods: []string{"ext4.replay-journal"}, ReplayAt: seq}
	p := c.PlanSpec{Schema: c.Schema, Algorithm: c.Algorithm, Request: q, Filesystems: []c.DriverSpec{{Name: "ext4", Version: "31"}}}
	if seq != "" {
		p.Algorithm += c.ReplayPointVersion
	}
	return p
}

func TestReplayScope(t *testing.T) {
	a := indexSelection(replayTrialPlan("0"))
	if !a.eligible() || a.conflicts(a) {
		t.Fatal(a)
	}
	for _, seq := range []string{"", "1", "4294967295"} {
		b := indexSelection(replayTrialPlan(seq))
		if !a.conflicts(b) || !b.conflicts(a) || b.conflicts(b) {
			t.Fatal(a, b)
		}
	}
	for i, alter := range []func(*c.PlanSpec){
		func(p *c.PlanSpec) { p.Request.Device = true },
		func(p *c.PlanSpec) { p.Placement = "raw" },
		func(p *c.PlanSpec) { p.Request.Storage = &c.Storage{Members: []c.MemberSpec{{Device: true}}} },
		func(p *c.PlanSpec) { p.Request.Source = "" },
		func(p *c.PlanSpec) { p.Request.Drivers = append(p.Request.Drivers, "jpeg") },
		func(p *c.PlanSpec) { p.Request.Methods = nil },
		func(p *c.PlanSpec) { p.Request.Methods = []string{"xfs.other"} },
		func(p *c.PlanSpec) { p.Request.Methods = append(p.Request.Methods, "ext4.normal") },
		func(p *c.PlanSpec) { p.Filesystems = nil },
		func(p *c.PlanSpec) { p.Algorithm = c.Algorithm },
	} {
		p := replayTrialPlan("1")
		alter(&p)
		b := indexSelection(p)
		if b.eligible() || b.conflicts(a) || a.conflicts(b) {
			t.Fatal(i, b)
		}
	}
	p := replayTrialPlan("1")
	p.Request.Methods[0] = "ext4.replay-empty"
	if a.conflicts(indexSelection(p)) {
		t.Fatal("compared different method")
	}
	p = replayTrialPlan("1")
	p.Request.Storage = indexTrialPlan(t).Request.Storage
	p.Request.Source = ""
	b := indexSelection(p)
	if b.lv == nil || !a.conflicts(b) {
		t.Fatal("missing secondary discriminator")
	}
	p.Request.ReplayAt = "0"
	c0 := indexSelection(p)
	if a.conflicts(c0) || !b.conflicts(c0) {
		t.Fatal("same or different pin")
	}
	p.Request.Storage = indexTrialPlan(t).Request.Storage
	p.Request.Storage.Views[1].LVM.LV = "other"
	if !c0.conflicts(indexSelection(p)) {
		t.Fatal("lost LV check")
	}
}

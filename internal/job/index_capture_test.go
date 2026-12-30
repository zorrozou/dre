package job

import (
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func physicalChoice(check, carving bool) c.PlanSpec {
	p := c.PlanSpec{Algorithm: c.Algorithm}
	p.Request.Drivers = []string{"ext4"}
	p.Filesystems = []c.DriverSpec{{Name: "ext4"}}
	if carving {
		p.Request.Drivers = []string{"lucene"}
		p.Filesystems = nil
	}
	m := c.MemberSpec{ID: "a", Read: c.Span{Offset: 17, Length: 80}}
	if check {
		p.Request.VerifyCapture = true
		p.Algorithm += c.CaptureVersion
		m.Capture = &c.CaptureDigest{Batch: "day1", Source: "left", SHA256: strings.Repeat("2", 64)}
	}
	p.Request.Storage = &c.Storage{Members: []c.MemberSpec{m, {ID: "b", MissingBytes: 80}}}
	return p
}

func TestIndexCaptureConflicts(t *testing.T) {
	for _, carve := range []bool{false, true} {
		base := indexSelection(physicalChoice(true, carve))
		plain := indexSelection(physicalChoice(false, carve))
		if !base.eligible() || !plain.eligible() || base.conflicts(base) || plain.conflicts(plain) || !base.conflicts(plain) || !plain.conflicts(base) || base.conflicts(indexSelection(physicalChoice(false, !carve))) {
			t.Fatal("unexpected capture selection", carve)
		}
		for i, change := range []func(*c.MemberSpec){
			func(m *c.MemberSpec) { m.ID = "A" },
			func(m *c.MemberSpec) { m.Capture.Batch = "day2" },
			func(m *c.MemberSpec) { m.Capture.Source = "right" },
			func(m *c.MemberSpec) { m.Capture.SHA256 = strings.Repeat("3", 64) },
			func(m *c.MemberSpec) { m.Read.Offset++ },
			func(m *c.MemberSpec) { m.Read.Length-- },
		} {
			p := physicalChoice(true, carve)
			change(&p.Request.Storage.Members[0])
			other := indexSelection(p)
			if !base.conflicts(other) || !other.conflicts(base) {
				t.Fatal("missed", i, carve)
			}
		}
		for i, change := range []func(*c.PlanSpec){
			func(p *c.PlanSpec) { p.Placement = "device" },
			func(p *c.PlanSpec) { p.Request.Device = true },
			func(p *c.PlanSpec) { p.Request.Storage.Members[0].Device = true },
			func(p *c.PlanSpec) { p.Request.Storage.Members[0].Capture = nil },
			func(p *c.PlanSpec) { p.Request.Storage.Members[0].Read.Length = 0 },
			func(p *c.PlanSpec) { p.Request.Storage.Members[0].Capture.SHA256 = "unusable" },
			func(p *c.PlanSpec) { p.Request.Storage.Members[1].Capture = p.Request.Storage.Members[0].Capture },
			func(p *c.PlanSpec) { p.Algorithm = c.Algorithm },
			func(p *c.PlanSpec) { p.Request.VerifyCapture = false },
			func(p *c.PlanSpec) { p.Request.Storage = nil },
		} {
			p := physicalChoice(true, carve)
			change(&p)
			other := indexSelection(p)
			if other.captureOK || base.conflicts(other) || plain.conflicts(other) {
				t.Fatal("trusted ambiguous hint", i, carve)
			}
		}
	}
}

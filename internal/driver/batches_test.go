package driver

import (
	"slices"
	"testing"
)

func TestBatchRules(t *testing.T) {
	initial := Driver{Name: "synthetic", Header: "\xfe\x81", Alternatives: []string{"AA"}, Footer: "Z"}
	p, e := BatchRules([]Driver{initial}, nil)
	if e != nil || len(p) != 64 {
		t.Fatal(p, e)
	}
	for _, modify := range []func(*Driver){
		func(d *Driver) { d.Name = "other" },
		func(d *Driver) { d.Header = "\xfe\x82" },
		func(d *Driver) { d.Footer = "Q" },
		func(d *Driver) { d.Offset = 4 },
		func(d *Driver) { d.Revision = "next" },
		func(d *Driver) { d.ProbeSize = 255 },
		func(d *Driver) { d.ProbeMin = 13 },
		func(d *Driver) { d.Alternatives[0] = "BB" },
		func(d *Driver) { d.Accept = func([]byte) bool { return true } },
	} {
		other := initial
		other.Alternatives = slices.Clone(other.Alternatives)
		modify(&other)
		h, e := BatchRules([]Driver{other}, nil)
		if e != nil || h == p {
			t.Fatal(h, e)
		}
	}
}

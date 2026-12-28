package driver

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestCustomRulesAreLocal(t *testing.T) {
	var registry Registry
	v := &c.RuleLength{Offset: 4, Width: 4, Order: "big"}
	rule := c.FileRule{Name: "test", Header: "00FF0102", Length: v, Min: 8, Max: 4096}
	defs := []c.FileRule{rule}
	ds, fs, ordered, err := registry.ResolveWithRules(nil, defs)
	if err != nil || len(ds) != 1 || len(fs) != 0 || len(ordered) != 1 || ds[0].Name != "custom-test" {
		t.Fatal(ds, fs, ordered, err)
	}
	if _, _, e := registry.Resolve([]string{"custom-test"}); e == nil {
		t.Fatal("registry changed")
	}
	v.Width = 3
	if ordered[0].Length.Width != 4 || defs[0].Header != rule.Header || ordered[0].Header != "00ff0102" {
		t.Fatal("definition not isolated")
	}
	d, _, _, e := registry.ResolveWithRules([]string{"custom-test"}, ordered)
	if e != nil || len(d) != 1 || d[0].Name != "custom-test" {
		t.Fatal(e)
	}
	if _, _, _, e := registry.ResolveWithRules([]string{"custom-test", "custom-test"}, ordered); e == nil {
		t.Fatal("duplicate name")
	}
	registry.entries = []Filesystem{{Spec: f.Spec{Name: "custom-test"}}}
	if _, _, _, e := registry.ResolveWithRules(nil, ordered); e == nil {
		t.Fatal("driver collision")
	}
}

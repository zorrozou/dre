package main

import (
	"github.com/zorrozou/dre/pkg/dre"
	"testing"
)

func TestStorageStackShape(t *testing.T) {
	sample := func() storageCase {
		return storageCase{Key: "s45-lucene-one", Target: "selected",
			Members: []member{{ID: "leaf1", Size: 8 << 20}, {ID: "leaf2", Size: 8 << 20}},
			Views: []dre.LayerSpec{{Kind: "lvm2", ID: "selected", Inputs: []string{"array"}, Length: 4 << 16, LVM: &dre.LVMOptions{LV: "prior"}},
				{Kind: "md", ID: "array", Inputs: []string{"leaf2", "leaf1"}, Length: 6 << 20}},
			Read:       dre.Span{Length: 4 << 16},
			LVM:        []dre.LVMAssembly{{View: "selected", Length: 4 << 16, LV: "prior", Thin: &dre.LVMThin{}}},
			Assemblies: []dre.Assembly{{View: "array", Length: 6 << 20, Level: 5}}}
	}
	a := sample()
	if !a.validStack() || a.validMD() || a.validLVM() {
		t.Fatal("expected only stack acceptance")
	}
	for i, change := range []func(*storageCase){
		func(c *storageCase) { c.Key = "s45-lucene-two" },
		func(c *storageCase) { c.Key = "s45-other-one" },
		func(c *storageCase) { c.Key = "s45" },
		func(c *storageCase) { c.Views = nil },
		func(c *storageCase) { c.Views[0].LVM = nil },
		func(c *storageCase) { c.Views[0].LVM.Backup = "leaf2" },
		func(c *storageCase) { c.Views[0].LVM.LV = "home" },
		func(c *storageCase) { c.Views[1].Inputs[0] = "leaf1" },
		func(c *storageCase) { c.Views[1].Offset++ },
		func(c *storageCase) { c.LVM[0].Thin = nil },
		func(c *storageCase) { c.Assemblies[0].Length-- },
		func(c *storageCase) { c.Assemblies[0].Level = 6 },
		func(c *storageCase) { c.Members[0].Size++ },
		func(c *storageCase) { c.Members[1].ID = "leaf0" },
		func(c *storageCase) { c.Members[1].Gaps = []dre.Span{{Length: 73}} },
	} {
		c := sample()
		change(&c)
		if c.validStack() {
			t.Fatal("accepted change", i)
		}
	}
	a.Key = "s45-lucene-parts"
	a.Gaps = []dre.Span{{Offset: 33, Length: 73}}
	a.Members[1].Gaps = []dre.Span{{Offset: 66, Length: 73}}
	if !a.validStack() {
		t.Fatal("second fault")
	}
	a.Members[1].Gaps[0].Length--
	if a.validStack() {
		t.Fatal("unexpected gap")
	}
}

package main

import (
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
)

func TestStorageCaseShape(t *testing.T) {
	sample := func() storageCase {
		return storageCase{Target: "array", Members: []member{{ID: "leaf0", Size: 2 << 20}, {ID: "leaf2", Size: 2 << 20}},
			Views: []dre.LayerSpec{{Kind: "md", ID: "array", Inputs: []string{"leaf2", "leaf0"}, Length: 8192}},
			Read:  dre.Span{Offset: 1, Length: 8191}, Assemblies: []dre.Assembly{{View: "array", Length: 8192}}}
	}
	if !sample().validMD() {
		t.Fatal("valid matrix slot")
	}
	for i, change := range []func(*storageCase){
		func(c *storageCase) { c.Target = "leaf2" },
		func(c *storageCase) { c.Read.Length++ },
		func(c *storageCase) { c.Views = nil },
		func(c *storageCase) { c.Views[0].Kind = "slice" },
		func(c *storageCase) { c.Views[0].ID = "other" },
		func(c *storageCase) { c.Views[0].Length = 1 << 30 },
		func(c *storageCase) { c.Views[0].Inputs[0] = "leaf0" },
		func(c *storageCase) { c.Members[1].ID = "leaf0" },
		func(c *storageCase) { c.Members[0].Size-- },
		func(c *storageCase) { c.Members[0].Role = "log" },
		func(c *storageCase) { c.Members[0].ID = "../disk" },
		func(c *storageCase) { c.Assemblies = nil },
		func(c *storageCase) { c.Assemblies[0].Length-- },
		func(c *storageCase) { c.Assemblies[0].View = "other" },
	} {
		c := sample()
		change(&c)
		if c.validMD() {
			t.Fatal("accepted change", i)
		}
	}
}

func TestStorageEvidence(t *testing.T) {
	sample := func() (dre.Report, storageCase) {
		span := dre.Span{Offset: 1, Length: 12}
		coverage := dre.Coverage{Span: span, Direct: 7, Rebuilt: 2, Missing: 3}
		hole := dre.Span{Offset: 10, Length: 3}
		a := dre.Assembly{View: "volume", Length: 16, Level: 5}
		r := dre.Report{Coverage: &coverage, Assemblies: []dre.Assembly{a}}
		r.Summary.Status = "partial"
		r.Summary.Gaps = []dre.Span{hole}
		return r, storageCase{Answer: reference{Status: "partial"}, Coverage: coverage, Gaps: []dre.Span{hole}, Assemblies: []dre.Assembly{a}}
	}
	r, c := sample()
	if e := compareStorage(r, c); e != nil {
		t.Fatal(e)
	}
	for i, change := range []func(*dre.Report){
		func(r *dre.Report) { r.Coverage = nil },
		func(r *dre.Report) { r.Coverage.Rebuilt--; r.Coverage.Direct++ },
		func(r *dre.Report) { r.Coverage.Conflict++ },
		func(r *dre.Report) { r.Summary.Gaps[0].Offset-- },
		func(r *dre.Report) { r.Assemblies[0].Length++ },
		func(r *dre.Report) { r.Assemblies[0].Level = 6 },
		func(r *dre.Report) { r.Assemblies[0].Inventory.Status = "unknown" },
	} {
		r, c := sample()
		change(&r)
		if compareStorage(r, c) == nil {
			t.Fatal("accepted change", i)
		}
	}
}

func TestLVMCaseShape(t *testing.T) {
	sample := func() storageCase {
		return storageCase{Key: "s19-linear", Target: "target",
			Members: []member{{ID: "disk0", Size: 3<<20 + 80}, {ID: "disk1", Size: 3<<20 + 251}},
			Views:   []dre.LayerSpec{{Kind: "lvm2", ID: "target", Inputs: []string{"disk1", "disk0"}, Length: 196608, LVM: &dre.LVMOptions{LV: "home"}}},
			Read:    dre.Span{Length: 196608}, Reads: map[string]dre.Span{"disk0": {Offset: 73, Length: 3 << 20}, "disk1": {Offset: 244, Length: 3 << 20}},
			LVM: []dre.LVMAssembly{{View: "target", Length: 196608, LV: "home"}}}
	}
	if !sample().validLVM() || sample().validMD() {
		t.Fatal("expected only LVM acceptance")
	}
	for i, change := range []func(*storageCase){
		func(c *storageCase) { c.Target = "disk0" },
		func(c *storageCase) { c.Views = nil },
		func(c *storageCase) { c.Members[1].ID = "disk0" },
		func(c *storageCase) { c.Members[1].Size++ },
		func(c *storageCase) { c.Members[1].Role = "source" },
		func(c *storageCase) { c.Views[0].LVM = nil },
		func(c *storageCase) { c.Views[0].Kind = "md" },
		func(c *storageCase) { c.Views[0].Inputs[0] = "disk0" },
		func(c *storageCase) { c.Views[0].LVM.Backup = "disk0" },
		func(c *storageCase) { c.Views[0].LVM.LV = "fork" },
		func(c *storageCase) { c.Read.Length-- },
		func(c *storageCase) { delete(c.Reads, "disk0") },
		func(c *storageCase) { c.Reads["disk1"] = dre.Span{Offset: 111, Length: 3 << 20} },
		func(c *storageCase) { c.Reads["disk2"] = dre.Span{Length: 1} },
		func(c *storageCase) { c.LVM = nil },
		func(c *storageCase) { c.LVM[0].View = "disk0" },
		func(c *storageCase) { c.LVM[0].Length-- },
		func(c *storageCase) { c.Assemblies = []dre.Assembly{{}} },
	} {
		c := sample()
		change(&c)
		if c.validLVM() {
			t.Fatal("accepted change", i)
		}
	}
}

func TestLVMCompare(t *testing.T) {
	a := dre.LVMAssembly{View: "target", Length: 100, LV: "home", Version: "first"}
	c := storageCase{LVM: []dre.LVMAssembly{a}, Coverage: dre.Coverage{KnownZero: 9, Missing: 6}}
	r := dre.Report{Coverage: &dre.Coverage{KnownZero: 9, Missing: 6}, LVMAssemblies: []dre.LVMAssembly{a}}
	if e := compareStorage(r, c); e != nil {
		t.Fatal(e)
	}
	r.Coverage.KnownZero--
	r.Coverage.Missing++
	if compareStorage(r, c) == nil {
		t.Fatal("missing byte treated as known zero")
	}
	r.Coverage = &c.Coverage
	r.LVMAssemblies[0].Version = "second"
	if compareStorage(r, c) == nil {
		t.Fatal("different storage version")
	}
	r.LVMAssemblies = nil
	if compareStorage(r, c) == nil {
		t.Fatal("missing LVM selection")
	}
}

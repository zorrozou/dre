package main

import (
	"github.com/zorrozou/dre/pkg/dre"
	"testing"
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

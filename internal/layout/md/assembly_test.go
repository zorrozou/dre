package md

import (
	"slices"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func savedMirror(t testing.TB) (c.Assembly, c.LayerSpec, map[string]int64) {
	t.Helper()
	set, inputs := inspectedPair()
	bounds := map[string]int64{}
	for i := range inputs {
		row := &inputs[i]
		bounds[row.ID] = row.Size
		valid := row.Probes[0]
		row.Probes = probeWindows(c.Span{Length: row.Size})
		for j := range row.Probes {
			row.Probes[j].Status = "absent"
		}
		row.Probes[1] = valid
	}
	opt, n, err := Proposal(set, inputs)
	if err != nil {
		t.Fatal(err)
	}
	x := c.LayerSpec{ID: "mirror", Kind: "md", Inputs: slices.Clone(set.Members), Length: n, MD: &opt}
	inv := c.MDInventory{Inputs: inputs, Status: "consistent", Arrays: []c.MDArray{set}}
	a := c.Assembly{View: x.ID, Array: set.Array, Level: set.Level, Length: n, Inventory: inv}
	if !ValidAssembly(&a, x, bounds) {
		t.Fatal("missing original")
	}
	return a, x, bounds
}

func TestMDAssembly(t *testing.T) {
	for i := 0; i < 12; i++ {
		a, x, parents := savedMirror(t)
		switch i {
		case 0:
			a.View = "other"
		case 1:
			x.Kind = "linear"
		case 2:
			delete(parents, x.Inputs[1])
		case 3:
			x.Length++
		case 4:
			a.Length++
		case 5:
			a.Level = 10
		case 6:
			a.Zones = []c.Zone{{}}
		case 7:
			a.Regions = []c.MDRegion{{}}
		case 8:
			a.Inventory.Arrays[0].Members[1] = ""
		case 9:
			a.Inventory.Inputs[0].Probes[1].Digest = a.Inventory.Inputs[0].Probes[1].Record.RoleMap
		case 10:
			a.Inventory.Inputs[0].Probes[1].Record = nil
		case 11:
			a.Inventory.Inputs[0].Probes[1].Record.Change = &c.MDChange{Delta: 999}
		}
		if ValidAssembly(&a, x, parents) {
			t.Fatal(i)
		}
	}
}

func FuzzMDAssembly(f *testing.F) {
	f.Add(int64(4096), 2, 0, uint64(37), true)
	f.Add(int64(-1), -20, 4, uint64(0), false)
	f.Fuzz(func(t *testing.T, off int64, width, slot int, events uint64, clean bool) {
		a, x, sizes := savedMirror(t)
		p := &a.Inventory.Inputs[0].Probes[1]
		p.Offset = off
		p.Record.Count, p.Record.Slot, p.Record.Events, p.Record.Clean = width, slot, events, clean
		want := off == 4096 && width == 2 && slot == 0 && events == 37 && clean
		if ValidAssembly(&a, x, sizes) != want {
			t.Fatal("inconsistent stored result")
		}
	})
}

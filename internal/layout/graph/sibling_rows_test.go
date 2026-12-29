package graph

import (
	"math"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

// The surviving two members do not identify the number of data
// columns. Exercise an entire missing-slot budget on both levels.
func siblingArray(level int) (c.LayerSpec, c.Assembly) {
	const length = 128 << 10
	names := []string{"a", "b"}
	layer := c.LayerSpec{ID: "top", Kind: "md", Length: length, Inputs: names}
	a := c.MDArray{Array: strings.Repeat("a", 32), Created: 1, Version: "1.2", Events: 7,
		Status: "degraded", Clean: true, Level: level, Layout: 2, Chunk: 4096, Component: length / 2, Members: make([]string, level-2)}
	copy(a.Members, names)
	inv := c.MDInventory{Arrays: []c.MDArray{a}}
	for slot, id := range names {
		rec := &c.MDRecord{Array: a.Array, Created: a.Created, Number: slot, Slot: slot, Role: "active",
			Events: a.Events, Clean: true, Level: level, Layout: a.Layout, Count: len(a.Members), Chunk: a.Chunk,
			Component: a.Component, Data: c.Span{Offset: 1 << 20, Length: a.Component}, RoleMap: strings.Repeat("d", 64)}
		probe := c.MDProbe{Version: a.Version, Offset: 4096, Length: 4096, Status: "valid", Digest: strings.Repeat("1", 64), Record: rec}
		inv.Inputs = append(inv.Inputs, c.MDInput{ID: id, Size: 8 << 20, Status: "identified", Probes: []c.MDProbe{probe}})
	}
	return layer, c.Assembly{View: layer.ID, Array: a.Array, Length: length, Level: level, Inventory: inv}
}

func TestSiblingParityRow(t *testing.T) {
	for _, level := range []int{5, 6} {
		for _, mode := range []string{"valid", "other", "size", "change", "pinned", "twice", "replaced", "wrong slot", "stale", "dirty", "spare", "inconsistent", "chunk", "overflow", "zone", "unavailable", "bogus length", "other level"} {
			layer, p := siblingArray(level)
			a := &p.Inventory.Arrays[0]
			rec := p.Inventory.Inputs[0].Probes[0].Record
			switch mode {
			case "other":
				layer.ID = "other"
			case "size":
				layer.Length++
			case "change":
				p.Regions = []c.MDRegion{{}}
			case "pinned":
				p.Array = "x"
			case "twice":
				p.Inventory.Arrays = append(p.Inventory.Arrays, *a)
			case "replaced":
				layer.Inputs[0] = "x"
			case "wrong slot":
				rec.Slot = 1
			case "stale":
				rec.Events--
			case "dirty":
				a.Clean = false
			case "spare":
				a.Excluded = []string{"x"}
			case "inconsistent":
				rec.Change = &c.MDChange{}
			case "chunk":
				a.Chunk = 0
			case "overflow":
				a.Chunk = math.MaxInt64
			case "zone":
				p.Zones = []c.Zone{{}}
			case "unavailable":
				p.Inventory.Inputs = p.Inventory.Inputs[1:]
			case "bogus length":
				layer.Length += 8192
				p.Length = layer.Length
			case "other level":
				a.Level = 1
			}
			width, e := siblingRow(layer, p)
			if mode == "valid" {
				if e != nil || width != 8192 {
					t.Fatal(level, width, e)
				}
			} else if e == nil || width != 0 {
				t.Fatal(level, mode, width, e)
			}
		}
	}
}

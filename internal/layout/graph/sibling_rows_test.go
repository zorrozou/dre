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

// Synthetic receipts share the record layout used in the parity tests.
// Mutations must fail even if the aggregate device size remains unchanged.
func stripedAssembly(level int) (c.LayerSpec, c.Assembly) {
	l, p := siblingArray(6)
	a := &p.Inventory.Arrays[0]
	a.Level = level
	p.Level = level
	a.Layout = 0
	a.Status = "consistent"
	a.Members = a.Members[:2]
	if level == 0 {
		p.Zones = []c.Zone{{Span: c.Span{Length: p.Length}, Slots: []int{0, 1}}}
	} else {
		a.Layout = 0x102
		a.Component = p.Length
	}
	for _, input := range p.Inventory.Inputs {
		rec := input.Probes[0].Record
		rec.Level = level
		rec.Layout = a.Layout
		rec.Component = a.Component
		rec.Data.Length = a.Component
		rec.Count = 2
	}
	return l, p
}

func TestSiblingStripes(t *testing.T) {
	for _, level := range []int{0, 10} {
		for _, test := range []string{"valid", "reshape", "absent", "events", "stale", "zones", "different layout", "nested", "zero", "large", "duplicate record"} {
			l, p := stripedAssembly(level)
			a := &p.Inventory.Arrays[0]
			rec := p.Inventory.Inputs[1].Probes[0].Record
			switch test {
			case "reshape":
				p.Regions = []c.MDRegion{{}}
			case "absent":
				a.Members[0] = ""
				a.Status = "degraded"
			case "events":
				rec.Events++
			case "stale":
				a.Excluded = []string{"old"}
			case "zones":
				if level == 0 {
					p.Zones = nil
				} else {
					p.Zones = []c.Zone{{}}
				}
			case "different layout":
				rec.Layout++
			case "nested":
				l.Inputs[0] = "extra"
			case "zero":
				p.Length = 0
				l.Length = 0
			case "large":
				p.Length += 4096
				l.Length = p.Length
			case "duplicate record":
				in := &p.Inventory.Inputs[1]
				in.Probes = append(in.Probes, in.Probes[0])
			}
			width, err := siblingRow(l, p)
			if width != 0 || (test == "valid") != (err == nil) {
				t.Error(level, test, width, err)
			}
		}
	}
}

func TestSiblingZones(t *testing.T) {
	for _, test := range []string{"slot", "rotation", "member", "logical", "size", "supplement", "no slot", "reverse"} {
		l, p := stripedAssembly(0)
		z := &p.Zones[0]
		switch test {
		case "slot":
			z.Slots[0]++
		case "rotation":
			z.Shift++
		case "member":
			z.Start += 4096
		case "logical":
			z.Offset += 4096
		case "size":
			z.Length -= 4096
		case "supplement":
			p.Zones = append(p.Zones, *z)
		case "no slot":
			z.Slots = nil
		case "reverse":
			z.Slots = []int{1, 0}
		}
		if _, err := siblingRow(l, p); err == nil {
			t.Error(test)
		}
	}
}

func FuzzSiblingZones(f *testing.F) {
	f.Add(int64(0), int64(128<<10), int64(0), 0, 0, 1)
	f.Add(int64(-1), int64(math.MaxInt64), int64(4096), 1, 1, 0)
	f.Fuzz(func(t *testing.T, logical, length, physical int64, shift, left, right int) {
		layer, p := stripedAssembly(0)
		z := &p.Zones[0]
		z.Span = c.Span{Offset: logical, Length: length}
		z.Start = physical
		z.Shift = shift
		z.Slots = []int{left, right}
		valid := logical == 0 && length == layer.Length && physical == 0 && shift == 0 && left == 0 && right == 1
		width, err := siblingRow(layer, p)
		if width != 0 || (err == nil) != valid {
			t.Fatal(width, err)
		}
	})
}

package lvm2

import (
	"context"
	"errors"
	"math"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Alternate columns put the same logical offsets on different PVs.
func siblingProofs(a, b, n, m int64) []c.LVMAssembly {
	const pe = 65536
	g := c.LVMGroup{ID: "g", Digest: "mapping", ExtentBytes: pe, Status: "consistent", Committed: []string{"one"}, Sequence: 12,
		PVs: []c.LVMPhysical{
			{Input: "one", Name: "a", ID: "A", Start: 1 << 20, Extents: 256},
			{Input: "two", Name: "b", ID: "B", Start: 2 << 20, Extents: 256},
		},
		LVs: []c.LVMVolume{
			{Name: "body", ID: "B1", Size: 2 * n * pe, Visible: true, Segments: []c.LVMSegment{{Span: c.Span{Length: 2 * n * pe}, Kind: "striped", Unit: 4096, Columns: []c.LVMColumn{{PV: "a", Start: a}, {PV: "b", Start: 0}}}}},
			{Name: "log", ID: "B2", Size: m * pe, Visible: true, Segments: []c.LVMSegment{{Span: c.Span{Length: m * pe}, Kind: "striped", Columns: []c.LVMColumn{{PV: "a", Start: b}}}}},
		}}
	var proofs []c.LVMAssembly
	for _, v := range g.LVs {
		proofs = append(proofs, c.LVMAssembly{Group: g, ID: v.ID, LV: v.Name, Length: v.Size, Selection: "committed", InventoryDigest: "inventory", View: v.Name})
	}
	return proofs
}

func TestCheckSeparate(t *testing.T) {
	ctx := context.Background()
	inputs := []string{"two", "one"}
	test := func(p []c.LVMAssembly) error { return CheckSeparate(ctx, inputs, p) }
	for _, z := range []struct {
		name   string
		change func([]c.LVMAssembly)
	}{
		{"crossed", func(p []c.LVMAssembly) { p[0].Group.LVs[1].Segments[0].Columns[0].Start-- }},
		{"different-inventory", func(p []c.LVMAssembly) { p[1].InventoryDigest = "other" }},
		{"changed-sequence", func(p []c.LVMAssembly) { p[0].Group.Sequence++ }},
		{"changed-map-same-sequence", func(p []c.LVMAssembly) { p[1].Group.Digest = "other" }},
		{"alias", func(p []c.LVMAssembly) { p[0] = p[1] }},
		{"duplicate-id", func(p []c.LVMAssembly) { p[1].Group.LVs[1].ID = p[0].ID }},
		{"duplicate-input", func(p []c.LVMAssembly) { p[0].Group.PVs[1].Input = "one" }},
		{"hidden", func(p []c.LVMAssembly) { p[0].Group.LVs[1].Visible = false }},
		{"backup", func(p []c.LVMAssembly) { p[0].Selection = "external" }},
		{"incomplete-commit", func(p []c.LVMAssembly) { p[0].Group.Committed = nil; p[1].Group = p[0].Group }},
		{"thin", func(p []c.LVMAssembly) { p[0].Thin = &c.LVMThin{} }},
		{"snapshot", func(p []c.LVMAssembly) { p[1].Snapshot = &c.LVMSnapshot{} }},
		{"zero", func(p []c.LVMAssembly) { p[1].Group.LVs[1].Segments[0].Kind = "zero" }},
		{"misaligned", func(p []c.LVMAssembly) { p[0].Group.LVs[0].Segments[0].Unit = 8191 }},
		{"gap", func(p []c.LVMAssembly) { p[0].Group.LVs[0].Segments[0].Offset = 4096 }},
		{"overflow", func(p []c.LVMAssembly) { p[0].Group.PVs[0].Start = math.MaxInt64 }},
		{"overflow-length", func(p []c.LVMAssembly) { p[0].Group.PVs[0].Extents = math.MaxInt64 }},
		{"overflow-column", func(p []c.LVMAssembly) { p[0].Group.LVs[1].Segments[0].Columns[0].Start = math.MaxInt64 }},
	} {
		t.Run(z.name, func(t *testing.T) {
			p := siblingProofs(0, 13, 13, 7)
			if e := test(p); e != nil {
				t.Fatal(e)
			}
			z.change(p)
			if test(p) == nil {
				t.Fatal("accepted unproven sibling")
			}
		})
	}
	p := siblingProofs(0, 13, 13, 7)
	if test(p[:1]) == nil || CheckSeparate(ctx, []string{"one", "two", "extra"}, p) == nil {
		t.Fatal("incomplete binding")
	}
	done, stop := context.WithCancel(ctx)
	stop()
	if !errors.Is(CheckSeparate(done, inputs, p), context.Canceled) {
		t.Fatal("cancellation")
	}
}

func FuzzSeparate(f *testing.F) {
	f.Add(uint8(13), uint8(0), uint8(8), uint8(13))
	f.Add(uint8(1), uint8(15), uint8(15), uint8(1))
	f.Fuzz(func(t *testing.T, a, b, n, m uint8) {
		p := siblingProofs(int64(a), int64(b), int64(n), int64(m))
		accept := CheckSeparate(context.Background(), []string{"one", "two"}, p) == nil
		// Enumerate individual PV extents without computing interval boundaries.
		valid := n != 0 && m != 0
		var busy [256]bool
		for _, pair := range [][2]uint8{{a, n}, {b, m}} {
			at := int(pair[0])
			for i := 0; i < int(pair[1]); i++ {
				if at >= len(busy) || busy[at] {
					valid = false
					break
				}
				busy[at] = true
				at++
			}
		}
		if accept != valid {
			t.Fatalf("got %v with %d/%d and %d/%d", accept, a, n, b, m)
		}
	})
}
